package agentcodex

import (
	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/interrupt"
)

// mainTurnOwnership is protected by session.mu so a turn transition and the
// corresponding interaction registration or settlement can happen together.
type mainTurnOwnership struct {
	submitting  bool
	injecting   bool
	writeDone   <-chan struct{}
	workEpoch   uint64
	submitEpoch uint64

	activeTurn             string
	interrupt              *interrupt.Attempt
	confirmedByResume      bool
	suppressResumedRunning bool
	startedTurn            string
	activeStart            int64
	idleTurn               string
	idleTurns              map[string]int64
	finished               map[string]int64
	reusePending           bool
}

type submitSnapshot struct {
	activeTurn string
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
	m.reusePending = m.activeTurn == "" && len(m.finished) > 0
	return submitSnapshot{activeTurn: m.activeTurn}, true
}

func (m *mainTurnOwnership) failSubmit() {
	m.submitting = false
	m.reusePending = false
}

func (m *mainTurnOwnership) acceptSubmit(turnID string, running bool) {
	m.submitting = false
	// Idle or completion can arrive before the response to this submission.
	if !m.isIdle(turnID) && (!m.isFinished(turnID) || (m.reusePending && running)) {
		m.setActiveTurn(turnID)
	}
	m.reusePending = false
}

func (before submitSnapshot) result(turnID string) agent.InputResult {
	if before.activeTurn == turnID {
		return agent.InputAppliedCurrentWork
	}
	return agent.InputAppliedNewWork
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

func (m *mainTurnOwnership) noteWorkEvidence() {
	m.workEpoch++
	m.reusePending = false
}

func (m *mainTurnOwnership) isIdle(turnID string) bool {
	if turnID == "" {
		return false
	}
	if m.idleTurn == turnID {
		return true
	}
	_, ok := m.idleTurns[turnID]
	return ok
}

func (m *mainTurnOwnership) isFinished(turnID string) bool {
	if turnID == "" {
		return false
	}
	_, ok := m.finished[turnID]
	return ok
}

func (m *mainTurnOwnership) recordIdle(turnID string, startedAt int64) {
	if turnID == "" {
		return
	}
	m.idleTurn = turnID
	if m.idleTurns == nil {
		m.idleTurns = make(map[string]int64)
	}
	m.idleTurns[turnID] = startedAt
}

func (m *mainTurnOwnership) clearIdle(turnID string) {
	if m.idleTurn == turnID {
		m.idleTurn = ""
	}
	delete(m.idleTurns, turnID)
}

func (m *mainTurnOwnership) recordFinished(turnID string, startedAt int64) {
	if turnID == "" {
		return
	}
	if m.finished == nil {
		m.finished = make(map[string]int64)
	}
	m.finished[turnID] = startedAt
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

func (m *mainTurnOwnership) newerSubmission(turnID string, startedAt int64) bool {
	if !m.reusePending {
		return false
	}
	finishedStart, ok := m.finished[turnID]
	return ok && finishedStart > 0 && startedAt > finishedStart
}

func (m *mainTurnOwnership) observeStarted(turnID string, startedAt int64) bool {
	if turnID == "" || m.startedTurn == turnID || m.isIdle(turnID) {
		return false
	}
	if m.activeTurn != "" {
		if m.activeTurn != turnID {
			return false
		}
	} else if m.isFinished(turnID) && !m.newerSubmission(turnID, startedAt) {
		return false
	}
	m.setActiveTurn(turnID)
	m.startedTurn = turnID
	m.activeStart = startedAt
	m.noteWorkEvidence()
	return true
}

func (m *mainTurnOwnership) observeCompleted(turnID string, startedAt int64) bool {
	if turnID == "" {
		return false
	}
	if m.activeTurn != "" {
		switch {
		case m.activeTurn == turnID:
			if prevStart, ok := m.finished[turnID]; ok && startedAt > 0 && startedAt == prevStart && m.activeStart > startedAt {
				return false
			}
			if startedAt == 0 {
				startedAt = m.activeStart
			}
			m.setActiveTurn("")
		case m.isIdle(turnID):
			// Late completion for an earlier idled turn only settles that turn;
			// the current active turn stays in the foreground.
			if startedAt == 0 {
				startedAt = m.idleTurns[turnID]
			}
			m.clearIdle(turnID)
			m.recordFinished(turnID, startedAt)
			return true
		default:
			return false
		}
	} else {
		switch {
		case m.isIdle(turnID):
			if startedAt == 0 {
				startedAt = m.idleTurns[turnID]
			}
			m.clearIdle(turnID)
			m.recordFinished(turnID, startedAt)
			if !m.inputBlocked() {
				m.noteWorkEvidence()
			}
			return true
		case m.isFinished(turnID):
			if !m.newerSubmission(turnID, startedAt) {
				return false
			}
			m.recordFinished(turnID, startedAt)
			m.noteWorkEvidence()
			return true
		default:
			m.recordFinished(turnID, startedAt)
			m.noteWorkEvidence()
			return true
		}
	}
	if m.startedTurn == turnID {
		m.startedTurn = ""
	}
	m.clearIdle(turnID)
	m.recordFinished(turnID, startedAt)
	m.noteWorkEvidence()
	return true
}

func (m *mainTurnOwnership) observeIdle() {
	if m.activeTurn != "" {
		m.recordIdle(m.activeTurn, m.activeStart)
	}
	m.setActiveTurn("")
	m.startedTurn = ""
	// Thread idle updates the foreground but carries no turn identity
	// that could resolve an outstanding submission.
	if !m.submitting {
		m.noteWorkEvidence()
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
	m.noteWorkEvidence()
	return true
}
