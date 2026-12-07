package mcpe2e

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/mcp"
)

const (
	fixtureModernMeta = `{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}`
	fixtureLegacyVer  = "2025-06-18"
)

type fixtureReply struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code int `json:"code"`
		Data struct {
			Supported []string `json:"supported"`
		} `json:"data"`
	} `json:"error"`
}

func TestClaudeFixtureWireModes(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("Node is required to run the Claude fixture")
	}
	for _, mode := range []MCPMode{MCPDual, MCPModern} {
		for _, transport := range []string{"stdio", "http"} {
			t.Run(string(mode)+"/"+transport, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
				defer cancel()
				root := filepath.Join(t.TempDir(), "nested", "fixture")
				fixture := StartClaudeFixture(t, root, transport, mode)
				replies := callModernFixture(t, ctx, fixture, transport, "replay_token")
				require.Len(t, replies, 3)
				requireModernFixtureReplies(t, replies, "replay_token")
				receipts := fixture.ReadClaudeReceipts(t)
				require.Len(t, receipts, 1)
				require.NotNil(t, receipts[0].Evidence)
				require.Equal(t, "server/discover", receipts[0].Evidence.FirstMethod)
				requireLegacyInitialize(t, ctx, fixture, transport, mode)
				if mode == MCPModern {
					legacyCall := `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"replay_token","arguments":{}}}`
					reply := callFixture(t, ctx, fixture, transport, legacyCall, "", "")
					require.NotNil(t, reply.Error)
					require.Equal(t, -32022, reply.Error.Code)
					require.Len(t, fixture.ReadClaudeReceipts(t), 1)
				}
			})
		}
	}
}

func TestAntigravityFixtureWireModes(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("Node is required to run the Antigravity fixture")
	}
	for _, mode := range []MCPMode{MCPDual, MCPModern} {
		for _, transport := range []string{"stdio", "http"} {
			t.Run(string(mode)+"/"+transport, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
				defer cancel()
				root := filepath.Join(t.TempDir(), "nested", "fixture")
				fixture := StartAntigravityFixture(t, root, transport, mode)
				replies := callModernFixture(t, ctx, fixture, transport, "replay_token")
				require.Len(t, replies, 3)
				requireModernFixtureReplies(t, replies, "replay_token")
				audit := fixture.ReadAntigravityAudit(t)
				audit.Evidence.RequireModern(t, transport, audit.Evidence.Marker)
				require.Equal(t, "server/discover", audit.Evidence.FirstMethod)
				requireLegacyInitialize(t, ctx, fixture, transport, mode)
			})
		}
	}
}

func requireModernFixtureReplies(t *testing.T, replies []fixtureReply, tool string) {
	t.Helper()
	var discovered struct {
		ResultType        string   `json:"resultType"`
		SupportedVersions []string `json:"supportedVersions"`
	}
	require.NoError(t, json.Unmarshal(replies[0].Result, &discovered))
	require.Equal(t, "complete", discovered.ResultType)
	require.Equal(t, []string{"2026-07-28"}, discovered.SupportedVersions)
	var listed struct {
		ResultType string `json:"resultType"`
		Tools      []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	require.NoError(t, json.Unmarshal(replies[1].Result, &listed))
	require.Equal(t, "complete", listed.ResultType)
	require.Len(t, listed.Tools, 1)
	require.Equal(t, tool, listed.Tools[0].Name)
	var called struct {
		ResultType string `json:"resultType"`
		Content    []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	require.NoError(t, json.Unmarshal(replies[2].Result, &called))
	require.Equal(t, "complete", called.ResultType)
	require.Len(t, called.Content, 1)
	require.NotEmpty(t, called.Content[0].Text)
}

func requireLegacyInitialize(t *testing.T, ctx context.Context, fixture *Fixture, transport string, mode MCPMode) {
	t.Helper()
	legacy := `{"jsonrpc":"2.0","id":8,"method":"initialize","params":{"protocolVersion":"` + fixtureLegacyVer + `"}}`
	reply := callFixture(t, ctx, fixture, transport, legacy, "", "")
	if mode == MCPModern {
		require.NotNil(t, reply.Error)
		require.Equal(t, -32022, reply.Error.Code)
		require.Equal(t, []string{"2026-07-28"}, reply.Error.Data.Supported)
		return
	}
	require.Nil(t, reply.Error)
	var initialized struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	require.NoError(t, json.Unmarshal(reply.Result, &initialized))
	require.Equal(t, fixtureLegacyVer, initialized.ProtocolVersion)
}

func callModernFixture(t *testing.T, ctx context.Context, fixture *Fixture, transport, tool string) []fixtureReply {
	t.Helper()
	requests := []struct {
		body   string
		method string
		name   string
	}{
		{`{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{"_meta":` + fixtureModernMeta + `}}`, "server/discover", ""},
		{`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{"_meta":` + fixtureModernMeta + `}}`, "tools/list", ""},
		{`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"` + tool + `","arguments":{},"_meta":` + fixtureModernMeta + `}}`, "tools/call", tool},
	}
	if transport == "stdio" {
		var bodies []string
		for _, request := range requests {
			bodies = append(bodies, request.body)
		}
		return runStdioFixture(t, ctx, fixture.Server, bodies)
	}
	replies := make([]fixtureReply, 0, len(requests))
	for _, request := range requests {
		replies = append(replies, callHTTPFixture(t, ctx, fixture.Server.URL, request.body, request.method, request.name))
	}
	return replies
}

func callFixture(t *testing.T, ctx context.Context, fixture *Fixture, transport, body, method, name string) fixtureReply {
	t.Helper()
	if transport == "stdio" {
		return runStdioFixture(t, ctx, fixture.Server, []string{body})[0]
	}
	return callHTTPFixture(t, ctx, fixture.Server.URL, body, method, name)
}

func runStdioFixture(t *testing.T, ctx context.Context, server mcp.Server, bodies []string) []fixtureReply {
	t.Helper()
	command := exec.CommandContext(ctx, server.Command, server.Args...)
	command.Stdin = strings.NewReader(strings.Join(bodies, "\n") + "\n")
	output, err := command.Output()
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	require.Len(t, lines, len(bodies))
	replies := make([]fixtureReply, 0, len(lines))
	for _, line := range lines {
		replies = append(replies, parseFixtureReply(t, []byte(line)))
	}
	return replies
}

func callHTTPFixture(t *testing.T, ctx context.Context, address, body, method, name string) fixtureReply {
	t.Helper()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, strings.NewReader(body))
	require.NoError(t, err)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	if method != "" {
		request.Header.Set("MCP-Protocol-Version", "2026-07-28")
		request.Header.Set("Mcp-Method", method)
	}
	if name != "" {
		request.Header.Set("Mcp-Name", name)
	}
	response, err := http.DefaultClient.Do(request)
	require.NoError(t, err)
	defer response.Body.Close()
	require.Equal(t, http.StatusOK, response.StatusCode)
	data, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	return parseFixtureReply(t, data)
}

func parseFixtureReply(t *testing.T, data []byte) fixtureReply {
	t.Helper()
	var reply fixtureReply
	require.NoError(t, json.Unmarshal(data, &reply))
	return reply
}
