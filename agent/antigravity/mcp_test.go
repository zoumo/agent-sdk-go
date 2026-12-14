package antigravity_test

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

func TestMCPToolIdentityFollowsNativeCall(t *testing.T) {
	session, peer, ctx := runningSession(t)
	stream, err := session.Events()
	require.NoError(t, err)
	nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)

	for index, testCase := range []struct {
		name     string
		args     map[string]any
		provider agent.ToolProvider
	}{
		{"call_mcp_tool", map[string]any{"ServerName": "fixture", "ToolName": "read_marker", "Arguments": map[string]any{"nonce": "pepper"}}, "mcp:fixture"},
		{"call_mcp_tool", map[string]any{"ToolName": "read_marker"}, agent.ToolProviderAgent},
		{"read_file", map[string]any{"ServerName": "fixture", "ToolName": "read_marker"}, agent.ToolProviderAgent},
		{"mcp__fixture__read_marker", nil, "mcp:fixture"},
	} {
		toolID := "tool-" + strconv.Itoa(index)
		peer.update(t, map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": toolID, "name": testCase.name,
			"kind": "execute", "status": "in_progress", "rawInput": testCase.args,
		})
		peer.update(t, map[string]any{
			"sessionUpdate": "tool_call_update", "toolCallId": toolID, "status": "completed",
		})
		call := nextEvent(t, ctx, stream, agent.EventAgentToolCall)
		projected := call.Payload.(agent.ToolCallPayload)
		assert.Equal(t, toolID, projected.ToolCallID)
		assert.Equal(t, testCase.name, projected.ToolName)
		assert.Equal(t, testCase.provider, projected.Provider)
		if testCase.args != nil {
			assert.Equal(t, testCase.args, projected.RawInput)
		}
		result := nextEvent(t, ctx, stream, agent.EventAgentToolResult)
		completed := result.Payload.(agent.ToolResultPayload)
		assert.Equal(t, toolID, completed.ToolCallID)
		assert.Equal(t, call.ItemID, result.ItemID)
		assert.Equal(t, projected.ToolName, completed.ToolName)
		assert.Equal(t, projected.Provider, completed.Provider)
	}
}
