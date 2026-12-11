package e2e_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/client/claude"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/mcpe2e"
	"github.com/zoumo/agent-sdk-go/mcp"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestNativeSDKMCPInitializeLive(t *testing.T) {
	mcpe2e.RequireOptIn(t, "CLAUDE_E2E", "SDK_REAL_AGENT_E2E")
	cli, version := mcpe2e.RequireCLI(t, "CLAUDE_E2E_CLI", "CLAUDE_MCP_E2E_VERSION")
	require.Equal(t, "2.1.341", version)
	for _, operation := range []string{"open", "resume"} {
		t.Run(operation, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			model := mcpe2e.StartClaudeModel(t, "controlled-mcp-probe")
			cwd := t.TempDir()
			options := claude.SessionOptions{
				CLIPath: cli, WorkDir: cwd, Model: model.Model, ClaimSession: true,
				Env:             processenv.Complete(mcpe2e.ClaudeEnv(t, model.Endpoint, model.Model)),
				StrictMCPConfig: true,
				SDKMCPServers:   []string{"fixture"},
			}
			if operation == "resume" {
				bootstrapOptions := options
				bootstrapOptions.SDKMCPServers = nil
				bootstrap, err := claude.Open(ctx, bootstrapOptions)
				require.NoError(t, err)
				t.Cleanup(func() { _ = bootstrap.Abort() })
				result, _ := runNativeMCPTurn(t, ctx, bootstrap, "MCP_BOOTSTRAP")
				options.ClaimSession, options.ResumeID = false, result.SessionID
				require.NotEmpty(t, options.ResumeID)
				require.NoError(t, bootstrap.Close())
			}
			nativeArgs, err := claude.NativeArgs(options)
			require.NoError(t, err)
			require.Contains(t, nativeArgs, "--await-initialize")
			for _, arg := range nativeArgs {
				require.False(t, strings.HasPrefix(arg, "--mcp-config"), "SDK-hosted MCP must not use argv: %s", arg)
			}

			var random [16]byte
			_, err = rand.Read(random[:])
			require.NoError(t, err)
			marker := "REPLAY_MCP_" + hex.EncodeToString(random[:])
			methods := &sdkMCPMethods{}
			options.HandleSDKMCP = func(ctx context.Context, request claude.IncomingRequest) error {
				return replySDKMCPFixture(ctx, request, marker, methods)
			}
			session, err := claude.Open(ctx, options)
			require.NoError(t, err)
			t.Cleanup(func() { _ = session.Abort() })

			result, init := runNativeMCPTurn(t, ctx, session, "Call the fixture MCP tool once.")
			var status []struct{ Name, Status string }
			require.NoError(t, json.Unmarshal(init.MCPServers, &status))
			require.Len(t, status, 1)
			require.Equal(t, "fixture", status[0].Name)
			require.Equal(t, "connected", status[0].Status)
			require.Contains(t, init.Tools, "mcp__fixture__replay_token")
			require.Contains(t, string(result.Raw), marker)
			require.Equal(t, 1, methods.calls())
			require.Contains(t, methods.seen(), "initialize")
			require.Contains(t, methods.seen(), "tools/list")
			require.Contains(t, methods.seen(), "tools/call")
			if operation == "resume" {
				require.Equal(t, options.ResumeID, init.SessionID)
				require.Equal(t, options.ResumeID, result.SessionID)
			}
			require.NoError(t, session.Close())
			require.NoError(t, session.Err())
		})
	}
}

type sdkMCPMethods struct {
	mu      sync.Mutex
	methods []string
	call    int
}

func (m *sdkMCPMethods) add(method string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.methods = append(m.methods, method)
	if method == "tools/call" {
		m.call++
	}
}

func (m *sdkMCPMethods) seen() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.methods...)
}

func (m *sdkMCPMethods) calls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.call
}

func replySDKMCPFixture(ctx context.Context, incoming claude.IncomingRequest, marker string, methods *sdkMCPMethods) error {
	request, err := incoming.MCPRequest()
	if err != nil {
		return err
	}
	if request.ServerName != "fixture" {
		return errors.New("unexpected SDK MCP server name")
	}
	var rpc struct {
		JSONRPC string          `json:"jsonrpc"`
		Method  string          `json:"method"`
		ID      json.RawMessage `json:"id"`
		Params  struct {
			Name string `json:"name"`
		} `json:"params"`
	}
	if err := json.Unmarshal(request.Message, &rpc); err != nil {
		return err
	}
	if rpc.JSONRPC != "2.0" {
		return errors.New("SDK MCP request is not JSON-RPC 2.0")
	}
	methods.add(rpc.Method)
	response := struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id,omitempty"`
		Result  any             `json:"result"`
	}{JSONRPC: "2.0", ID: rpc.ID}
	switch rpc.Method {
	case "initialize":
		response.Result = map[string]any{
			"protocolVersion": "2025-11-25",
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]string{"name": "fixture", "version": "1.0.0"},
		}
	case "notifications/initialized":
		response.Result = struct{}{}
	case "tools/list":
		response.Result = map[string]any{"tools": []map[string]any{{
			"name": "replay_token", "description": "Return the synthetic replay marker.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		}}}
	case "tools/call":
		if rpc.Params.Name != "replay_token" {
			return errors.New("SDK MCP fixture received an unexpected tool")
		}
		response.Result = map[string]any{
			"content": []map[string]string{{"type": "text", "text": marker}},
			"isError": false,
		}
	default:
		return errors.New("SDK MCP fixture received an unexpected method")
	}
	payload, err := json.Marshal(response)
	if err != nil {
		return err
	}
	return incoming.ReplyMCP(ctx, payload)
}

func TestNativeExternalMCPInitializeLive(t *testing.T) {
	mcpe2e.RequireOptIn(t, "CLAUDE_E2E", "SDK_REAL_AGENT_E2E")
	cli, version := mcpe2e.RequireCLI(t, "CLAUDE_E2E_CLI", "CLAUDE_MCP_E2E_VERSION")
	require.Equal(t, "2.1.341", version)
	for _, transport := range []mcp.Transport{mcp.TransportStdio, mcp.TransportHTTP} {
		for _, operation := range []string{"open", "resume"} {
			t.Run(string(transport)+"/"+operation, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
				defer cancel()
				model := mcpe2e.StartClaudeModel(t, "controlled-mcp-probe")
				cwd := t.TempDir()
				options := claude.SessionOptions{
					CLIPath: cli, WorkDir: cwd, Model: model.Model, ClaimSession: true,
					Env:             processenv.Complete(mcpe2e.ClaudeEnv(t, model.Endpoint, model.Model)),
					StrictMCPConfig: true,
				}
				if operation == "resume" {
					bootstrap, err := claude.Open(ctx, options)
					require.NoError(t, err)
					t.Cleanup(func() { _ = bootstrap.Abort() })
					result, _ := runNativeMCPTurn(t, ctx, bootstrap, "MCP_BOOTSTRAP")
					options.ClaimSession, options.ResumeID = false, result.SessionID
					require.NotEmpty(t, options.ResumeID)
					require.NoError(t, bootstrap.Close())
				}
				fixture := mcpe2e.StartClaudeFixture(
					t, filepath.Join(cwd, "fixture"), string(transport), mcpe2e.MCPDual)
				token := rand.Text()
				requireFixtureCredential(t, &fixture.Server, token)
				options.MCPServers = []mcp.Server{fixture.Server}
				session, err := claude.Open(ctx, options)
				require.NoError(t, err)
				t.Cleanup(func() { _ = session.Abort() })
				t.Log("native Open accepted the mcp_servers_applied acknowledgment")

				result, init := runNativeMCPTurn(t, ctx, session, "Call the fixture MCP tool once.", token)
				var status []struct{ Name, Status string }
				require.NoError(t, json.Unmarshal(init.MCPServers, &status))
				require.Len(t, status, 1)
				require.Equal(t, "fixture", status[0].Name)
				require.Equal(t, "connected", status[0].Status)
				require.Contains(t, init.Tools, "mcp__fixture__replay_token")

				receipts := fixture.ReadClaudeReceipts(t)
				require.Len(t, receipts, 1)
				require.Equal(t, "replay_token", receipts[0].Tool)
				require.Equal(t, string(transport), receipts[0].Transport)
				require.True(t, bytes.Contains(result.Raw, []byte(receipts[0].Marker)), "successful result did not return the fixture marker")
				if operation == "resume" {
					require.Equal(t, options.ResumeID, init.SessionID)
					require.Equal(t, options.ResumeID, result.SessionID)
				}
				require.NoError(t, session.Close())
				require.NoError(t, session.Err())
				t.Log("credential-gated server connected, tools/list advertised replay_token, tools/call returned one marker, Close succeeded")
			})
		}
	}
}

func requireFixtureCredential(t *testing.T, server *mcp.Server, token string) {
	t.Helper()
	if server.Transport == mcp.TransportStdio {
		path := filepath.Join(t.TempDir(), "expected")
		require.NoError(t, os.WriteFile(path, []byte(token), 0o600))
		const check = `const expected = require('node:fs').readFileSync(process.argv.splice(1, 1)[0], 'utf8');
if (process.env.FIXTURE_TOKEN !== expected) process.exit(8);
require(process.argv[1]);`
		server.Args = append([]string{"-e", check, "--", path}, server.Args...)
		server.Env = []mcp.NamedValue{mcp.Literal("FIXTURE_TOKEN", token)}
		return
	}
	endpoint, err := url.Parse(server.URL)
	require.NoError(t, err)
	path := endpoint.Path
	endpoint.Path = ""
	authorization := "Bearer " + token
	proxy := httputil.NewSingleHostReverseProxy(endpoint)
	guard := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") != authorization {
			writer.WriteHeader(http.StatusForbidden)
			return
		}
		proxy.ServeHTTP(writer, request)
	}))
	t.Cleanup(guard.Close)
	server.URL = guard.URL + path
	server.Headers = []mcp.NamedValue{mcp.Literal("Authorization", authorization)}
}

func runNativeMCPTurn(t *testing.T, ctx context.Context, session *claude.Session, prompt string, sensitive ...string) (claude.Event, *claude.SystemEvent) {
	t.Helper()
	submission, err := session.Submit(ctx, claude.Input{Text: prompt})
	require.NoError(t, err)
	require.True(t, submission.Written)
	var init *claude.SystemEvent
	for {
		received, err := session.Receive(ctx)
		require.NoError(t, err)
		for _, token := range sensitive {
			require.False(t, bytes.Contains(received.Raw, []byte(token)), "the MCP credential appeared in a received frame")
		}
		if received.Request != nil {
			require.Equal(t, "can_use_tool", received.Request.Method())
			permission, err := received.Request.Handle().Metadata()
			require.NoError(t, err)
			require.Equal(t, "mcp__fixture__replay_token", permission.ToolName)
			require.NoError(t, received.Request.Approve(ctx, claude.ApprovalOptions{}))
			t.Log("approved the original permission request for the fixture tool")
			continue
		}
		event := received.Event
		if event == nil {
			continue
		}
		if event.Subtype == "init" && event.System != nil {
			init = event.System
		}
		if event.Result != nil {
			require.NotNil(t, init, "native system init not observed before the result")
			require.False(t, event.Result.IsError)
			return *event, init
		}
	}
}
