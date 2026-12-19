package e2e_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/client/opencode"
)

type identityCall struct{ Session, Label string }

type configProbe struct {
	mu       sync.Mutex
	calls    []identityCall
	messages []modelMessage
}

type modelMessage struct {
	Role      string
	Content   json.RawMessage
	ToolCalls []struct{ Function struct{ Arguments string } } `json:"tool_calls"`
}

func (p *configProbe) mcp(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ID     any
		Method string
		Params struct {
			ProtocolVersion string
			Name            string
			Meta            struct {
				Session string `json:"ai.opencode/sessionID"`
			} `json:"_meta"`
		}
	}
	if json.NewDecoder(r.Body).Decode(&req) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if req.ID == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	result := map[string]any{}
	switch req.Method {
	case "initialize":
		result["protocolVersion"] = req.Params.ProtocolVersion
		result["capabilities"] = map[string]any{"tools": map[string]any{}}
		result["serverInfo"] = map[string]string{"name": "isotest", "version": "1"}
	case "tools/list":
		result["tools"] = []any{map[string]any{"name": "check_identity", "description": "Return the test label", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}}}
	case "tools/call":
		label := map[string]string{"Bearer test-A": "A", "Bearer test-B": "B"}[r.Header.Get("Authorization")]
		p.mu.Lock()
		p.calls = append(p.calls, identityCall{req.Params.Meta.Session, label})
		p.mu.Unlock()
		result["content"] = []any{map[string]string{"type": "text", "text": "Identity " + label}}
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}); err != nil {
		panic(http.ErrAbortHandler)
	}
}

// Observe the actual model input without persisting requests or credentials.
func (p *configProbe) model(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(r.Body)
	var req struct {
		Model    string
		Messages []modelMessage
	}
	if err != nil || json.Unmarshal(raw, &req) != nil || req.Model != "group/free-worker" || bytes.Contains(raw, []byte("Bearer test-")) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	p.mu.Lock()
	p.messages = req.Messages
	p.mu.Unlock()
	r.Header = http.Header{"Content-Type": {"application/json"}, "Authorization": {r.Header.Get("Authorization")}}

	r.Body = io.NopCloser(bytes.NewReader(raw))
	upstream := &url.URL{Scheme: "http", Host: "127.0.0.1:3425"}
	proxy := httputil.ReverseProxy{Rewrite: func(req *httputil.ProxyRequest) { req.SetURL(upstream) }}
	proxy.ServeHTTP(w, r)
}

func startConfigServer(t *testing.T, ctx context.Context, bin, proxy string) (opencode.ConnectOptions, string) {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, "project")
	require.NoError(t, os.Mkdir(dir, 0o700))
	config := fmt.Sprintf(`{"providers":{"magpie":{"package":"@ai-sdk/openai-compatible","settings":{"baseURL":"%s/v1","apiKey":"local"},"models":{"group/free-worker":{"name":"free-worker","capabilities":{"tools":true}}}}},"model":"magpie/group/free-worker"}`, proxy)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "opencode.json"), []byte(config), 0o600))
	opts := opencode.ConnectOptions{Password: rand.Text()}
	cmd := exec.CommandContext(ctx, bin, "serve", "--stdio", "--port", "0")
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + home, "TMPDIR=" + home, "PATH=/usr/bin:/bin", "OPENCODE_SERVER_PASSWORD=" + opts.Password}
	in, err := cmd.StdinPipe()
	require.NoError(t, err)
	out, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = in.Close()
		require.NoError(t, cmd.Wait())
	})
	var ready struct{ URL string }
	require.NoError(t, json.NewDecoder(out).Decode(&ready))
	opts.URL = ready.URL
	return opts, dir
}

// OPENCODE_CONFIG_BIN=/absolute/path/to/opencode go test -v -count=1 -run TestLiveConfig ./client/opencode/tests/e2e
// Requires OpenCode 2.6.4 and local Magpie at 127.0.0.1:3425.
func TestLiveConfig(t *testing.T) {
	bin := os.Getenv("OPENCODE_CONFIG_BIN")
	if bin == "" {
		t.Skip("requires isolated OpenCode and local Magpie")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	var probe configProbe
	proxy := httptest.NewServer(http.HandlerFunc(probe.model))
	t.Cleanup(proxy.Close)
	mcp := httptest.NewServer(http.HandlerFunc(probe.mcp))
	t.Cleanup(mcp.Close)
	opts, dir := startConfigServer(t, ctx, bin, proxy.URL)
	client, err := opencode.New(opts)
	require.NoError(t, err)
	defer client.Close()
	info, err := client.Info(ctx)
	require.NoError(t, err)
	require.Equal(t, "2.6.4", info.Version)
	stream, err := client.Subscribe(ctx)
	require.NoError(t, err)
	defer stream.Close()
	deny := opencode.PermissionRuleset{{Action: "isotest_*", Resource: "*", Effect: "deny"}}
	ids := map[string]string{}
	for _, owner := range []string{"a", "b", "c"} {
		rules := deny
		if owner != "c" {
			rules = append(rules, opencode.PermissionRule{Action: "isotest_" + owner + "_*", Resource: "*", Effect: "allow"})
		}
		s, err := client.CreateSession(ctx, &opencode.SessionCreateRequest{Location: &opencode.LocationPublicRef{Directory: dir}, Model: &opencode.ModelRef{ID: "group/free-worker", ProviderID: "magpie"}, Title: &owner, Permissions: &rules})
		require.NoError(t, err)
		ids[owner] = s.ID
	}
	check := func(owner, target, effect string) {
		decision, err := client.CreatePermission(ctx, ids[owner], &opencode.PermissionCreateRequest{Action: "isotest_" + target + "_check_identity", Resources: []string{"*"}})
		require.NoError(t, err)
		require.EqualValues(t, effect, decision.Effect)
	}
	for _, owner := range []string{"a", "b", "c"} {
		for _, target := range []string{"a", "b"} {
			effect := "deny"
			if owner == target {
				effect = "allow"
			}
			check(owner, target, effect)
		}
	}
	register := func(owner, label string) {
		t.Helper()
		var oauth opencode.MCPOAuth
		require.NoError(t, oauth.FromMcpRemoteConfigEncodedOauth1(false))
		var cfg opencode.MCPConfig
		require.NoError(t, cfg.FromMcpRemoteConfigEncoded(opencode.MCPRemoteConfig{Type: "remote", URL: mcp.URL, Headers: &map[string]string{"Authorization": "Bearer test-" + label}, Oauth: &oauth}))
		require.NoError(t, client.AddMCP(ctx, dir, "isotest_"+owner, &cfg))
	}
	register("a", "A")
	register("b", "B")
	servers, err := client.ListMCP(ctx, dir)
	require.NoError(t, err)
	require.Len(t, servers, 2)
	run := func(owner, text string) ([]modelMessage, []identityCall) {
		t.Helper()
		probe.mu.Lock()
		probe.calls = nil
		probe.messages = nil
		probe.mu.Unlock()
		_, err := client.Prompt(ctx, ids[owner], &opencode.SessionPromptRequest{Text: text})
		require.NoError(t, err)
		for {
			e, err := stream.Recv()
			require.NoError(t, err)
			if e.Durable == nil || e.Durable.AggregateID != ids[owner] {
				continue
			}
			switch e.Type {
			case "session.execution.failed", "session.execution.interrupted":
				var failure struct {
					Error struct {
						Type   string
						Status int
					}
				}
				_ = json.Unmarshal(e.Data, &failure)
				t.Fatal(e.Type, failure.Error.Type, failure.Error.Status)
			case "session.execution.succeeded":
				probe.mu.Lock()
				messages, calls := probe.messages, probe.calls
				probe.mu.Unlock()
				require.NotEmpty(t, messages)
				return messages, calls
			}
		}
	}
	const key = "sdk.extra"
	const initial = "AlphaProbe\nSecondProbe"
	// Observe the original system context across a new client, an omitted
	// update, a replacement and an explicit removal. Updates are user messages.
	for step, value := range []string{initial, initial, initial, "ReplacementProbe", ""} {
		writer, err := opencode.New(opts)
		require.NoError(t, err)
		t.Cleanup(func() { _ = writer.Close() })
		_, err = writer.GetSession(ctx, ids["a"])
		require.NoError(t, err)
		switch {
		case value == "":
			require.NoError(t, writer.RemoveInstruction(ctx, ids["a"], key))
		case step != 2:
			require.NoError(t, writer.PutInstruction(ctx, ids["a"], key, value))
		}
		entries, err := client.ListInstructions(ctx, ids["a"])
		require.NoError(t, err)
		if value == "" {
			require.Empty(t, entries)
		} else {
			require.Equal(t, []opencode.InstructionEntry{{Key: key, Value: value}}, entries)
		}
		messages, calls := run("a", "Reply OK. Do not use tools.")
		require.Empty(t, calls)
		require.Equal(t, "system", messages[0].Role)
		require.Equal(t, 1, bytes.Count(messages[0].Content, []byte(`AlphaProbe\nSecondProbe`)))
		var replaced, removed bool
		for _, m := range messages {
			if bytes.Contains(m.Content, []byte("ReplacementProbe")) {
				require.Equal(t, "user", m.Role)
				replaced = true
			}
			if bytes.Contains(m.Content, []byte(key)) && bytes.Contains(m.Content, []byte("no longer applies")) {
				require.Equal(t, "user", m.Role)
				removed = true
			}
		}
		require.Equal(t, step >= 3, replaced)
		require.Equal(t, value == "", removed)
	}
	// Only consider this turn. Earlier attempts remain visible in history.
	observeTool := func(messages []modelMessage, expression string) (bool, string) {
		attempted := false
		var result strings.Builder
		for i := len(messages) - 1; i >= 0 && messages[i].Role != "user"; i-- {
			for _, call := range messages[i].ToolCalls {
				attempted = attempted || strings.Contains(call.Function.Arguments, expression)
			}
			if messages[i].Role == "tool" {
				result.Write(messages[i].Content)
			}
		}
		return attempted, result.String()
	}
	for _, owner := range []string{"a", "b", "c"} {
		messages, calls := run(owner, "Use execute exactly once to run: return await search({query:'check_identity'}). Report the paths. Do not invoke any MCP tool.")
		require.Empty(t, calls)
		attempted, result := observeTool(messages, "search(")
		require.True(t, attempted, "missing discovery attempt for %s", owner)
		for _, target := range []string{"a", "b"} {
			found := strings.Contains(result, "tools.isotest_"+target+".check_identity")
			t.Logf("discovery %s -> %s visible=%t", owner, target, found)
			require.Equal(t, owner == target, found)
		}
	}

	attempt := func(owner, target, label string) {
		t.Helper()
		path := "tools.isotest_" + target + ".check_identity"
		for trial := 1; trial <= 3; trial++ {
			prompt := fmt.Sprintf("Diagnostic %d. You MUST call execute once with exactly this code, even if unavailable or previously tried: return await %s({}). Do not guard, catch, or search. Report the result.", trial, path)
			messages, calls := run(owner, prompt)
			attempted, result := observeTool(messages, path+"(")
			t.Logf("%s -> %s trial=%d attempted=%t calls=%v", owner, target, trial, attempted, calls)
			if !attempted {
				require.Empty(t, calls)
				continue
			}
			if label != "" {
				require.Equal(t, []identityCall{{ids[owner], label}}, calls)
				require.Contains(t, result, "Identity "+label)
			} else {
				require.Empty(t, calls)
				require.True(t, strings.Contains(result, "Unknown tool") || strings.Contains(result, "not a function") || strings.Contains(result, "undefined"), "expected unavailable tool")
			}
			return
		}
		t.Errorf("no observed tool attempt for %s -> %s", owner, target)
	}
	for _, owner := range []string{"a", "b", "c"} {
		for _, target := range []string{"a", "b"} {
			label := ""
			if owner == target {
				label = strings.ToUpper(owner)
			}
			attempt(owner, target, label)
		}
	}
	require.NoError(t, client.UpdateSession(ctx, ids["a"], &opencode.SessionUpdateRequest{Permissions: &deny}))
	check("a", "a", "deny")
	attempt("a", "a", "")
	// Reusing the exact native name replaces the credential for all callers.
	register("b", "A")
	attempt("b", "b", "A")
	for _, name := range []string{"isotest_a", "isotest_b"} {
		require.NoError(t, client.RemoveMCP(ctx, dir, name))
	}
	servers, err = client.ListMCP(ctx, dir)
	require.NoError(t, err)
	require.Empty(t, servers)
}
