package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentcodex "github.com/zoumo/agent-sdk-go/agent/codex"
	"github.com/zoumo/agent-sdk-go/client/codex"
	"github.com/zoumo/agent-sdk-go/client/codex/types"
	"github.com/zoumo/agent-sdk-go/mcp"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestCodexModernMCP(t *testing.T) {
	if os.Getenv("CODEX_E2E_MODERN_MCP") != "1" {
		t.Skip("set CODEX_E2E_MODERN_MCP=1 to run the installed Codex")
	}
	require.Empty(t, os.Getenv("CI"), "real-agent E2E tests are forbidden in CI")
	cli := os.Getenv("CODEX_E2E_CLI")
	require.True(t, filepath.IsAbs(cli), "set CODEX_E2E_CLI to an absolute executable path")
	versionCtx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	version := exec.CommandContext(versionCtx, cli, "--version")
	version.Env = []string{"HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH")}
	output, err := version.Output()
	require.NoError(t, err)
	require.Regexp(t, `^codex(?:-cli)? 0\.177\.3$`, strings.TrimSpace(string(output)))

	for _, transport := range []mcp.Transport{mcp.TransportStdio, mcp.TransportHTTP} {
		t.Run(string(transport), func(t *testing.T) {
			for _, mode := range []string{"modern-only", "dual"} {
				t.Run(mode, func(t *testing.T) {
					for _, phase := range []string{"open", "cold-resume", "warm-attach"} {
						t.Run(phase, func(t *testing.T) {
							checkModernMCP(t, cli, transport, mode, phase)
						})
					}
				})
			}
		})
	}
}

func checkModernMCP(t *testing.T, cli string, transport mcp.Transport, mode, phase string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
	defer cancel()
	home, cwd := t.TempDir(), t.TempDir()
	journal := filepath.Join(home, "mcp-requests.jsonl")
	require.NoError(t, os.WriteFile(journal, nil, 0o600))
	defer func() {
		wire, err := os.ReadFile(journal)
		if err == nil {
			t.Logf("MCP peer observed (JSONL):\n%s", wire)
		}
	}()
	peer := mcpPeer{journal: journal, dual: mode == "dual"}
	options := agent.OpenOptions{
		Cwd: cwd, PermissionPreset: agent.PermissionPresetFullAccess,
		Config: agent.SessionConfig{Model: "gpt-5.4"},
		Tools:  agent.ToolOptions{RestrictLocal: true, DisableSubagents: true},
		MCPServers: []mcp.Server{{
			Name: "wire_probe", Transport: transport,
		}},
	}
	server := &options.MCPServers[0]
	if transport == mcp.TransportHTTP {
		endpoint := httptest.NewServer(peer)
		t.Cleanup(endpoint.Close)
		server.URL = endpoint.URL + "/mcp"
	} else {
		executable, err := os.Executable()
		require.NoError(t, err)
		server.Command = executable
		server.Args = []string{"-test.run=^TestCodexMCPStdioPeer$"}
		server.Env = []mcp.NamedValue{
			mcp.Literal("SDK_CODEX_MCP_JOURNAL", journal),
			mcp.Literal("SDK_CODEX_MCP_MODE", mode),
		}
	}
	model := httptest.NewServer(controlledResponses{phase: phase})
	t.Cleanup(model.Close)
	config := fmt.Sprintf(`model_provider = "controlled"
web_search = "disabled"
[model_providers.controlled]
name = "controlled"
base_url = %q
wire_api = "responses"
request_max_retries = 0
stream_max_retries = 0
`, model.URL+"/v1")
	require.NoError(t, os.WriteFile(filepath.Join(home, "config.toml"), []byte(config), 0o600))
	start := func() *agentcodex.Core {
		core := agentcodex.New(agentcodex.Config{Connection: codex.StdioOptions{
			Executable: cli,
			Args:       []string{"app-server", "--listen", "stdio://"},
			Dir:        cwd,
			Env:        processenv.Complete([]string{"HOME=" + home, "CODEX_HOME=" + home, "PATH=" + os.Getenv("PATH")}),
		}})
		_, err := core.Start(ctx)
		require.NoError(t, err)
		t.Cleanup(func() {
			stopCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
			defer stop()
			require.NoError(t, core.Stop(stopCtx))
		})
		return core
	}

	core := start()
	session, err := core.Open(ctx, options)
	require.NoError(t, err)
	threadID := session.ID()
	require.NotEmpty(t, threadID)
	first := 0
	if phase != "open" {
		runControlledTurn(t, ctx, session, seedPrompt, seedReply, "")
		native, err := core.NativeClient()
		require.NoError(t, err)
		saved, err := native.ReadThread(ctx, types.ThreadReadParams{ThreadID: threadID, IncludeTurns: types.Some(true)})
		require.NoError(t, err)
		require.Equal(t, threadID, saved.Thread.ID)
		require.Len(t, saved.Thread.Turns, 1, "the original native thread must have a completed seed turn")
		require.Equal(t, types.TurnStatusCompleted, saved.Thread.Turns[0].Status)
		require.NoError(t, session.Close(ctx))
		if phase == "cold-resume" {
			require.NoError(t, core.Stop(ctx))
			first = len(readMCPRequests(t, journal))
			core = start()
		}
		native, err = core.NativeClient()
		require.NoError(t, err)
		var loaded struct {
			Data []string `json:"data"`
		}
		require.NoError(t, native.Call(ctx, "thread/loaded/list", struct{}{}, &loaded))
		if phase == "warm-attach" {
			require.Contains(t, loaded.Data, threadID, "the original thread must still be loaded after SDK Close")
		} else {
			require.Empty(t, loaded.Data, "the replacement app-server must start without loaded threads")
		}
		session, err = core.Resume(ctx, agent.ResumeOptions{SessionID: threadID, OpenOptions: options})
		require.NoError(t, err)
		require.Equal(t, threadID, session.ID())
	}
	runControlledTurn(t, ctx, session, probePrompt, probeReply, resultPrefix+phase)
	require.NoError(t, session.Close(ctx))
	wire := readMCPRequests(t, journal)[first:]
	require.NotEmpty(t, wire, "Codex did not send any MCP requests")
	seen := map[int]bool{}
	calls := 0
	for _, request := range wire {
		if len(request.ID) == 0 {
			continue
		}
		if !seen[request.PeerPID] {
			require.True(t, request.isModern(transport == mcp.TransportHTTP), "first MCP request is not modern: %+v", request)
			seen[request.PeerPID] = true
		}
		if request.Method == "tools/call" {
			require.True(t, request.isModern(transport == mcp.TransportHTTP), "tool call is not modern: %+v", request)
			require.Equal(t, probeTool, request.Params.Name)
			require.Equal(t, phase, request.Params.Arguments.Phase)
			calls++
		}
	}
	require.Equal(t, 1, calls, "expected a fresh MCP call for this lifecycle operation")
	t.Logf("%s thread %s, first request %s, tool call %s", phase, threadID, wire[0].Method, modernVersion)
}

func runControlledTurn(t *testing.T, ctx context.Context, session agent.Session, prompt, reply, toolResult string) {
	t.Helper()
	stream, err := session.Events()
	require.NoError(t, err)
	receipt, err := session.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: prompt}}}})
	require.NoError(t, err)
	require.Equal(t, agent.InputAppliedNewWork, receipt.Result)
	var sawReply, sawToolResult bool
	for {
		event, err := stream.Next(ctx)
		require.NoError(t, err)
		require.Equal(t, session.ID(), event.SessionID)
		switch payload := event.Payload.(type) {
		case agent.AgentMessage:
			for _, block := range payload.Content {
				sawReply = sawReply || block.Text != nil && block.Text.Text == reply
			}
		case agent.ToolResultPayload:
			require.Equal(t, agent.ToolProvider("mcp:wire_probe"), payload.Provider)
			require.Equal(t, probeTool, payload.ToolName)
			require.Equal(t, "completed", payload.Status)
			require.NotEmpty(t, toolResult, "the seed turn must not call a tool")
			output, err := json.Marshal(payload.RawOutput)
			require.NoError(t, err)
			require.Contains(t, string(output), toolResult)
			sawToolResult = true
		case agent.StateUpdatePayload:
			if payload.State != nil && *payload.State == agent.StateIdle && payload.StopReason != "" {
				require.Nil(t, payload.Error)
				require.Equal(t, string(types.TurnStatusCompleted), payload.StopReason)
				require.True(t, sawReply, "turn did not complete with the controlled assistant reply")
				require.Equal(t, toolResult != "", sawToolResult)
				return
			}
		case agent.SessionErrorPayload:
			t.Fatalf("Codex turn failed: %+v", payload)
		}
	}
}
