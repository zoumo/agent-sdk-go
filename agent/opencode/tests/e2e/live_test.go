package e2e_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/opencode"
	"github.com/zoumo/agent-sdk-go/client/opencode"
	"github.com/zoumo/agent-sdk-go/mcp"
	"github.com/zoumo/agent-sdk-go/processenv"
)

// OPENCODE_PROVIDER_BIN=/absolute/path/to/opencode go test -count=1 -v ./agent/opencode/tests/e2e
func liveProject(t *testing.T) (context.Context, string, string, []string) {
	t.Helper()
	bin := os.Getenv("OPENCODE_PROVIDER_BIN")
	if bin == "" {
		t.Skip("requires OpenCode 2.6.4 and local Magpie")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	home := t.TempDir()
	dir := filepath.Join(home, "project")
	require.NoError(t, os.Mkdir(dir, 0o700))
	const config = `{"providers":{"magpie":{"package":"@ai-sdk/openai-compatible","settings":{"baseURL":"http://127.0.0.1:3425/v1","apiKey":"local"},"models":{"group/worker":{"name":"worker","capabilities":{"tools":true}}}}},"model":"magpie/group/worker"}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "opencode.json"), []byte(config), 0o600))
	return ctx, bin, dir, []string{"HOME=" + home, "TMPDIR=" + home, "PATH=/usr/bin:/bin"}
}

func requireReply(t *testing.T, ctx context.Context, s agent.Session, want string) {
	t.Helper()
	reader, err := s.Events()
	require.NoError(t, err)
	var output strings.Builder
	for {
		event, err := reader.Next(ctx)
		require.NoError(t, err)
		require.Equal(t, s.ID(), event.SessionID)
		if chunk, ok := event.Payload.(agent.MessageChunk); ok {
			output.WriteString(chunk.Content[0].Text.Text)
		}
		if state, ok := event.Payload.(agent.StateUpdatePayload); ok && state.State == agent.StateIdle {
			require.Equal(t, "succeeded", state.StopReason)
			break
		}
	}
	require.Equal(t, want, strings.TrimSpace(output.String()))
}

func TestLiveLaunch(t *testing.T) {
	ctx, bin, dir, env := liveProject(t)
	core := agentopencode.New(agentopencode.Config{Launch: &agentopencode.LaunchOptions{Executable: bin, Dir: dir, Env: processenv.Complete(env)}})
	_, err := core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, core.Stop(context.Background())) })
	s, err := core.Open(ctx, agent.OpenOptions{Cwd: dir, Config: agent.SessionConfig{Model: "magpie/group/worker"}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close(ctx) })
	_, err = s.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "Reply exactly LAUNCHED without using tools."}}}})
	require.NoError(t, err)
	requireReply(t, ctx, s, "LAUNCHED")
	require.NoError(t, s.Close(ctx))
	require.NoError(t, core.Stop(ctx))
	require.NoError(t, core.Wait(ctx))
}

func TestLiveProvider(t *testing.T) {
	ctx, bin, dir, env := liveProject(t)
	opts := agentopencode.ConnectOptions{Password: rand.Text(), MaxConnsPerHost: 1}
	cmd := exec.CommandContext(ctx, bin, "serve", "--stdio", "--port", "0")
	cmd.Dir = dir
	cmd.Env = append(env, "OPENCODE_SERVER_PASSWORD="+opts.Password)
	in, err := cmd.StdinPipe()
	require.NoError(t, err)
	out, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = in.Close(); require.NoError(t, cmd.Wait()) })
	var ready struct{ URL string }
	require.NoError(t, json.NewDecoder(out).Decode(&ready))
	opts.URL = ready.URL
	client, err := opencode.New(opts)
	require.NoError(t, err)
	defer client.Close()
	info, err := client.Info(ctx)
	require.NoError(t, err)
	require.Equal(t, "2.6.4", info.Version)
	core := agentopencode.New(agentopencode.Config{Connect: &opts})
	_, err = core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = core.Stop(ctx) })
	mcpServer := httptest.NewServer(http.HandlerFunc(serveMCP))
	t.Cleanup(mcpServer.Close)
	var sessions []agent.Session
	var aliases []string
	labels := []string{"ALPHA", "BETA"}
	for _, label := range labels {
		s, err := core.Open(ctx, agent.OpenOptions{
			Cwd: dir, Config: agent.SessionConfig{Model: "magpie/group/worker"},
			AdditionalSystemPrompt: "When asked for your label, reply exactly " + label + ". Do not use tools.",
			Tools:                  agent.ToolOptions{DisableSubagents: true, RestrictLocal: true},
			MCPServers:             []mcp.Server{{Name: "demo", Transport: mcp.TransportHTTP, URL: mcpServer.URL, Headers: []mcp.NamedValue{mcp.Literal("Authorization", "Bearer "+label)}}},
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = s.Close(ctx) })
		sessions = append(sessions, s)
		info, err := client.GetSession(ctx, s.ID())
		require.NoError(t, err)
		require.NotNil(t, info.Permissions)
		rules := *info.Permissions
		require.NotEmpty(t, rules)
		aliases = append(aliases, strings.TrimSuffix(rules[len(rules)-1].Action, "_*"))
		receipt, err := s.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "What is your label?"}}}})
		require.NoError(t, err)
		require.Equal(t, agent.InputApplied, receipt.Result)
	}
	require.NotEqual(t, sessions[0].ID(), sessions[1].ID())
	require.NotEqual(t, aliases[0], aliases[1])
	empty, err := core.Open(ctx, agent.OpenOptions{Cwd: dir})
	require.NoError(t, err)
	t.Cleanup(func() { _ = empty.Close(ctx) })
	for i, s := range append(sessions, empty) {
		for j, name := range aliases {
			effect := "deny"
			if i == j {
				effect = "allow"
			}
			decision, err := client.CreatePermission(ctx, s.ID(), &opencode.PermissionCreateRequest{Action: name + "_probe", Resources: []string{"*"}})
			require.NoError(t, err)
			require.EqualValues(t, effect, decision.Effect)
		}
	}
	for _, action := range []string{"question", "subagent", "read", "edit", "shell"} {
		decision, err := client.CreatePermission(ctx, sessions[0].ID(), &opencode.PermissionCreateRequest{Action: action, Resources: []string{"*"}})
		require.NoError(t, err)
		require.EqualValues(t, "deny", decision.Effect, action)
	}
	require.NoError(t, empty.Close(ctx))
	for i, s := range sessions {
		requireReply(t, ctx, s, labels[i])
		require.NoError(t, s.Close(ctx))
		require.NoError(t, s.Wait(ctx))
		servers, err := client.ListMCP(ctx, dir)
		require.NoError(t, err)
		require.Len(t, servers, len(sessions)-i-1)
	}
	require.NoError(t, core.Stop(ctx))
	require.NoError(t, core.Wait(ctx))
	for _, s := range sessions {
		_, err := client.GetSession(ctx, s.ID())
		require.NoError(t, err)
	}
}

func serveMCP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if auth := r.Header.Get("Authorization"); auth != "Bearer ALPHA" && auth != "Bearer BETA" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var req struct {
		ID     json.RawMessage
		Method string
		Params struct{ ProtocolVersion string }
	}
	if json.NewDecoder(r.Body).Decode(&req) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if req.ID == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if req.Method == "initialize" {
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":%q,"capabilities":{"tools":{}},"serverInfo":{"name":"demo","version":"1"}}}`, req.ID, req.Params.ProtocolVersion)
		return
	}
	fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"probe","inputSchema":{"type":"object","properties":{}}}]}}`, req.ID)
}
