package simulate

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

func TestNativeLifecycle(t *testing.T) {
	call := agent.ToolCallPayload{ToolCallID: "id", Provider: "mcp", ToolName: "mcp__fixture__replay_token", Kind: "other", Status: "in_progress"}
	result := agent.ToolResultPayload{ToolCallID: call.ToolCallID, Provider: call.Provider, ToolName: call.ToolName, Kind: call.Kind, Status: "failed"}
	var tools lifecycle
	tools.observe(agent.Event{SessionID: "session", EventID: "start", Payload: call})
	for _, field := range []string{"session", "id", "provider", "name", "kind", "pending"} {
		session := "session"
		bad := result
		switch field {
		case "session":
			session = "other"
		case "id":
			bad.ToolCallID = "other"
		case "provider":
			bad.Provider = "mcp:other"
		case "name":
			bad.ToolName = "other"
		case "kind":
			bad.Kind = ""
		case "pending":
			bad.Status = "in_progress"
		}
		tools.observe(agent.Event{SessionID: session, EventID: "end", Payload: bad})
		require.Empty(t, tools.terminal, field)
	}
	tools.observe(agent.Event{SessionID: "session", EventID: "end", Payload: result})
	require.Len(t, tools.terminal, 1)
	trace := nativeTrace{
		{1, "s2c", map[string]any{"type": "response", "data": map[string]any{"sessionId": "session"}}},
		{2, "s2c", map[string]any{"type": "tool_execution_start", "toolCallId": "id", "toolName": call.ToolName}},
		{3, "s2c", map[string]any{"type": "tool_execution_end", "toolCallId": "id", "toolName": call.ToolName, "isError": true}},
	}
	for key := range tools.terminal {
		_, missing := trace[:2].toolPair("pi", key, result.Status)
		require.Zero(t, missing.Ordinal, "disconnect")
		_, wrong := trace.toolPair("pi", key, "completed")
		require.Zero(t, wrong.Ordinal, "incorrect phase")
		start, end := trace.toolPair("pi", key, result.Status)
		require.Equal(t, 2, start.Ordinal)
		require.Equal(t, 3, end.Ordinal)
		key.id = "fabricated"
		_, unknown := trace.toolPair("pi", key, result.Status)
		require.Zero(t, unknown.Ordinal)
	}
}
