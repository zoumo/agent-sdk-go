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
	source := t.TempDir()
	const config = `{"providers":{"magpie":{"package":"@ai-sdk/openai-compatible","settings":{"baseURL":"http://127.0.0.1:3425/v1","apiKey":"local"},"models":{"group/free-worker":{"name":"free-worker","capabilities":{"tools":true}}}}},"model":"magpie/group/free-worker"}`
	require.NoError(t, os.WriteFile(filepath.Join(source, "opencode.json"), []byte(config), 0o600))
	t.Setenv("OPENCODE_CONFIG_DIR", source)
	t.Setenv("OPENCODE_CONFIG", "")
	t.Setenv("OPENCODE_CONFIG_CONTENT", "")
	t.Setenv("OPENCODE_DB", "")
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	home, err := opencode.PrepareIndependentConfigHome()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(home)) })
	dir := filepath.Join(home, "project")
	require.NoError(t, os.Mkdir(dir, 0o700))
	return ctx, bin, dir, []string{
		"HOME=" + home, "USERPROFILE=" + home, "TMPDIR=" + home, "PATH=/usr/bin:/bin",
		"XDG_CONFIG_HOME=" + filepath.Join(home, ".config"), "XDG_DATA_HOME=" + filepath.Join(home, ".local", "share"),
		"XDG_CACHE_HOME=" + filepath.Join(home, ".cache"), "XDG_STATE_HOME=" + filepath.Join(home, ".local", "state"),
		"OPENCODE_CONFIG_PROJECT_DISABLE=1",
	}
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
	s, err := core.Open(ctx, agent.OpenOptions{Cwd: dir, Config: agent.SessionConfig{Model: "magpie/group/free-worker"}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close(ctx) })
	_, err = s.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "Reply exactly LAUNCHED without using tools."}}}})
	require.NoError(t, err)
	requireReply(t, ctx, s, "LAUNCHED")
	require.NoError(t, s.Close(ctx))
	require.NoError(t, core.Stop(ctx))
	require.NoError(t, core.Wait(ctx))
}

func liveServer(t *testing.T) (context.Context, string, *opencode.Client, *agentopencode.Core) {
	t.Helper()
	ctx, bin, dir, env := liveProject(t)
	opts := agentopencode.ConnectOptions{Password: rand.Text(), MaxConnsPerHost: 1}
	cmd := exec.CommandContext(ctx, bin, "serve", "--stdio", "--port", "0")
	cmd.Dir = dir
	env = append(env, "OPENCODE_SERVER_PASSWORD="+opts.Password)
	cmd.Env = env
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
	t.Cleanup(func() { _ = client.Close() })
	info, err := client.Info(ctx)
	require.NoError(t, err)
	require.Equal(t, "2.6.4", info.Version)
	core := agentopencode.New(agentopencode.Config{Connect: &opts})
	_, err = core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = core.Stop(ctx) })
	return ctx, dir, client, core
}

func TestLiveProvider(t *testing.T) {
	ctx, dir, client, core := liveServer(t)
	mcpServer := httptest.NewServer(http.HandlerFunc(serveMCP))
	t.Cleanup(mcpServer.Close)
	var sessions []agent.Session
	var aliases []string
	labels := []string{"ALPHA", "BETA"}
	for _, label := range labels {
		s, err := core.Open(ctx, agent.OpenOptions{
			Cwd: dir, Config: agent.SessionConfig{Model: "magpie/group/free-worker"},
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

func TestLiveIndependentApprovals(t *testing.T) {
	ctx, dir, client, core := liveServer(t)
	s, err := core.Open(ctx, agent.OpenOptions{Cwd: dir, Config: agent.SessionConfig{Model: "magpie/group/free-worker"}, DisableNativeEvents: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close(ctx) })
	events, err := s.Events()
	require.NoError(t, err)
	rules := opencode.PermissionRuleset{{Action: "probe", Resource: "*", Effect: "ask"}}
	require.NoError(t, client.UpdateSession(ctx, s.ID(), &opencode.SessionUpdateRequest{Permissions: &rules}))
	results := make(chan error, 2)
	var refs []agent.InteractionRef
	for _, resource := range []string{"one", "two"} {
		go func() {
			_, err := client.CreatePermission(ctx, s.ID(), &opencode.PermissionCreateRequest{Action: "probe", Resources: []string{resource}})
			results <- err
		}()
		event, err := events.Next(ctx)
		require.NoError(t, err)
		refs = append(refs, event.Payload.(agent.InteractionRequestedPayload).Interaction)
	}
	_, err = s.Answer(ctx, refs[0], agent.PermissionAnswer{Outcome: agent.PermissionCancelled})
	require.Equal(t, agent.ErrorUnsupported, agent.CodeOf(err))
	_, err = s.Answer(ctx, refs[0], agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "reject"})
	require.ErrorContains(t, err, agent.ErrorReasonPermissionOptionNotOffered)
	for i, ref := range refs {
		pending, err := client.ListPermissions(ctx, s.ID())
		require.NoError(t, err)
		require.Len(t, pending, len(refs)-i)
		_, err = s.Answer(ctx, ref, agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "once"})
		require.NoError(t, err)
		require.NoError(t, <-results)
		event, err := events.Next(ctx)
		require.NoError(t, err)
		require.Equal(t, agent.InteractionClosedPayload{Interaction: ref, Outcome: agent.InteractionAnswered}, event.Payload)
	}
}

func TestLiveControl(t *testing.T) {
	ctx, dir, client, core := liveServer(t)
	s, err := core.Open(ctx, agent.OpenOptions{Cwd: dir, Config: agent.SessionConfig{Model: "magpie/group/free-worker"}, DisableNativeEvents: true, Tools: agent.ToolOptions{RestrictLocal: true, DisableSubagents: true}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close(ctx) })
	events, err := s.Events()
	require.NoError(t, err)
	next := func(kind agent.EventType) agent.Payload {
		t.Helper()
		for {
			e, err := events.Next(ctx)
			require.NoError(t, err)
			if e.Type() == kind {
				return e.Payload
			}
		}
	}
	var form opencode.FormCreateRequest
	require.NoError(t, json.Unmarshal([]byte(`{"title":"Probe","fields":[{"key":"q","type":"string","required":true}]}`), &form))
	_, err = client.CreateForm(ctx, s.ID(), &form)
	require.NoError(t, err)
	request := next(agent.EventInteractionRequested).(agent.InteractionRequestedPayload)
	require.Equal(t, agent.InteractionForm, request.Request.Kind)
	_, err = s.Answer(ctx, request.Interaction, agent.FormAnswer{Outcome: agent.FormAccept, Content: map[string]any{"q": "ok"}})
	require.NoError(t, err)
	require.Equal(t, agent.InteractionAnswered, next(agent.EventInteractionClosed).(agent.InteractionClosedPayload).Outcome)
	_, err = client.CreateForm(ctx, s.ID(), &form)
	require.NoError(t, err)
	request = next(agent.EventInteractionRequested).(agent.InteractionRequestedPayload)
	_, err = s.Answer(ctx, request.Interaction, agent.FormAnswer{Outcome: agent.FormCancel})
	require.NoError(t, err)
	require.Equal(t, agent.InteractionCancelled, next(agent.EventInteractionClosed).(agent.InteractionClosedPayload).Outcome)
	t.Log("form answered and second form canceled")
	rules := opencode.PermissionRuleset{{Action: "*", Resource: "*", Effect: "deny"}, {Action: "probe", Resource: "*", Effect: "ask"}}
	require.NoError(t, client.UpdateSession(ctx, s.ID(), &opencode.SessionUpdateRequest{Permissions: &rules}))
	result := make(chan error, 1)
	go func() {
		_, err := client.CreatePermission(ctx, s.ID(), &opencode.PermissionCreateRequest{Action: "probe", Resources: []string{"demo"}})
		result <- err
	}()
	request = next(agent.EventInteractionRequested).(agent.InteractionRequestedPayload)
	require.Equal(t, agent.InteractionPermission, request.Request.Kind)
	_, err = s.Answer(ctx, request.Interaction, agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "once"})
	require.NoError(t, err)
	require.NoError(t, <-result)
	require.Equal(t, agent.InteractionAnswered, next(agent.EventInteractionClosed).(agent.InteractionClosedPayload).Outcome)
	t.Log("permission answered")
	receipt, err := s.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "Write out the integers from 1 to 300. Do not use tools."}}}})
	require.NoError(t, err)
	require.Equal(t, receipt.Submission, next(agent.EventUserMessage).(agent.UserMessage).MessageID)
	require.Equal(t, agent.StateRunning, next(agent.EventSessionStateUpdate).(agent.StateUpdatePayload).State)
	second, err := s.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "Use one line per number."}}}})
	require.NoError(t, err)
	require.NotEqual(t, receipt.Submission, second.Submission)
	require.Equal(t, second.Submission, next(agent.EventUserMessage).(agent.UserMessage).MessageID)
	require.Equal(t, agent.StateRunning, s.Status().State)
	t.Log("second input enqueued during execution")
	ack, err := s.Interrupt(ctx, agent.InterruptOptions{OncePerTarget: true})
	require.NoError(t, err)
	require.Equal(t, agent.InterruptAcknowledged, ack.Result)
	require.Equal(t, "interrupted", next(agent.EventSessionStateUpdate).(agent.StateUpdatePayload).StopReason)
	t.Log("execution interrupted")
}
