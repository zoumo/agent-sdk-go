package agentopencode_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/opencode"
	"github.com/zoumo/agent-sdk-go/client/opencode"
	"github.com/zoumo/agent-sdk-go/mcp"
)

type peer struct {
	onInstruction   func(string)
	control         http.HandlerFunc
	children        map[string][]opencode.SessionInfo
	t               *testing.T
	frames          chan string
	mu              sync.Mutex
	sessions        map[string]opencode.SessionCreateRequest
	registered      map[string]string
	localConfigs    []opencode.MCPLocalConfig
	instructions    map[string]string
	failAdd         int
	failDelete      bool
	pending         bool
	failInstruction bool
}

func start(t *testing.T) (context.Context, *peer, *agentopencode.Core) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	p := &peer{t: t, frames: make(chan string, 32), sessions: map[string]opencode.SessionCreateRequest{}, registered: map[string]string{}, instructions: map[string]string{}}
	server := httptest.NewServer(http.HandlerFunc(p.handle))
	t.Cleanup(func() { server.CloseClientConnections(); server.Close() })
	endpoint := agentopencode.Endpoint(server.URL)
	endpoint.MaxConnsPerHost = 1
	c := agentopencode.New(agentopencode.Config{Connect: endpoint})
	endpoint.URL = ""
	startCtx, stop := context.WithCancel(ctx)
	caps, err := c.Start(startCtx)
	stop()
	require.NoError(t, err)
	require.True(t, caps.Supports(agent.CapabilityPermissionPresetFullAccess))
	caps.Permissions.Presets.FullAccess = false
	caps, err = c.Start(ctx)
	require.NoError(t, err)
	require.True(t, caps.Supports(agent.CapabilityPermissionPresetFullAccess))
	t.Cleanup(func() { _ = c.Stop(context.Background()) })
	return ctx, p, c
}

func (p *peer) handle(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/event" {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"connected\",\"type\":\"server.connected\",\"data\":{}}\n\n")
		w.(http.Flusher).Flush()
		for {
			select {
			case <-r.Context().Done():
				return
			case frame, ok := <-p.frames:
				if !ok {
					return
				}
				fmt.Fprintf(w, "data: %s\n\n", frame)
				w.(http.Flusher).Flush()
			}
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if p.control != nil && strings.HasPrefix(r.URL.Path, "/api/session/") {
		p.control(w, r)
		return
	}
	name := path.Base(r.URL.Path)
	switch {
	case r.URL.Path == "/api/info":
		fmt.Fprint(w, `{"version":"2.6.4"}`)
	case r.URL.Path == "/api/session" && r.Method == http.MethodGet:
		children := p.children[r.URL.Query().Get("parentID")]
		if children == nil {
			children = []opencode.SessionInfo{}
		}
		assert.NoError(p.t, json.NewEncoder(w).Encode(map[string]any{"data": children}))
	case r.URL.Path == "/api/session" && r.Method == http.MethodPost:
		var req opencode.SessionCreateRequest
		if !assert.NoError(p.t, json.NewDecoder(r.Body).Decode(&req)) || !assert.NotNil(p.t, req.ID) {
			return
		}
		p.sessions[*req.ID] = req
		p.frames <- fmt.Sprintf(`{"id":"first","type":"session.created","data":{},"durable":{"aggregateID":%q}}`, *req.ID)
		assert.NoError(p.t, json.NewEncoder(w).Encode(map[string]any{"data": req}))
	case name == "prompt":
		var req opencode.SessionPromptRequest
		assert.NoError(p.t, json.NewDecoder(r.Body).Decode(&req))
		id := path.Base(path.Dir(r.URL.Path))
		fmt.Fprintf(w, `{"data":{"type":"user","id":%q,"sessionID":%q,"delivery":%q}}`, *req.ID, id, *req.Delivery)
	case name == "sdk.extra" && r.Method == http.MethodPut:
		var req struct{ Value string }
		assert.NoError(p.t, json.NewDecoder(r.Body).Decode(&req))
		id := strings.Split(r.URL.Path, "/")[4]
		if p.onInstruction != nil {
			p.onInstruction(id)
		}
		p.instructions[id] = req.Value
		if p.failInstruction {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case name == "sdk.extra" && r.Method == http.MethodDelete:
		delete(p.instructions, strings.Split(r.URL.Path, "/")[4])
		w.WriteHeader(http.StatusNoContent)
	case r.URL.Path == "/api/mcp":
		entries := []any{}
		status := "connected"
		if len(p.registered) > 0 && p.pending {
			status = "pending"
			p.pending = false
		}
		for key := range p.registered {
			entries = append(entries, map[string]any{"name": key, "status": map[string]string{"status": status}})
		}
		assert.NoError(p.t, json.NewEncoder(w).Encode(map[string]any{"location": map[string]string{"directory": "/remote"}, "data": entries}))
	case strings.HasPrefix(r.URL.Path, "/api/experimental/mcp/") && r.Method == http.MethodPut:
		var req struct {
			Config struct {
				opencode.MCPLocalConfig
				Headers map[string]string
			}
		}
		assert.NoError(p.t, json.NewDecoder(r.Body).Decode(&req))
		if req.Config.Type == "local" {
			p.localConfigs = append(p.localConfigs, req.Config.MCPLocalConfig)
		}
		p.registered[name] = req.Config.Headers["Authorization"]
		if p.failAdd == len(p.registered) {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case strings.HasPrefix(r.URL.Path, "/api/experimental/mcp/") && r.Method == http.MethodDelete:
		if p.failDelete {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		delete(p.registered, name)
		w.WriteHeader(http.StatusNoContent)
	default:
		p.t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

func options(label string) agent.OpenOptions {
	return agent.OpenOptions{
		Cwd: "/remote", Config: agent.SessionConfig{Model: "magpie/group/worker"}, AdditionalSystemPrompt: label,
		Tools:      agent.ToolOptions{DisableSubagents: true, RestrictLocal: true, Elicitation: new(false)},
		MCPServers: []mcp.Server{{Name: "demo", Transport: mcp.TransportHTTP, URL: "https://example.org", Headers: []mcp.NamedValue{mcp.Literal("Authorization", label)}}},
	}
}

func TestConcurrentSessions(t *testing.T) {
	ctx, p, c := start(t)
	var sessions [2]agent.Session
	var errs [2]error
	var wg sync.WaitGroup
	labels := []string{"secret-A", "secret-B"}
	for i, label := range labels {
		wg.Go(func() {
			opts := options(label)
			opts.DisableNativeEvents = i == 1
			sessions[i], errs[i] = c.Open(ctx, opts)
		})
	}
	wg.Wait()
	var readers [2]agent.EventStream
	for i, s := range sessions {
		require.NoError(t, errs[i])
		t.Cleanup(func() { _ = s.Close(ctx) })
		require.Equal(t, agent.EffectiveTools{RestrictLocal: true}, s.EffectiveTools())
		reader, err := s.Events()
		require.NoError(t, err)
		readers[i] = reader
		_, err = s.Events()
		require.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(err))
		receipt, err := s.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "hello"}}}})
		require.NoError(t, err)
		require.Equal(t, agent.InputApplied, receipt.Result)
		require.True(t, strings.HasPrefix(receipt.Submission, "msg_"))
	}
	require.NotEqual(t, sessions[0].ID(), sessions[1].ID())
	require.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(c.Stop(ctx)))
	p.mu.Lock()
	assert.Len(t, p.registered, 2)
	for i, s := range sessions {
		req := p.sessions[s.ID()]
		assert.Equal(t, labels[i], p.instructions[s.ID()])
		assert.Equal(t, "group/worker", req.Model.ID)
		assert.Equal(t, "magpie", req.Model.ProviderID)
		for name, label := range p.registered {
			rule := opencode.PermissionRule{Action: name + "_*", Resource: "*", Effect: "allow"}
			if label == labels[i] {
				assert.Contains(t, *req.Permissions, rule)
			} else {
				assert.NotContains(t, *req.Permissions, rule)
			}
		}
		for _, action := range []string{"agentsdk_*", "subagent", "question", "read", "edit", "shell"} {
			assert.Contains(t, *req.Permissions, opencode.PermissionRule{Action: action, Resource: "*", Effect: "deny"})
		}
	}
	p.mu.Unlock()
	p.frames <- `{"id":"global","type":"form.created","data":{"form":{}}}`
	p.frames <- fmt.Sprintf(`{"id":"bad","type":"session.text.delta","durable":{"aggregateID":%q},"data":{"sessionID":%q,"delta":"bad","assistantMessageID":"m"}}`, sessions[0].ID(), sessions[1].ID())
	for _, kind := range []string{"execution.started", "instructions.updated", "text.delta", "text.ended", "execution.succeeded"} {
		for _, s := range sessions {
			value := s.ID()
			if kind == "instructions.updated" {
				value = "secret-A"
			}
			p.frames <- fmt.Sprintf(`{"id":"evt","type":"session.%s","data":{"sessionID":%q,"assistantMessageID":"m","delta":%q,"text":%q}}`, kind, s.ID(), value, value)
		}
	}
	for i, r := range readers {
		var kinds []agent.EventType
		for {
			e, err := r.Next(ctx)
			require.NoError(t, err)
			require.Equal(t, sessions[i].ID(), e.SessionID)
			if i == 1 {
				require.Nil(t, e.Native)
			} else {
				require.NotNil(t, e.Native)
				require.NotContains(t, string(e.Native.Raw), "secret-")
				require.NotContains(t, string(e.Native.Raw), "global")
			}
			if e.Type() != agent.EventSessionNativeEvent {
				kinds = append(kinds, e.Type())
			}
			if chunk, ok := e.Payload.(agent.MessageChunk); ok {
				require.Equal(t, sessions[i].ID(), chunk.Content[0].Text.Text)
			}
			if state, ok := e.Payload.(agent.StateUpdatePayload); ok && state.State == agent.StateIdle {
				break
			}
		}
		require.Equal(t, []agent.EventType{agent.EventSessionStateUpdate, agent.EventAgentMessageChunk, agent.EventAgentMessage, agent.EventSessionStateUpdate}, kinds)
		require.NoError(t, sessions[i].Close(ctx))
		require.NoError(t, sessions[i].Close(ctx))
		require.NoError(t, sessions[i].Wait(ctx))
		_, err := r.Next(ctx)
		require.ErrorIs(t, err, io.EOF)
		p.mu.Lock()
		assert.Len(t, p.registered, 1-i)
		p.mu.Unlock()
	}
	require.NoError(t, c.Stop(ctx))
	require.NoError(t, c.Stop(ctx))
	require.NoError(t, c.Wait(ctx))
	_, err := c.Start(ctx)
	require.Equal(t, agent.ErrorClosed, agent.CodeOf(err))
}

func TestRollback(t *testing.T) {
	for _, failDelete := range []bool{false, true} {
		t.Run(fmt.Sprintf("deleteFailure=%t", failDelete), func(t *testing.T) {
			ctx, p, c := start(t)
			o := options("private")
			o.ProcessEnv = map[string]string{"A": "B"}
			_, err := c.Open(ctx, o)
			require.Equal(t, agent.ErrorUnsupported, agent.CodeOf(err))
			p.mu.Lock()
			assert.Empty(t, p.sessions)
			p.failAdd = 2
			p.failDelete = failDelete
			p.mu.Unlock()
			o.ProcessEnv = nil
			second := o.MCPServers[0]
			second.Name = "second"
			o.MCPServers = append(o.MCPServers, second)
			_, err = c.Open(ctx, o)
			var failure *agent.OpenFailure
			require.ErrorAs(t, err, &failure)
			require.Equal(t, !failDelete, failure.Released)
			require.NotContains(t, err.Error(), "private")
			p.mu.Lock()
			assert.Equal(t, failDelete, len(p.registered) > 0)
			assert.Empty(t, p.instructions)
			p.mu.Unlock()
			require.NoError(t, c.Stop(ctx))
		})
	}
}

func TestStreamLost(t *testing.T) {
	ctx, p, c := start(t)
	s, err := c.Open(ctx, options("token"))
	require.NoError(t, err)
	close(p.frames)
	require.Equal(t, agent.ErrorUnavailable, agent.CodeOf(s.Wait(ctx)))
	require.Equal(t, agent.ErrorUnavailable, agent.CodeOf(c.Wait(ctx)))
	require.NoError(t, c.Stop(ctx))
	p.mu.Lock()
	defer p.mu.Unlock()
	require.Empty(t, p.registered)
}

func TestInstructionRollbackAfterPendingMCP(t *testing.T) {
	ctx, p, c := start(t)
	p.mu.Lock()
	p.pending = true
	p.failInstruction = true
	p.mu.Unlock()
	_, err := c.Open(ctx, options("private"))
	var failure *agent.OpenFailure
	require.ErrorAs(t, err, &failure)
	require.True(t, failure.Released)
	require.ErrorContains(t, err, "instruction_failed")
	p.mu.Lock()
	defer p.mu.Unlock()
	require.Empty(t, p.instructions)
	require.Empty(t, p.registered)
}

func TestConcurrentCloseCachesCleanupError(t *testing.T) {
	ctx, p, c := start(t)
	s, err := c.Open(ctx, options("private"))
	require.NoError(t, err)
	p.mu.Lock()
	p.failDelete = true
	p.mu.Unlock()
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- s.Close(ctx) }()
	}
	first := <-results
	require.ErrorContains(t, first, "mcp_cleanup_failed")
	require.ErrorIs(t, <-results, first)
	require.NoError(t, c.Stop(ctx))
}

func TestStdioMCP(t *testing.T) {
	ctx, p, c := start(t)
	files := fstest.MapFS{"tool.env": {Data: []byte("LABEL='first'\nMODE='default'\n")}}
	o := options("remote")
	o.MCPFiles = files
	o.MCPServers = append(o.MCPServers, mcp.Server{
		Name: "local", Transport: mcp.TransportStdio, Command: "/bin/my tool",
		Args: []string{"", "a b", "$HOME"}, Cwd: "../tools",
		EnvFrom: []mcp.ImportSource{{FileRef: &mcp.FileRef{Path: "tool.env"}}},
		Env:     []mcp.NamedValue{mcp.Literal("MODE", "explicit")},
	}, mcp.Server{Name: "minimal", Transport: mcp.TransportStdio, Command: "probe"})
	s, err := c.Open(ctx, o)
	require.NoError(t, err)
	require.NoError(t, s.Close(ctx))
	p.snapshot(&opencode.SessionInfo{ID: s.ID(), Location: opencode.LocationPublicRef{Directory: o.Cwd}}, `{"data":[]}`)
	files["tool.env"].Data = []byte("LABEL='second'\n")
	resumed, err := c.Resume(ctx, agent.ResumeOptions{SessionID: s.ID(), OpenOptions: o})
	require.NoError(t, err)
	require.NoError(t, resumed.Close(ctx))
	p.mu.Lock()
	defer p.mu.Unlock()
	require.Empty(t, p.registered)
	require.Len(t, p.localConfigs, 4)
	for i, label := range []string{"first", "second"} {
		require.Equal(t, opencode.MCPLocalConfig{
			Type: "local", Command: []string{"/bin/my tool", "", "a b", "$HOME"}, Cwd: &o.MCPServers[1].Cwd,
			Environment: &map[string]string{"MODE": "explicit", "LABEL": label},
		}, p.localConfigs[i*2])
		require.Equal(t, opencode.MCPLocalConfig{Type: "local", Command: []string{"probe"}}, p.localConfigs[i*2+1])
	}
}

func TestMCPPreflight(t *testing.T) {
	ctx, p, c := start(t)
	for _, tc := range []struct {
		name   string
		server mcp.Server
		code   agent.ErrorCode
	}{
		{"missing command", mcp.Server{Transport: mcp.TransportStdio}, agent.ErrorInvalidArgument},
		{"nul argument", mcp.Server{Transport: mcp.TransportStdio, Command: "probe", Args: []string{"secret\x00"}}, agent.ErrorInvalidArgument},
		{"missing file", mcp.Server{Transport: mcp.TransportStdio, Command: "probe", EnvFrom: []mcp.ImportSource{{FileRef: &mcp.FileRef{Path: "secret"}}}}, agent.ErrorInvalidArgument},
		{"legacy SSE", mcp.Server{Transport: mcp.TransportSSE, URL: "https://secret.example"}, agent.ErrorInvalidArgument},
		{"environment header", mcp.Server{Transport: mcp.TransportHTTP, URL: "https://example.org", EnvHeaders: map[string]string{"Authorization": "secret"}}, agent.ErrorUnsupported},
		{"bearer variable", mcp.Server{Transport: mcp.TransportHTTP, URL: "https://example.org", BearerTokenEnvVar: "secret"}, agent.ErrorUnsupported},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.server.Name = "probe"
			o := agent.OpenOptions{Cwd: "/remote", MCPFiles: fstest.MapFS{}, MCPServers: []mcp.Server{tc.server}}
			_, err := c.Open(ctx, o)
			require.Equal(t, tc.code, agent.CodeOf(err))
			require.NotContains(t, err.Error(), "secret")
		})
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	require.Empty(t, p.sessions)
}
