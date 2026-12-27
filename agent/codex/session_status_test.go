package agentcodex_test

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/codex"
)

const codexWaitingFrame = `<{"method":"thread/status/changed","params":{"threadId":"root-a","status":{"type":"active","activeFlags":["waitingOnApproval"]}}}`

func TestSessionStatusFollowsRootNotifications(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const unscopedIdle = `<{"method":"thread/status/changed","params":{"threadId":"root-a","status":{"type":"idle"}}}`
	const resolved = `<{"method":"serverRequest/resolved","params":{"threadId":"root-a","requestId":"status-approval"}}`
	const completed = `<{"method":"turn/completed","params":{"threadId":"root-a","turn":{"id":"turn-a","items":[],"status":"completed"}}}`
	approval := commandApprovalRequest("status-approval")
	frames := interactionThreadFrames(
		`>{"id":93,"method":"turn/start","params":{"input":[{"text":"run","type":"text"}],"threadId":"root-a"}}`,
		`<{"id":93,"result":{"turn":{"id":"turn-a","items":[],"status":"inProgress"}}}`,
		unscopedIdle,
		codexTurnStartedFrame,
		codexWaitingFrame,
		approval,
		`>{"id":"status-approval","result":{"decision":"accept"}}`,
		resolved,
		unscopedIdle,
		completed,
	)
	frames = append(frames, codexCloseFrames(94, "root-a")...)
	var start, resolution, completion *gatedFrameReader
	session, stream := openControlledInteractionSession(t, ctx, frames, testStreamWrappers{
		reader: func(reader io.ReadCloser) io.ReadCloser {
			start = newGatedFrameReader(reader, []byte(`"turn/started"`))
			resolution = newMatchingFrameReader(start, matchResolution("root-a", codex.StringID("status-approval")))
			completion = newGatedFrameReader(resolution, []byte(`"turn/completed"`))
			return completion
		},
	})
	t.Cleanup(start.releaseOnce)
	t.Cleanup(resolution.releaseOnce)
	t.Cleanup(completion.releaseOnce)
	assert.Equal(t, agent.StateIdle, session.Status().State)
	submitInteractionTurn(t, ctx, session)
	awaitSignal(t, start.entered, "native turn start")
	assert.Equal(t, agent.StateIdle, session.Status().State)
	assert.Equal(t, []agent.BackgroundWork{}, session.Status().Background)
	require.NotImplements(t, (*agent.BackgroundCanceler)(nil), session)
	start.releaseOnce()
	idle := nextEvent(t, ctx, stream)
	require.Equal(t, agent.StateIdle, payloadOf[agent.StateUpdatePayload](t, idle).State)
	requireCodexRaw(t, idle, unscopedIdle)
	started := nextEvent(t, ctx, stream)
	require.Equal(t, agent.StateIdle, payloadOf[agent.StateUpdatePayload](t, started).State)
	requireCodexRaw(t, started, codexTurnStartedFrame)
	requiresAction := nextEvent(t, ctx, stream)
	require.Equal(t, agent.StateRequiresAction, payloadOf[agent.StateUpdatePayload](t, requiresAction).State)
	requireCodexRaw(t, requiresAction, codexWaitingFrame)
	requested := nextEvent(t, ctx, stream)
	ref := payloadOf[agent.InteractionRequestedPayload](t, requested).Interaction
	requireCodexRaw(t, requested, approval)
	assert.Equal(t, agent.StateRequiresAction, session.Status().State)

	// Let the write receipt settle before delivering the server resolution.
	receipt, err := session.Answer(ctx, ref, agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "allow-once"})
	require.NoError(t, err)
	require.Equal(t, ref, receipt.Interaction)
	require.Equal(t, new(true), receipt.Acceptance.Sent)
	resolution.releaseOnce()
	requireLedgerSettlement(t, ctx, stream, resolved, agent.InteractionClosedPayload{
		Interaction: ref,
		Outcome:     agent.InteractionAnswered,
		Reason:      "native_resolved",
	}, false)

	completion.releaseOnce()
	require.Equal(t, agent.StateIdle, nextState(t, ctx, stream))
	terminal := nextEvent(t, ctx, stream)
	require.Equal(t, agent.StateIdle, payloadOf[agent.StateUpdatePayload](t, terminal).State)
	requireCodexRaw(t, terminal, completed)
	assert.Equal(t, agent.StateIdle, session.Status().State)
	require.NoError(t, session.Close(ctx))
	assert.Equal(t, agent.StateUnknown, session.Status().State)
	_, err = stream.Next(ctx)
	require.ErrorIs(t, err, io.EOF)
}
