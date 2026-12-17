package agentcodex

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
	before := beginTestSubmit(t, work)
	work.failSubmit(before, true)
}

func TestFinishedTurnNeedsNewWorkEvidence(t *testing.T) {
	for _, outcome := range []string{"rejected", "unknown", "terminal", "early completion"} {
		t.Run(outcome, func(t *testing.T) {
			var work mainTurnOwnership
			beginTestSubmit(t, &work)
			require.True(t, work.observeStarted("turn-a", 10))
			require.True(t, work.observeCompleted("turn-a", 10))
			work.acceptSubmit("turn-a", true)
			require.Empty(t, work.activeTurnID())
			before := beginTestSubmit(t, &work)
			assert.False(t, work.observeStarted("turn-a", 10))
			assert.False(t, work.observeCompleted("turn-a", 10))
			assert.False(t, work.acceptRequest("turn-a"))
			assert.False(t, work.acceptsContent("turn-a"))
			switch outcome {
			case "rejected", "unknown":
				work.failSubmit(before, outcome == "unknown")
			case "terminal":
				work.acceptSubmit("turn-a", false)
			case "early completion":
				require.True(t, work.observeCompleted("turn-a", 20))
				work.acceptSubmit("turn-a", true)
			}
			assert.Empty(t, work.activeTurnID())
			assert.False(t, work.observeStarted("turn-a", 30))
			assert.False(t, work.acceptRequest("turn-a"))
		})
	}
}

func TestNewerTurnSurvivesStaleCompletion(t *testing.T) {
	var work mainTurnOwnership
	require.True(t, work.observeStarted("turn-a", 10))
	require.True(t, work.observeCompleted("turn-a", 0))
	beginTestSubmit(t, &work)
	require.True(t, work.observeStarted("turn-a", 20))
	require.False(t, work.observeCompleted("turn-a", 10))
	require.True(t, work.acceptRequest("turn-a"))
	require.True(t, work.observeCompleted("turn-a", 19))
	work.acceptSubmit("turn-a", true)
	assert.Empty(t, work.activeTurnID())
}

func TestUnknownWriteKeepsWorkUnsettled(t *testing.T) {
	var work mainTurnOwnership
	setUnknownTestSubmit(t, &work)
	_, admitted := work.beginSubmit()
	assert.True(t, admitted)
	assert.Equal(t, uint64(1), work.unknownSubmits)
}

func TestLateCompletionPreservesUnknownSubmission(t *testing.T) {
	var work mainTurnOwnership
	require.True(t, work.observeStarted("old", 1))
	work.observeIdle()
	setUnknownTestSubmit(t, &work)
	work.observeIdle()
	require.False(t, work.acceptRequest("old"))
	require.True(t, work.observeCompleted("old", 1))
	require.True(t, work.acceptRequest("new"))
	assert.Equal(t, "new", work.activeTurnID())
}

func TestWriteFailureDoesNotRearmAfterTurnEvidence(t *testing.T) {
	var work mainTurnOwnership
	before := beginTestSubmit(t, &work)
	require.True(t, work.observeStarted("turn-a", 0))
	work.failSubmit(before, true)
	assert.Zero(t, work.unknownSubmits)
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
		name string
		err  error
		want bool
	}{
		{
			name: "written without response",
			err: &codex.CallError{
				Method:   "turn/start",
				Dispatch: codex.OutcomeUnknown,
				Cause:    context.Canceled,
			},
			want: true,
		},
		{
			name: "rejected before write",
			err: &codex.CallError{
				Method:   "turn/start",
				Dispatch: codex.NotSent,
				Cause:    context.Canceled,
			},
		},
		{
			name: "native rejection",
			err: &codex.CallError{
				Method:   "turn/start",
				Dispatch: codex.Responded,
				Cause:    &codex.RPCError{Code: -32602, Message: "invalid"},
			},
		},
		{
			name: "untyped failure",
			err:  errors.New("transport failed"),
			want: true,
		},
		{
			name: "validated before writing",
			err:  codex.ErrInvalidInput,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, submitOutcomeUnknown(test.err))
		})
	}
}

func TestCompletionConsumesOneUnknownSubmit(t *testing.T) {
	var work mainTurnOwnership
	setUnknownTestSubmit(t, &work)
	setUnknownTestSubmit(t, &work)
	require.True(t, work.observeCompleted("A", 1))
	require.False(t, work.observeCompleted("A", 1))
	require.False(t, work.acceptRequest("A"))
	require.True(t, work.observeCompleted("B", 2))
	require.False(t, work.acceptRequest("unrelated"))
}
