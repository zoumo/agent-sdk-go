package agentcodex

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/codex"
)

func beginTestSubmit(t *testing.T, work *mainTurnOwnership) submitSnapshot {
	t.Helper()
	before, admitted := work.beginSubmit()
	require.True(t, admitted)
	return before
}

func setUnknownTestSubmit(t *testing.T, work *mainTurnOwnership) {
	t.Helper()
	beginTestSubmit(t, work)
	work.failSubmit()
}

func TestFinishedTurnNeedsNativeStart(t *testing.T) {
	for _, outcome := range []string{"rejected", "unknown", "terminal", "early completion"} {
		t.Run(outcome, func(t *testing.T) {
			var work mainTurnOwnership
			first := beginTestSubmit(t, &work)
			require.True(t, work.observeStarted("turn-a", 10))
			require.True(t, work.observeCompleted("turn-a", 10, 0))
			work.acceptSubmit(first, "turn-a", true)
			require.Empty(t, work.activeTurnID())

			second := beginTestSubmit(t, &work)
			assert.False(t, work.observeStarted("turn-a", 10))
			assert.False(t, work.observeStarted("turn-a", 0))
			assert.False(t, work.observeCompleted("turn-a", 10, 0))
			assert.False(t, work.acceptRequest("turn-a"))
			assert.False(t, work.acceptsContent("turn-a"))
			latestStart := int64(10)
			switch outcome {
			case "rejected", "unknown":
				work.failSubmit()
			case "terminal":
				work.acceptSubmit(second, "turn-a", false)
			case "early completion":
				require.True(t, work.observeCompleted("turn-a", 20, 0))
				work.acceptSubmit(second, "turn-a", true)
				latestStart = 20
			}
			assert.Empty(t, work.activeTurnID())
			assert.False(t, work.observeStarted("turn-a", latestStart))
			assert.False(t, work.observeStarted("turn-a", 0))
			assert.False(t, work.acceptRequest("turn-a"))
			// Strictly newer native startedAt is valid new-generation evidence even without a local submit.
			assert.True(t, work.observeStarted("turn-a", 30))
			assert.Equal(t, "turn-a", work.activeTurnID())
		})
	}
}

func TestNewerTurnSurvivesStaleCompletion(t *testing.T) {
	var work mainTurnOwnership
	require.True(t, work.observeStarted("turn-a", 10))
	require.True(t, work.observeCompleted("turn-a", 0, 0))
	before := beginTestSubmit(t, &work)
	require.True(t, work.observeStarted("turn-a", 20))
	require.False(t, work.observeCompleted("turn-a", 10, 0))
	require.True(t, work.acceptRequest("turn-a"))
	require.True(t, work.observeCompleted("turn-a", 19, 0))
	work.acceptSubmit(before, "turn-a", true)
	assert.Empty(t, work.activeTurnID())
}

func TestLateSubmitResponsePreservesNewerExternalTurn(t *testing.T) {
	var work mainTurnOwnership
	before := beginTestSubmit(t, &work)
	require.True(t, work.observeStarted("B", 2))
	work.acceptSubmit(before, "A", true)
	assert.Equal(t, "B", work.activeTurnID())

	// Control: when no newer turn was confirmed during the RPC, a response for a new turn selects it.
	beforeSwitch := beginTestSubmit(t, &work)
	work.acceptSubmit(beforeSwitch, "C", true)
	assert.Equal(t, "C", work.activeTurnID())
}

func TestUnknownWriteKeepsWorkUnsettled(t *testing.T) {
	var work mainTurnOwnership
	setUnknownTestSubmit(t, &work)
	_, admitted := work.beginSubmit()
	assert.True(t, admitted)
	assert.Empty(t, work.activeTurnID())
}

func TestLateCompletionPreservesUnknownSubmission(t *testing.T) {
	var work mainTurnOwnership
	require.True(t, work.observeStarted("old", 1))
	work.observeIdle()
	setUnknownTestSubmit(t, &work)
	work.observeIdle()
	require.False(t, work.acceptRequest("old"))
	require.True(t, work.observeCompleted("old", 1, 0))
	require.True(t, work.acceptRequest("new"))
	assert.Equal(t, "new", work.activeTurnID())
}

func TestWriteFailureDoesNotRearmAfterTurnEvidence(t *testing.T) {
	var work mainTurnOwnership
	beginTestSubmit(t, &work)
	require.True(t, work.observeStarted("turn-a", 0))
	work.failSubmit()
	assert.Equal(t, "turn-a", work.activeTurnID())
	_, admitted := work.beginSubmit()
	assert.True(t, admitted)
}

func TestNativeEvidenceClearsUnknownWrite(t *testing.T) {
	var work mainTurnOwnership
	setUnknownTestSubmit(t, &work)
	require.True(t, work.observeStarted("turn-a", 0))
	_, admitted := work.beginSubmit()
	assert.True(t, admitted)
}

func TestWriteOutcomeUnknownClassification(t *testing.T) {
	tests := []struct {
		name        string
		err         error
		wantCode    agent.ErrorCode
		wantReceipt agent.InputReceipt
	}{
		{
			name: "written without response",
			err: &codex.CallError{
				Method:   "turn/start",
				Dispatch: codex.OutcomeUnknown,
				Written:  true,
				Cause:    context.Canceled,
			},
			wantCode:    agent.ErrorOutcomeUnknown,
			wantReceipt: agent.InputReceipt{Acceptance: agent.Acceptance{Sent: new(true)}},
		},
		{
			name: "rejected before write",
			err: &codex.CallError{
				Method:   "turn/start",
				Dispatch: codex.NotSent,
				Cause:    context.Canceled,
			},
			wantCode:    agent.ErrorUnavailable,
			wantReceipt: agent.InputReceipt{Result: agent.InputNotApplied, Acceptance: agent.Acceptance{Sent: new(false)}},
		},
		{
			name: "native rejection",
			err: &codex.CallError{
				Method:   "turn/start",
				Dispatch: codex.Responded,
				Cause:    &codex.RPCError{Code: -32602, Message: "invalid"},
			},
			wantCode:    agent.ErrorNativeRejected,
			wantReceipt: agent.InputReceipt{Result: agent.InputNotApplied, Acceptance: agent.Acceptance{Sent: new(true), NativeAccepted: new(false)}},
		},
		{
			name:        "untyped failure",
			err:         errors.New("transport failed"),
			wantCode:    agent.ErrorUnavailable,
			wantReceipt: agent.InputReceipt{},
		},
		{
			name:        "validated before writing",
			err:         codex.ErrInvalidInput,
			wantCode:    agent.ErrorInvalidArgument,
			wantReceipt: agent.InputReceipt{Result: agent.InputNotApplied, Acceptance: agent.Acceptance{Sent: new(false)}},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.wantCode, agent.CodeOf(nativeOperationError("start_or_steer", test.err)))
			assert.Equal(t, test.wantReceipt, failedInputReceipt(mapRPCOutcome(test.err)))
		})
	}
}

func TestFinishedTurnsRejectStaleWithoutBlockingFreshWork(t *testing.T) {
	var work mainTurnOwnership
	require.True(t, work.observeStarted("A", 1))
	require.True(t, work.observeCompleted("A", 1, 0))
	require.False(t, work.observeCompleted("A", 1, 0))
	require.False(t, work.acceptRequest("A"))
	require.True(t, work.observeCompleted("B", 2, 0))
	require.False(t, work.acceptRequest("B"))
	// Earlier finished A stays rejected even after B finished.
	require.False(t, work.acceptRequest("A"))
	require.False(t, work.observeStarted("A", 1))
	require.False(t, work.acceptsContent("A"))
	// A fresh pending request on C can arrive before turn/started and claim C.
	require.True(t, work.acceptRequest("C"))
	assert.Equal(t, "C", work.activeTurnID())
	// A conflicting request for D cannot steal confirmed C.
	require.False(t, work.acceptRequest("D"))
	assert.Equal(t, "C", work.activeTurnID())
}
