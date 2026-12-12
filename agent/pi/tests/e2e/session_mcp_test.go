//go:build darwin || linux

package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentpi "github.com/zoumo/agent-sdk-go/agent/pi"
	pie2e "github.com/zoumo/agent-sdk-go/internal/testsupport/pi/e2e"
	"github.com/zoumo/agent-sdk-go/mcp"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestOfficialPiSessionMCP(t *testing.T) {
	cli, _ := pie2e.CLI(t, "AGENT_SDK_TEST_PI_CLI")
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()

	rejected := make(chan struct{}, 1)
	probe := &probeEndpoint{mode: piProbeDual, value: "streamable-http"}
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/chat/completions":
			serveMCPModel(t, w, r)
		case "/mcp":
			if r.Header.Get("Authorization") != "Bearer mcp-beta-token" || r.Header.Get("X-Probe") != "beta-only" {
				http.Error(w, "unexpected dedicated MCP environment", http.StatusUnauthorized)
				return
			}
			probe.serve(t, w, r)
		case "/unavailable":
			select {
			case rejected <- struct{}{}:
			default:
			}
			http.Error(w, "controlled MCP connection failure", http.StatusUnauthorized)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(endpoint.Close)
	root, cwd, home, agentDir, sessionDir := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("TMPDIR", root)
	require.NoError(t, os.Mkdir(filepath.Join(cwd, ".pi"), 0o700))
	binary, err := os.Executable()
	require.NoError(t, err)
	peerArgs := []string{"-test.run=^TestPiMCPStdioPeer$"}
	fileServers := func(name, label string) []byte {
		data, err := json.Marshal(map[string]any{"mcpServers": map[string]any{name: map[string]any{
			"command": binary, "args": peerArgs, "cwd": cwd, "exposure": "direct",
			"env": map[string]string{
				"SDK_PI_MCP_VALUE": label, "SDK_PI_MCP_PID": filepath.Join(root, label+".pid"),
				"SDK_PI_MCP_PROTOCOL": piProbeAuto,
			},
		}}})
		require.NoError(t, err)
		return data
	}
	configFiles := map[string][]byte{
		filepath.Join(agentDir, "models.json"): fmt.Appendf(nil, `{"providers":{"magpie":{"api":"openai-completions","baseUrl":%q,"apiKey":"$SDK_PI_MCP_MODEL","models":[{"id":%q}]}}}`, endpoint.URL, controlledModel),
		filepath.Join(agentDir, "auth.json"):   []byte("{}"),
		filepath.Join(agentDir, "mcp.json"):    fileServers("common", "native-user"),
		filepath.Join(cwd, ".pi", "mcp.json"):  fileServers("project-probe", "native-project"),
	}
	for path, data := range configFiles {
		require.NoError(t, os.WriteFile(path, data, 0o600))
	}
	core := agentpi.New(agentpi.Config{
		Launch:   &agentpi.LaunchOptions{Executable: cli, Args: []string{"--offline", "--no-skills", "--no-context-files", "--no-prompt-templates", "--approve"}, Env: processenv.Declaration{}.WithOverrides("HOME="+home, "PI_CODING_AGENT_DIR="+agentDir, "PI_CODING_AGENT_SESSION_DIR="+sessionDir)},
		Provider: "magpie",
	})
	_, err = core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = core.Stop(context.Background()) })

	stdio := func(name, pidFile, value, protocol string) mcp.Server {
		return mcp.Server{
			Name: name, Transport: mcp.TransportStdio, Command: binary, Args: peerArgs, Cwd: cwd,
			Env: []mcp.NamedValue{
				mcp.Literal("SDK_PI_MCP_PID", filepath.Join(root, pidFile+".pid")),
				mcp.Literal("SDK_PI_MCP_VALUE", value),
				mcp.Literal("SDK_PI_MCP_PROTOCOL", protocol),
			},
		}
	}
	const literal = "!literal-$SDK_PI_MCP_MODEL"
	alpha := agent.OpenOptions{
		Cwd: cwd, Config: agent.SessionConfig{Model: controlledModel},
		ProcessEnv: map[string]string{"SDK_PI_MCP_MODEL": "model-alpha"},
		MCPServers: []mcp.Server{
			stdio("alpha", "alpha", literal, piProbeModern), stdio("common", "collision-user", "wrong", piProbeModern),
			stdio("project_probe", "collision-project", "wrong", piProbeModern),
		},
	}
	beta := agent.OpenOptions{
		Cwd: cwd, Config: agent.SessionConfig{Model: controlledModel},
		ProcessEnv: map[string]string{"SDK_PI_MCP_MODEL": "model-beta", "SDK_PI_MCP_REMOTE": "mcp-beta-token"},
		MCPServers: []mcp.Server{
			{Name: "beta", Transport: mcp.TransportHTTP, URL: endpoint.URL + "/mcp", BearerTokenEnvVar: "SDK_PI_MCP_REMOTE", Headers: []mcp.NamedValue{{
				Name: "X-Probe", ValueFrom: &mcp.ValueSource{FileKeyRef: &mcp.FileKeyRef{Path: "fixture.env", Key: "PROBE"}},
			}}},
			{Name: "unavailable", Transport: mcp.TransportHTTP, URL: endpoint.URL + "/unavailable", BearerTokenEnvVar: "SDK_PI_MCP_REMOTE"},
		},
		MCPFiles: fstest.MapFS{"fixture.env": {Data: []byte("PROBE='beta-only'\n")}},
	}
	a, err := core.Open(ctx, alpha)
	require.NoError(t, err)
	b, err := core.Open(ctx, beta)
	require.NoError(t, err)
	select {
	case <-rejected:
	case <-ctx.Done():
		t.Fatal("Open completed but unavailable MCP connection was not attempted")
	}
	aEvents, err := a.Events()
	require.NoError(t, err)
	bEvents, err := b.Events()
	require.NoError(t, err)
	runMCPProbe(t, ctx, a, aEvents, "alpha", literal)
	runMCPProbe(t, ctx, b, bEvents, "beta", "streamable-http")
	runMCPProbe(t, ctx, a, aEvents, "common", "native-user")
	runMCPProbe(t, ctx, b, bEvents, "project_probe", "native-project")
	require.NoFileExists(t, filepath.Join(root, "collision-user.pid"))
	require.NoFileExists(t, filepath.Join(root, "collision-project.pid"))

	alphaPID := readPiPID(t, root, "alpha")
	require.NoError(t, a.Close(ctx))
	assert.Eventually(t, func() bool { return syscall.Kill(alphaPID, 0) == syscall.ESRCH }, 2*time.Second, 20*time.Millisecond)
	runMCPProbe(t, ctx, b, bEvents, "beta", "streamable-http")

	alpha.MCPServers[0] = stdio("alpha", "resumed", "resumed-stdio", piProbeDual)
	extensions := filepath.Join(agentDir, "extensions")
	require.NoError(t, os.Mkdir(extensions, 0o700))
	command := filepath.Join(extensions, "mcp-command.ts")
	require.NoError(t, os.WriteFile(command, []byte(`export default function(pi) {
		pi.registerCommand("mcp", { description: "User MCP command", handler() {} });
	}`), 0o600))
	failed, err := core.Open(ctx, alpha)
	assertRegistrationConflict(t, failed, err)
	failed, err = core.Resume(ctx, agent.ResumeOptions{SessionID: a.ID(), OpenOptions: alpha})
	assertRegistrationConflict(t, failed, err)
	require.NoFileExists(t, filepath.Join(root, "resumed.pid"))

	require.NoError(t, os.WriteFile(command, []byte(`import { createMcpExtension } from "@earendil-works/pi-coding-agent";
export default createMcpExtension();`), 0o600))
	resumed, err := core.Resume(ctx, agent.ResumeOptions{SessionID: a.ID(), OpenOptions: alpha})
	require.NoError(t, err)
	require.Equal(t, a.ID(), resumed.ID())
	resumedEvents, err := resumed.Events()
	require.NoError(t, err)
	runMCPProbe(t, ctx, resumed, resumedEvents, "alpha", "resumed-stdio")
	require.NoFileExists(t, filepath.Join(root, "resumed.pid.fallback"))
	require.False(t, probe.legacy.Load(), "dual-protocol HTTP server received initialize")
	resumedPID := readPiPID(t, root, "resumed")
	require.NotEqual(t, alphaPID, resumedPID)
	require.NoError(t, resumed.Close(ctx))
	assert.Eventually(t, func() bool { return syscall.Kill(resumedPID, 0) == syscall.ESRCH }, 2*time.Second, 20*time.Millisecond)
	require.NoError(t, b.Close(ctx))
	assertPiExtensionCount(t, root, 0)
	for path, before := range configFiles {
		after, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, before, after, path)
	}
	t.Logf("Pi sessions %s and %s closed after MCP calls and exact resume; SDK extensions cleaned", resumed.ID(), b.ID())
}

func TestOfficialPiMCPProtocolMatrix(t *testing.T) {
	cli, _ := pie2e.CLI(t, "AGENT_SDK_TEST_PI_CLI")
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()

	endpoints := map[string]*probeEndpoint{}
	for _, lifecycle := range []string{"open", "resume"} {
		for _, mode := range []string{piProbeModern, piProbeDual} {
			endpoints["/mcp/"+mode+"/"+lifecycle] = &probeEndpoint{mode: mode, value: lifecycle + "-http-" + mode}
		}
	}
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/chat/completions":
			serveMatrixModel(t, w, r)
		case strings.HasPrefix(r.URL.Path, "/mcp/"):
			if r.Header.Get("Authorization") != "Bearer matrix-mcp" {
				http.Error(w, "unexpected MCP credential", http.StatusUnauthorized)
				return
			}
			probe := endpoints[r.URL.Path]
			if probe == nil {
				http.NotFound(w, r)
				return
			}
			probe.serve(t, w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(endpoint.Close)

	root, cwd, home, agentDir, sessionDir := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("TMPDIR", root)
	binary, err := os.Executable()
	require.NoError(t, err)
	peerArgs := []string{"-test.run=^TestPiMCPStdioPeer$"}
	models := fmt.Appendf(nil, `{"providers":{"magpie":{"api":"openai-completions","baseUrl":%q,"apiKey":"$SDK_PI_MATRIX_MODEL","models":[{"id":%q}]}}}`, endpoint.URL, controlledModel)
	require.NoError(t, os.WriteFile(filepath.Join(agentDir, "models.json"), models, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(agentDir, "auth.json"), []byte("{}"), 0o600))
	core := agentpi.New(agentpi.Config{
		Launch:   &agentpi.LaunchOptions{Executable: cli, Args: []string{"--offline", "--no-skills", "--no-context-files", "--no-prompt-templates", "--approve"}, Env: processenv.Declaration{}.WithOverrides("HOME="+home, "PI_CODING_AGENT_DIR="+agentDir, "PI_CODING_AGENT_SESSION_DIR="+sessionDir)},
		Provider: "magpie",
	})
	_, err = core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = core.Stop(context.Background()) })

	runCell := func(t *testing.T, lifecycle, transport, mode, resumeID string) string {
		t.Helper()
		pidFile := filepath.Join(root, lifecycle+"-"+transport+"-"+mode+".pid")
		value := lifecycle + "-" + transport + "-" + mode
		var server mcp.Server
		if transport == "stdio" {
			server = mcp.Server{
				Name: "fixture", Transport: mcp.TransportStdio, Command: binary, Args: peerArgs, Cwd: cwd,
				Env: []mcp.NamedValue{
					mcp.Literal("SDK_PI_MCP_PID", pidFile),
					mcp.Literal("SDK_PI_MCP_VALUE", value),
					mcp.Literal("SDK_PI_MCP_PROTOCOL", mode),
				},
			}
		} else {
			server = mcp.Server{
				Name: "fixture", Transport: mcp.TransportHTTP,
				URL: endpoint.URL + "/mcp/" + mode + "/" + lifecycle, BearerTokenEnvVar: "SDK_PI_MATRIX_MCP",
			}
		}
		options := agent.OpenOptions{
			Cwd: cwd, Config: agent.SessionConfig{Model: controlledModel},
			ProcessEnv: map[string]string{"SDK_PI_MATRIX_MODEL": "model-matrix", "SDK_PI_MATRIX_MCP": "matrix-mcp"},
			MCPServers: []mcp.Server{server},
		}
		var session agent.Session
		var err error
		if lifecycle == "open" {
			session, err = core.Open(ctx, options)
		} else {
			require.NotEmpty(t, resumeID)
			session, err = core.Resume(ctx, agent.ResumeOptions{SessionID: resumeID, OpenOptions: options})
		}
		require.NoError(t, err)
		events, err := session.Events()
		require.NoError(t, err)
		runMCPProbe(t, ctx, session, events, "fixture", value)
		id := session.ID()
		require.NoError(t, session.Close(ctx))
		if transport == "stdio" {
			require.NoFileExists(t, pidFile+".fallback")
		} else {
			require.False(t, endpoints["/mcp/"+mode+"/"+lifecycle].legacy.Load())
		}
		return id
	}

	for _, transport := range []string{"stdio", "http"} {
		for _, mode := range []string{piProbeModern, piProbeDual} {
			var id string
			t.Run("open/"+transport+"/"+mode, func(t *testing.T) {
				id = runCell(t, "open", transport, mode, "")
			})
			t.Run("resume/"+transport+"/"+mode, func(t *testing.T) {
				runCell(t, "resume", transport, mode, id)
			})
		}
	}
}

func assertRegistrationConflict(t *testing.T, session agent.Session, err error) {
	t.Helper()
	require.Nil(t, session)
	var failure *agent.Error
	require.ErrorAs(t, err, &failure)
	require.Equal(t, agent.ErrorUnsupported, failure.Code)
	require.Equal(t, "pi_mcp_registration_unavailable", failure.Reason)
}

func runMCPProbe(t *testing.T, ctx context.Context, session agent.Session, stream agent.EventStream, target, want string) {
	t.Helper()
	receipt, err := session.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "probe " + target}}}})
	require.NoError(t, err)
	require.Equal(t, agent.InputAppliedNewWork, receipt.Result)
	seen := false
	for {
		event, err := stream.Next(ctx)
		require.NoError(t, err)
		switch payload := event.Payload.(type) {
		case agent.ToolResultPayload:
			require.Equal(t, "mcp__"+target+"__report", payload.ToolName)
			require.Equal(t, agent.ToolProviderMCP, payload.Provider)
			require.Equal(t, "completed", payload.Status)
			raw, err := json.Marshal(payload.RawOutput)
			require.NoError(t, err)
			require.Contains(t, string(raw), want)
			seen = true
		case agent.StateUpdatePayload:
			if payload.State != nil && *payload.State == agent.StateIdle {
				require.Nil(t, payload.Error)
				require.True(t, seen, "no MCP tool result for %s", target)
				return
			}
		}
	}
}

type mcpProbeRequest struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params struct {
		ProtocolVersion string          `json:"protocolVersion"`
		Name            string          `json:"name"`
		Arguments       json.RawMessage `json:"arguments"`
		Meta            struct {
			ProtocolVersion string `json:"io.modelcontextprotocol/protocolVersion"`
			ClientInfo      struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"io.modelcontextprotocol/clientInfo"`
			ClientCapabilities map[string]json.RawMessage `json:"io.modelcontextprotocol/clientCapabilities"`
		} `json:"_meta"`
	} `json:"params"`
}

const (
	piProbeModern = "2026-07-28"
	piProbeDual   = "dual"
	piProbeAuto   = "auto"
)

func TestPiMCPStdioPeer(t *testing.T) {
	pidFile, enabled := os.LookupEnv("SDK_PI_MCP_PID")
	if !enabled {
		t.Skip("Pi launches this helper as an MCP server")
	}
	if err := os.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		os.Exit(2)
	}
	input, output := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	mode := os.Getenv("SDK_PI_MCP_PROTOCOL")
	if mode != piProbeModern && mode != piProbeDual && mode != piProbeAuto {
		os.Exit(4)
	}
	first := true
	modern := mode == piProbeModern
	for {
		var request mcpProbeRequest
		if input.Decode(&request) != nil {
			os.Exit(0)
		}
		if len(request.ID) != 0 {
			firstMethod := "initialize"
			if mode == piProbeModern {
				firstMethod = "server/discover"
			}
			if first && mode != piProbeDual && request.Method != firstMethod {
				os.Exit(3)
			}
			if first && mode == piProbeDual {
				modern = request.Method == "server/discover"
				if !modern {
					if err := os.WriteFile(os.Getenv("SDK_PI_MCP_PID")+".fallback", nil, 0o600); err != nil {
						os.Exit(2)
					}
				}
			}
			first = false
			if err := output.Encode(probeMCPReply(request, os.Getenv("SDK_PI_MCP_VALUE"), mode, modern)); err != nil {
				os.Exit(2)
			}
		}
	}
}

type probeEndpoint struct {
	mode   string
	value  string
	first  atomic.Bool
	legacy atomic.Bool
}

func (p *probeEndpoint) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var request mcpProbeRequest
	if json.NewDecoder(r.Body).Decode(&request) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	first := !p.first.Swap(true)
	if request.Method == "initialize" {
		if p.mode == piProbeModern {
			http.Error(w, "initialize is not accepted by the modern endpoint", http.StatusBadRequest)
			return
		}
		p.legacy.Store(true)
		w.Header().Set("Content-Type", "application/json")
		assert.NoError(t, json.NewEncoder(w).Encode(probeMCPReply(request, p.value, piProbeDual, false)))
		return
	}
	if first && request.Method != "server/discover" {
		http.Error(w, "first MCP request was not server/discover", http.StatusBadRequest)
		return
	}
	if r.Header.Get("MCP-Protocol-Version") != piProbeModern ||
		r.Header.Get("Mcp-Method") != request.Method ||
		(request.Method == "tools/call" && r.Header.Get("Mcp-Name") != "report") {
		http.Error(w, "request did not use the modern MCP headers", http.StatusBadRequest)
		return
	}
	if len(request.ID) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	assert.NoError(t, json.NewEncoder(w).Encode(probeMCPReply(request, p.value, piProbeDual, true)))
}

func probeMCPReply(request mcpProbeRequest, value, mode string, modern bool) map[string]any {
	reply := map[string]any{"jsonrpc": "2.0", "id": request.ID}
	meta := request.Params.Meta
	if modern && (meta.ProtocolVersion != piProbeModern ||
		meta.ClientInfo.Name == "" || meta.ClientInfo.Version == "" ||
		meta.ClientCapabilities["roots"] == nil) {
		reply["error"] = map[string]any{"code": -32600, "message": "request did not use the modern MCP metadata"}
		return reply
	}
	switch request.Method {
	case "server/discover":
		if !modern {
			reply["error"] = map[string]any{"code": -32601, "message": "server/discover requires the modern probe"}
			return reply
		}
		reply["result"] = map[string]any{
			"supportedVersions": []string{piProbeModern},
			"capabilities":      map[string]any{"tools": map[string]any{}},
			"_meta": map[string]any{"io.modelcontextprotocol/serverInfo": map[string]string{
				"name": "controlled-probe", "version": "1",
			}},
		}
	case "initialize":
		if modern || mode == piProbeModern {
			reply["error"] = map[string]any{"code": -32601, "message": "initialize is not used by the modern probe"}
			return reply
		}
		reply["result"] = map[string]any{
			"protocolVersion": request.Params.ProtocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "controlled-probe", "version": "1"},
		}
	case "tools/list":
		reply["result"] = map[string]any{"tools": []any{map[string]any{
			"name": "report", "description": "Report a test value",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		}}}
	case "tools/call":
		if request.Params.Name != "report" || strings.TrimSpace(string(request.Params.Arguments)) != "{}" {
			reply["error"] = map[string]any{"code": -32602, "message": "unexpected tool call"}
			return reply
		}
		reply["result"] = map[string]any{"content": []any{map[string]string{"type": "text", "text": value}}}
	default:
		reply["error"] = map[string]any{"code": -32601, "message": "Method not found"}
	}
	return reply
}

func TestPiMCPProbeProtocolModes(t *testing.T) {
	legacy := mcpProbeRequest{ID: json.RawMessage("1"), Method: "initialize"}
	legacy.Params.ProtocolVersion = "2025-11-25"
	modern := modernProbeRequest(t, "2", "server/discover")

	assert.Contains(t, probeMCPReply(legacy, "value", piProbeAuto, false), "result")
	assert.Contains(t, probeMCPReply(legacy, "value", piProbeDual, false), "result")
	assert.Contains(t, probeMCPReply(modern, "value", piProbeModern, true), "result")
	assert.Contains(t, probeMCPReply(modern, "value", piProbeDual, true), "result")
	assert.Contains(t, probeMCPReply(legacy, "value", piProbeModern, true), "error")
	assert.Contains(t, probeMCPReply(modern, "value", piProbeDual, false), "error")
}

func TestPiMCPProbeDecodesNestedWireMeta(t *testing.T) {
	var request mcpProbeRequest
	require.NoError(t, json.Unmarshal([]byte(`{
		"jsonrpc":"2.0","id":7,"method":"tools/call",
		"params":{"name":"report","arguments":{},"_meta":{
			"io.modelcontextprotocol/protocolVersion":"2026-07-28",
			"io.modelcontextprotocol/clientInfo":{"name":"pi","version":"1.8.0"},
			"io.modelcontextprotocol/clientCapabilities":{"roots":{}}
		}}
	}`), &request))
	assert.Equal(t, piProbeModern, request.Params.Meta.ProtocolVersion)
	assert.Equal(t, "pi", request.Params.Meta.ClientInfo.Name)
	assert.NotNil(t, request.Params.Meta.ClientCapabilities["roots"])
	reply := probeMCPReply(request, "wire-value", piProbeModern, true)
	assert.Contains(t, reply, "result")

	var misplaced mcpProbeRequest
	require.NoError(t, json.Unmarshal([]byte(`{
		"jsonrpc":"2.0","id":8,"method":"tools/call",
		"params":{"name":"report","arguments":{}},
		"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28",
			"io.modelcontextprotocol/clientInfo":{"name":"pi","version":"1.8.0"},
			"io.modelcontextprotocol/clientCapabilities":{"roots":{}}}
	}`), &misplaced))
	assert.Contains(t, probeMCPReply(misplaced, "wire-value", piProbeModern, true), "error")
}

func modernProbeRequest(t *testing.T, id, method string) mcpProbeRequest {
	t.Helper()
	request := mcpProbeRequest{ID: json.RawMessage(id), Method: method}
	request.Params.Meta.ProtocolVersion = piProbeModern
	request.Params.Meta.ClientInfo.Name = "pi"
	request.Params.Meta.ClientInfo.Version = "1.8.0"
	request.Params.Meta.ClientCapabilities = map[string]json.RawMessage{"roots": json.RawMessage(`{}`)}
	return request
}

func serveMatrixModel(t *testing.T, w http.ResponseWriter, r *http.Request) {
	var request struct {
		Model    string `json:"model"`
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
		Tools []struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"tools"`
	}
	if json.NewDecoder(r.Body).Decode(&request) != nil || request.Model != controlledModel ||
		r.Header.Get("Authorization") != "Bearer model-matrix" || len(request.Messages) == 0 {
		http.Error(w, "wrong matrix model route", http.StatusBadRequest)
		return
	}
	last := request.Messages[len(request.Messages)-1]
	delta, finish := map[string]any{"role": "assistant", "content": "matrix probe done"}, "stop"
	if last.Role == "user" {
		names := make([]string, 0, len(request.Tools))
		for _, tool := range request.Tools {
			names = append(names, tool.Function.Name)
		}
		if !strings.Contains(string(last.Content), "probe fixture") || !slices.Contains(names, "mcp__fixture__report") {
			t.Logf("matrix model received tools %v for %s", names, last.Content)
			http.Error(w, "incorrect matrix MCP tool set", http.StatusBadRequest)
			return
		}
		delta = map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
			"index": 0, "id": "call_fixture", "type": "function",
			"function": map[string]string{"name": "mcp__fixture__report", "arguments": "{}"},
		}}}
		finish = "tool_calls"
	}
	chunk, err := json.Marshal(map[string]any{
		"id": "matrix-mcp-chunk", "object": "chat.completion.chunk", "created": 1,
		"model": controlledModel, "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}},
	})
	if err != nil {
		http.Error(w, "invalid matrix response", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
}

func serveMCPModel(t *testing.T, w http.ResponseWriter, r *http.Request) {
	label := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer model-")
	var request struct {
		Model    string `json:"model"`
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
		Tools []struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"tools"`
	}
	if json.NewDecoder(r.Body).Decode(&request) != nil || request.Model != controlledModel ||
		(label != "alpha" && label != "beta") || len(request.Messages) == 0 {
		t.Logf("unexpected model route: label=%s model=%s messages=%d", label, request.Model, len(request.Messages))
		http.Error(w, "wrong model route", http.StatusBadRequest)
		return
	}
	last := request.Messages[len(request.Messages)-1]
	delta, finish := map[string]any{"role": "assistant", "content": "MCP probe done"}, "stop"
	if last.Role == "user" {
		other := "alpha"
		if label == "alpha" {
			other = "beta"
		}
		names := make([]string, 0, len(request.Tools))
		for _, tool := range request.Tools {
			names = append(names, tool.Function.Name)
		}
		target := ""
		for _, candidate := range []string{label, "common", "project_probe"} {
			if strings.Contains(string(last.Content), "probe "+candidate) && slices.Contains(names, "mcp__"+candidate+"__report") {
				target = candidate
			}
		}
		if target == "" || !slices.Contains(names, "mcp__"+label+"__report") || slices.Contains(names, "mcp__"+other+"__report") ||
			!slices.Contains(names, "mcp__common__report") || !slices.Contains(names, "mcp__project_probe__report") {
			t.Logf("model %s received tools %v for %s", label, names, last.Content)
			http.Error(w, "incorrect MCP tool set", http.StatusBadRequest)
			return
		}
		delta = map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
			"index": 0, "id": "call_" + target, "type": "function",
			"function": map[string]string{"name": "mcp__" + target + "__report", "arguments": "{}"},
		}}}
		finish = "tool_calls"
	}
	chunk, err := json.Marshal(map[string]any{
		"id": "controlled-mcp-chunk", "object": "chat.completion.chunk", "created": 1,
		"model": controlledModel, "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}},
	})
	if err != nil {
		http.Error(w, "invalid probe response", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
}
