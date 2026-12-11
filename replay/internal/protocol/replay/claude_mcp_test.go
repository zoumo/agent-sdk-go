package replay

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClaudeHistoricalSDKMCPInitializationProjection(t *testing.T) {
	actions := []string{
		`>{"type":"control_request","request_id":"init","request":{"subtype":"initialize","hooks":null}}`,
		`<{"type":"control_response","response":{"subtype":"success","request_id":"init","response":{}}}`,
		`<{"type":"control_request","request_id":"mcp","request":{"subtype":"mcp_message","server_name":"fixture","message":{"jsonrpc":"2.0","id":0,"method":"initialize"}}}`,
		`>{"type":"control_response","response":{"subtype":"success","request_id":"mcp","response":{"mcp_response":{"jsonrpc":"2.0","id":0,"result":{}}}}}`,
	}
	input := `{"type":"control_request","request_id":"live-init","request":{"subtype":"initialize","hooks":null,"mcpServers":{"fixture":{"type":"sdk","name":"fixture"}}}}` + "\n" +
		`{"type":"control_response","response":{"subtype":"success","request_id":"mcp","response":{"mcp_response":{"jsonrpc":"2.0","id":0,"result":{}}}}}` + "\n"
	output, consumed, err := exercise(t, "claude", actions, input, "")
	require.NoError(t, err)
	assert.True(t, consumed)
	assert.NotContains(t, output, "mcp_servers_applied")
	assert.Equal(t, strings.Join([]string{
		strings.Replace(actions[1][1:], `"request_id":"init"`, `"request_id":"live-init"`, 1),
		actions[2][1:],
		"",
	}, "\n"), output)
}

func TestClaudeHistoricalExternalMCPInitializationProjectsAcknowledgement(t *testing.T) {
	actions := []string{
		`>{"type":"control_request","request_id":"init","request":{"subtype":"initialize","hooks":null}}`,
		`<{"type":"control_response","response":{"subtype":"success","request_id":"init","response":{}}}`,
		`<{"type":"assistant","session_id":"root","message":{"content":[{"type":"tool_use","id":"tool-1","name":"mcp__fixture__replay_token","input":{}}]}}`,
		`<{"type":"result","session_id":"root","subtype":"success","is_error":false,"result":"done"}`,
	}
	input := `{"type":"control_request","request_id":"live-init","request":{"subtype":"initialize","hooks":null,"mcpServers":{"fixture":{"type":"http","url":"http://127.0.0.1:1234/mcp","headers":{"Authorization":"Bearer secret"}}}}}` + "\n"
	output, consumed, err := exercise(t, "claude", actions, input, "")
	require.NoError(t, err)
	assert.True(t, consumed)
	lines := strings.Split(strings.TrimSuffix(output, "\n"), "\n")
	require.Len(t, lines, 3)
	assert.Contains(t, lines[0], `"mcp_servers_applied":true`)
	assert.Equal(t, actions[2][1:], lines[1])
	assert.Equal(t, actions[3][1:], lines[2])
}

func TestClaudeHistoricalMCPInitializationRejectsUnrecordedServer(t *testing.T) {
	actions := []string{
		`>{"type":"control_request","request_id":"init","request":{"subtype":"initialize","hooks":null}}`,
	}
	input := `{"type":"control_request","request_id":"live-init","request":{"subtype":"initialize","hooks":null,"mcpServers":{"other":{"type":"http","url":"http://127.0.0.1:1234/mcp"}}}}` + "\n"
	_, _, err := exercise(t, "claude", actions, input, "")
	require.ErrorContains(t, err, "unrecorded MCP server")
}

func TestClaudeHistoricalMCPInitializationKeepsRecordedKind(t *testing.T) {
	actions := []string{
		`>{"type":"control_request","request_id":"init","request":{"subtype":"initialize","hooks":null}}`,
		`<{"type":"control_request","request_id":"mcp","request":{"subtype":"mcp_message","server_name":"fixture","message":{"jsonrpc":"2.0","id":0,"method":"initialize"}}}`,
	}
	input := `{"type":"control_request","request_id":"live-init","request":{"subtype":"initialize","hooks":null,"mcpServers":{"fixture":{"type":"stdio","command":"fixture"}}}}` + "\n"
	_, _, err := exercise(t, "claude", actions, input, "")
	require.ErrorContains(t, err, "SDK MCP")
}

func TestClaudeRecordedInitializeWithMCPServersStaysStrict(t *testing.T) {
	actions := []string{
		`>{"type":"control_request","request_id":"init","request":{"subtype":"initialize","hooks":null,"mcpServers":{"fixture":{"type":"http","url":"http://127.0.0.1:1/mcp"}}}}`,
	}
	input := `{"type":"control_request","request_id":"live-init","request":{"subtype":"initialize","hooks":null,"mcpServers":{"fixture":{"type":"http","url":"http://127.0.0.1:2/mcp"}}}}` + "\n"
	_, _, err := exercise(t, "claude", actions, input, "")
	require.ErrorContains(t, err, "client mismatch")
}
