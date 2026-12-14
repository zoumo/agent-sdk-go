package antigravity_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

func TestBackgroundAsyncToolWaitsForPromptResponse(t *testing.T) {
	s, p, ctx := runningSession(t)
	stream, err := s.Events()
	require.NoError(t, err)
	nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)
	assert.NotNil(t, s.Status().Background)
	assert.Empty(t, s.Status().Background)

	receipt, err := s.StartOrSteer(ctx, textInput("run a command"))
	require.NoError(t, err)
	request := p.next(t, ctx, "session/prompt")
	running := agent.SessionStatus{State: agent.StateRunning, Background: []agent.BackgroundWork{}}

	// Synthetic ACP v1 updates in the observed order.
	p.update(t, map[string]any{
		"sessionUpdate": "tool_call", "toolCallId": "cmd-1", "name": "run_command",
		"kind": "execute", "title": "Run command", "status": "in_progress",
	})
	call := nextEvent(t, ctx, stream, agent.EventAgentToolCall)
	assert.Equal(t, "cmd-1", call.Payload.(agent.ToolCallPayload).ToolCallID)
	p.update(t, map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]any{"type": "text", "text": "waiting for the command"},
	})
	message := nextEvent(t, ctx, stream, agent.EventAgentMessageChunk).Payload.(agent.MessageChunk)
	require.Len(t, message.Content, 1)
	require.NotNil(t, message.Content[0].Text)
	assert.Equal(t, "waiting for the command", message.Content[0].Text.Text)
	assert.Equal(t, running, s.Status())

	forged, err := agent.NewBackgroundCancel(json.RawMessage(`{"toolCallId":"cmd-1"}`))
	require.NoError(t, err)
	assert.Equal(t, agent.ErrorUnsupported, agent.CodeOf(s.CancelBackground(ctx, forged)))

	p.update(t, map[string]any{
		"sessionUpdate": "tool_call_update", "toolCallId": "cmd-1", "status": "completed",
		"rawOutput": map[string]any{"output": "done"},
	})
	result := nextEvent(t, ctx, stream, agent.EventAgentToolResult)
	assert.Equal(t, call.ItemID, result.ItemID)
	payload := result.Payload.(agent.ToolResultPayload)
	assert.Equal(t, "cmd-1", payload.ToolCallID)
	require.NotNil(t, payload.RawOutput)
	assert.Equal(t, map[string]any{"output": "done"}, *payload.RawOutput)
	assert.Equal(t, running, s.Status())

	interrupt, err := s.Interrupt(ctx, agent.InterruptOptions{})
	require.NoError(t, err)
	assert.Equal(t, agent.InterruptAcknowledged, interrupt.Result)
	assert.Equal(t, receipt.Submission, interrupt.Target)
	p.next(t, ctx, "session/cancel")
	assert.Empty(t, p.in)
	assert.Equal(t, running, s.Status())

	p.reply(t, request, map[string]any{"stopReason": "end_turn"})
	settledEvent := nextEvent(t, ctx, stream, agent.EventSessionStateUpdate)
	require.NotNil(t, settledEvent.Native)
	require.Equal(t, "antigravity", settledEvent.Native.AgentType)
	require.Contains(t, string(settledEvent.Native.Raw), `"stopReason":"end_turn"`)
	settled := settledEvent.Payload.(agent.StateUpdatePayload)
	assert.Equal(t, agent.StateRunning, settled.PreviousState)
	idle := agent.SessionStatus{State: agent.StateIdle, Background: []agent.BackgroundWork{}}
	assert.Equal(t, idle, settled.SessionStatus)
	assert.Equal(t, "end_turn", settled.StopReason)
	assert.Equal(t, idle, s.Status())
}
