package agentcodex

import (
	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/interrupt"
)

type retiredTurn struct {
	startedAt int64
	completed bool
}

// mainTurnOwnership is protected by session.mu so a turn transition and the
// corresponding interaction registration or settlement can happen together.
type mainTurnOwnership struct {
	submitting  bool
	injecting   bool
	writeDone   <-chan struct{}
	workEpoch   uint64
	submitEpoch uint64
	turnGen     uint64

	activeTurn             string
	nativeActive           agent.SessionState
	interrupt              *interrupt.Attempt
	confirmedByResume      bool
	suppressResumedRunning bool
	startedTurn            string
	activeStart            int64
	retired                map[string]retiredTurn // Idled (completed=false) or completed (completed=true) turns in this attachment.
}

type submitSnapshot struct {
	activeTurn string
	workEpoch  uint64
	turnGen    uint64
}

func (m *mainTurnOwnership) awaitingStart() bool {
	if m.activeTurn != "" {
		return m.startedTurn != m.activeTurn && !m.confirmedByResume
	}
	return m.inputAwaitingEvidence()
}

func (m *mainTurnOwnership) inputAwaitingEvidence() bool {
	return m.submitting && m.submitEpoch == m.workEpoch
}

func (m *mainTurnOwnership) inputBlocked() bool {
	if m.submitting || m.injecting {
		return true
	}
	select {
	case <-m.writeDone:
		return false
	default:
		return m.writeDone != nil
	}
}

func (m *mainTurnOwnership) beginSubmit() (submitSnapshot, bool) {
	if m.inputBlocked() {
		return submitSnapshot{}, false
	}
	m.submitting = true
	m.submitEpoch = m.workEpoch
	return submitSnapshot{
		activeTurn: m.activeTurn,
		workEpoch:  m.workEpoch,
		turnGen:    m.turnGen,
	}, true
}

func (m *mainTurnOwnership) failSubmit() {
	m.submitting = false
}

func (m *mainTurnOwnership) acceptSubmit(before submitSnapshot, turnID string, running bool) {
	m.submitting = false
	// Newer active work confirmed during the RPC cannot be replaced by a
	// response for a different turn; idle or completion can also arrive first.
	replacedByNewer := m.activeTurn != "" && m.activeTurn != turnID && m.turnGen != before.turnGen
	reusedSameID := before.activeTurn == "" && m.workEpoch == before.workEpoch && running
	if !replacedByNewer && !m.isIdle(turnID) && (!m.isFinished(turnID) || reusedSameID) {
		m.setActiveTurn(turnID)
	}
}

func (m *mainTurnOwnership) beginInject() bool {
	if m.inputBlocked() {
		return false
	}
	m.injecting = true
	return true
}

func (m *mainTurnOwnership) endInject() {
	m.injecting = false
}

func (m *mainTurnOwnership) activeTurnID() string {
	return m.activeTurn
}

func (m *mainTurnOwnership) setActiveTurn(turnID string) {
	if m.activeTurn != turnID {
		m.turnGen++
		m.interrupt = nil
		m.activeTurn = turnID
		m.activeStart = 0
		m.confirmedByResume = false
		m.suppressResumedRunning = false
	}
}

func (m *mainTurnOwnership) repeatsRecoveredRunning(previous, next agent.SessionState) bool {
	return m.suppressResumedRunning &&
		previous == agent.StateRunning && next == agent.StateRunning
}

func (m *mainTurnOwnership) retiredState(turnID string) (retiredTurn, bool) {
	if turnID == "" {
		return retiredTurn{}, false
	}
	entry, ok := m.retired[turnID]
	return entry, ok
}

func (m *mainTurnOwnership) isIdle(turnID string) bool {
	entry, ok := m.retiredState(turnID)
	return ok && !entry.completed
}

func (m *mainTurnOwnership) isFinished(turnID string) bool {
	entry, ok := m.retiredState(turnID)
	return ok && entry.completed
}

func (m *mainTurnOwnership) markRetired(turnID string, startedAt int64, completed bool) {
	if turnID == "" {
		return
	}
	if m.retired == nil {
		m.retired = make(map[string]retiredTurn)
	}
	m.retired[turnID] = retiredTurn{startedAt: startedAt, completed: completed}
}

func (m *mainTurnOwnership) acceptsContent(turnID string) bool {
	if turnID == "" {
		return false
	}
	if m.activeTurn != "" {
		return m.activeTurn == turnID || m.isIdle(turnID)
	}
	if m.isIdle(turnID) {
		return true
	}
	// A shared or newly observed turn on this thread can emit deltas before
	// turn/started. Delivering content does not establish active turn control.
	return !m.isFinished(turnID)
}

func (m *mainTurnOwnership) newerGeneration(turnID string, startedAt int64) bool {
	entry, ok := m.retiredState(turnID)
	return ok && entry.completed && entry.startedAt > 0 && startedAt > entry.startedAt
}

func (m *mainTurnOwnership) observeStarted(turnID string, startedAt int64) bool {
	if entry, ok := m.retiredState(turnID); ok && entry.startedAt > 0 && startedAt > 0 && startedAt <= entry.startedAt {
		return false
	}
	if turnID == "" || m.startedTurn == turnID || m.isIdle(turnID) {
		return false
	}
	if m.activeTurn != "" {
		if m.activeTurn != turnID {
			return false
		}
	} else if m.isFinished(turnID) && !m.newerGeneration(turnID, startedAt) {
		return false
	}
	m.setActiveTurn(turnID)
	m.startedTurn = turnID
	m.activeStart = startedAt
	m.workEpoch++
	return true
}

func (m *mainTurnOwnership) observeCompleted(turnID string, startedAt, completedAt int64) bool {
	if turnID == "" {
		return false
	}
	entry, wasRetired := m.retiredState(turnID)
	if m.activeTurn != "" {
		switch {
		case m.activeTurn == turnID:
			if wasRetired && entry.completed &&
				((completedAt > 0 && completedAt < m.activeStart) || (startedAt > 0 && startedAt <= entry.startedAt)) {
				return false
			}
			if startedAt == 0 {
				startedAt = m.activeStart
			}
			m.setActiveTurn("")
			if m.startedTurn == turnID {
				m.startedTurn = ""
			}
			m.markRetired(turnID, startedAt, true)
			m.workEpoch++
			return true
		case wasRetired && !entry.completed:
			// Late completion for an earlier idled turn only settles that turn;
			// the current active turn stays in the foreground.
			if startedAt == 0 {
				startedAt = entry.startedAt
			}
			m.markRetired(turnID, startedAt, true)
			return true
		default:
			return false
		}
	}
	switch {
	case wasRetired && !entry.completed:
		if startedAt == 0 {
			startedAt = entry.startedAt
		}
		m.markRetired(turnID, startedAt, true)
		// A completion for a previously idled turn cannot identify a later submission.
		if !m.inputBlocked() {
			m.workEpoch++
		}
		return true
	case wasRetired && entry.completed:
		if !m.newerGeneration(turnID, startedAt) {
			return false
		}
		m.markRetired(turnID, startedAt, true)
		m.workEpoch++
		return true
	default:
		m.markRetired(turnID, startedAt, true)
		m.workEpoch++
		return true
	}
}

func (m *mainTurnOwnership) observeIdle() {
	if m.activeTurn != "" {
		m.markRetired(m.activeTurn, m.activeStart, false)
	}
	m.setActiveTurn("")
	m.startedTurn = ""
	// Thread idle updates the foreground but carries no turn identity
	// that could resolve an outstanding submission.
	if !m.submitting {
		m.workEpoch++
	}
}

func (m *mainTurnOwnership) acceptRequest(turnID string) bool {
	if turnID == "" || m.isIdle(turnID) {
		return false
	}
	if m.activeTurn != "" {
		return m.activeTurn == turnID
	}
	if m.isFinished(turnID) {
		return false
	}
	m.setActiveTurn(turnID)
	m.workEpoch++
	return true
}
