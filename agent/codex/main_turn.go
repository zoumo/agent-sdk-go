package agentcodex

import (
	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/interrupt"
)

// mainTurnOwnership is protected by session.mu so a turn transition and the
// corresponding interaction registration or settlement can happen together.
type mainTurnOwnership struct {
	submitting     bool
	injecting      bool
	unknownSubmits uint64 // Unidentified submissions that may still produce a turn.
	writeDone      <-chan struct{}
	workEpoch      uint64
	submitEpoch    uint64

	activeTurn             string
	interrupt              *interrupt.Attempt
	confirmedByResume      bool
	suppressResumedRunning bool
	startedTurn            string
	activeStart            int64
	idleTurn               string
	lastFinished           string
	finishedStart          int64
	reusePending           bool
}

type submitSnapshot struct {
	activeTurn string
	workEpoch  uint64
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
	m.reusePending = m.activeTurn == "" && m.lastFinished != ""
	return submitSnapshot{activeTurn: m.activeTurn, workEpoch: m.workEpoch}, true
}

func (m *mainTurnOwnership) failSubmit(before submitSnapshot, unknown bool) {
	m.submitting = false
	m.reusePending = false
	// A late write failure cannot invalidate newer native work evidence.
	if unknown && m.workEpoch == before.workEpoch {
		m.unknownSubmits++
	}
}

func (m *mainTurnOwnership) acceptSubmit(turnID string, running bool) {
	m.submitting = false
	m.unknownSubmits = 0
	// Idle or completion can arrive before the response to this submission.
	if m.idleTurn != turnID && (m.lastFinished != turnID || (m.reusePending && running)) {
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
	m.unknownSubmits = 0
}

// An outstanding turn/start can identify new work through a notification or request.
func (m *mainTurnOwnership) canClaimPendingTurn(turnID string) bool {
	return m.activeTurn == "" && (m.submitting || m.unknownSubmits > 0) && m.lastFinished != turnID
}

func (m *mainTurnOwnership) matchesWork(turnID string) bool {
	return m.activeTurn == turnID || m.idleTurn == turnID || m.canClaimPendingTurn(turnID)
}

func (m *mainTurnOwnership) acceptsContent(turnID string) bool {
	// A newly attached session can receive a live delta before its first
	// lifecycle notification. Delivering that content does not claim the turn.
	return turnID != "" && (m.matchesWork(turnID) ||
		(m.activeTurn == "" && m.idleTurn == "" && m.lastFinished == ""))
}

func (m *mainTurnOwnership) newerSubmission(turnID string, startedAt int64) bool {
	return m.reusePending && turnID == m.lastFinished && m.finishedStart > 0 && startedAt > m.finishedStart
}

func (m *mainTurnOwnership) observeStarted(turnID string, startedAt int64) bool {
	if m.startedTurn == turnID || m.idleTurn == turnID ||
		(!m.acceptsContent(turnID) && !m.newerSubmission(turnID, startedAt)) {
		return false
	}
	m.setActiveTurn(turnID)
	m.startedTurn = turnID
	m.activeStart = startedAt
	m.idleTurn = ""
	m.noteWorkEvidence()
	return true
}

func (m *mainTurnOwnership) observeCompleted(turnID string, startedAt int64) bool {
	if turnID == "" || (!m.matchesWork(turnID) && !m.newerSubmission(turnID, startedAt)) {
		return false
	}
	unidentified := m.activeTurn == "" && m.idleTurn != turnID && m.unknownSubmits > 0
	settledEarlier := m.idleTurn == turnID && m.activeTurn != turnID
	if m.activeTurn == turnID {
		if turnID == m.lastFinished && startedAt > 0 && startedAt == m.finishedStart && m.activeStart > startedAt {
			return false
		}
		if startedAt == 0 {
			startedAt = m.activeStart
		}
		m.setActiveTurn("")
	}
	if m.startedTurn == turnID {
		m.startedTurn = ""
	}
	if m.idleTurn == turnID {
		m.idleTurn = ""
	}
	m.lastFinished = turnID
	m.finishedStart = startedAt
	// A completion can account for one unidentified submission. Do not
	// advance the evidence epoch of another submission still awaiting its RPC.
	if unidentified {
		m.reusePending = false
		m.unknownSubmits--
		return true
	}
	// A completion for the previously idle turn cannot identify a later submission.
	if !settledEarlier || (!m.inputBlocked() && m.unknownSubmits == 0) {
		m.noteWorkEvidence()
	}
	return true
}

func (m *mainTurnOwnership) observeIdle() {
	if m.activeTurn != "" {
		m.idleTurn = m.activeTurn
	}
	m.setActiveTurn("")
	m.startedTurn = ""
	// Thread idle updates the foreground but carries no turn identity
	// that could resolve an outstanding submission.
	if !m.submitting && m.unknownSubmits == 0 {
		m.noteWorkEvidence()
	}
}

func (m *mainTurnOwnership) acceptRequest(turnID string) bool {
	if turnID == "" || turnID == m.idleTurn {
		return false
	}
	if m.canClaimPendingTurn(turnID) {
		m.setActiveTurn(turnID)
		m.noteWorkEvidence()
		return true
	}
	return m.activeTurn == turnID
}
