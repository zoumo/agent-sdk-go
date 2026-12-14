package agentcodex_test

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

func TestSessionStatusAcceptedTurnIgnoresUnscopedIdle(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	frames := interactionThreadFrames(
		`>{"id":93,"method":"turn/start","params":{"input":[{"text":"run","type":"text"}],"threadId":"root-a"}}`,
		`<{"id":93,"result":{"turn":{"id":"turn-a","items":[],"status":"inProgress"}}}`,
		`<{"method":"thread/status/changed","params":{"threadId":"root-a","status":{"type":"idle"}}}`,
		codexTurnStartedFrame,
		commandApprovalRequest("status-approval"),
		`>{"id":"status-approval","result":{"decision":"accept"}}`,
		`<{"method":"serverRequest/resolved","params":{"threadId":"root-a","requestId":"status-approval"}}`,
		`<{"method":"turn/completed","params":{"threadId":"root-a","turn":{"id":"turn-a","items":[],"status":"completed"}}}`,
	)
	frames = append(frames, codexCloseFrames(94, "root-a")...)
	var gate, completion *gatedFrameReader
	session, stream := openControlledInteractionSession(t, ctx, frames, testStreamWrappers{
		reader: func(reader io.ReadCloser) io.ReadCloser {
			gate = newGatedFrameReader(reader, []byte(`"turn/started"`))
			completion = newGatedFrameReader(gate, []byte(`"turn/completed"`))
			return completion
		},
	})
	t.Cleanup(gate.releaseOnce)
	t.Cleanup(completion.releaseOnce)
	assert.Equal(t, agent.StateUnknown, session.Status().State)
	submitInteractionTurn(t, ctx, session)
	awaitSignal(t, gate.entered, "native turn start")
	assert.Equal(t, agent.StateRunning, session.Status().State)
	assert.Equal(t, []agent.BackgroundWork{}, session.Status().Background)
	require.Equal(t, agent.ErrorUnsupported, agent.CodeOf(session.CancelBackground(ctx, nil)))
	gate.releaseOnce()
	require.Equal(t, agent.StateRunning, nextState(t, ctx, stream))
	require.Equal(t, agent.StateRequiresAction, nextState(t, ctx, stream))
	requested := nextInteractionRequested(t, ctx, stream)
	assert.Equal(t, agent.StateRequiresAction, session.Status().State)
	_, err := session.Answer(ctx, requested.Interaction, agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "allow-once"})
	require.NoError(t, err)
	require.IsType(t, agent.InteractionClosedPayload{}, nextEvent(t, ctx, stream).Payload)
	require.Equal(t, agent.StateRunning, nextState(t, ctx, stream))
	completion.releaseOnce()
	require.Equal(t, agent.StateIdle, nextState(t, ctx, stream))
	assert.Equal(t, agent.StateIdle, session.Status().State)
	require.NoError(t, session.Close(ctx))
	assert.Equal(t, agent.StateUnknown, session.Status().State)
}
