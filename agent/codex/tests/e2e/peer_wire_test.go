package e2e_test

import (
	"bytes"
	"context"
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
)

func TestCodexMCPFixtureWire(t *testing.T) {
	for _, transport := range []string{"stdio", "http"} {
		for _, mode := range []string{"modern-only", "dual"} {
			t.Run(transport+"/"+mode, func(t *testing.T) {
				journal := filepath.Join(t.TempDir(), "requests.jsonl")
				require.NoError(t, os.WriteFile(journal, nil, 0o600))
				exchange := fixtureExchange(t, journal, transport, mode)
				meta := `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}`
				handshake := exchange("initialize", `{"protocolVersion":"2025-06-18"}`)
				if mode == "dual" {
					require.Contains(t, handshake, `"protocolVersion":"2025-06-18"`)
					require.Contains(t, exchange("tools/list", `{}`), probeTool)
					require.Contains(t, exchange("tools/call", `{"name":"`+probeTool+`","arguments":{"phase":"legacy"}}`), resultPrefix+"legacy")
				} else {
					require.Contains(t, handshake, `"error"`)
					require.Contains(t, exchange("tools/call", `{"name":"`+probeTool+`","arguments":{"phase":"legacy"}}`), `"error"`)
				}
				discovery := exchange("server/discover", `{`+meta+`}`)
				require.Contains(t, discovery, `"supportedVersions":["2026-07-28"]`)
				require.Contains(t, discovery, `"ttlMs":0`)
				require.Contains(t, discovery, `"cacheScope":"private"`)
				require.Contains(t, exchange("tools/list", `{`+meta+`}`), probeTool)
				require.Contains(t, exchange("tools/call", `{`+meta+`,"name":"`+probeTool+`","arguments":{"phase":"probe"}}`), resultPrefix+"probe")
				wire := readMCPRequests(t, journal)
				require.False(t, wire[0].isModern(transport == "http"))
				for _, request := range wire[len(wire)-3:] {
					require.True(t, request.isModern(transport == "http"))
				}
			})
		}
	}
}

func fixtureExchange(t *testing.T, journal, transport, mode string) func(string, string) string {
	t.Helper()
	if transport == "http" {
		peer := mcpPeer{journal: journal, dual: mode == "dual"}
		return func(method, params string) string {
			request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp", strings.NewReader(testMCPRequest(method, params)))
			if strings.Contains(params, modernVersion) {
				request.Header.Set("MCP-Protocol-Version", modernVersion)
				request.Header.Set("Mcp-Method", method)
				request.Header.Set("Mcp-Name", probeTool)
			} else if method != "initialize" {
				request.Header.Set("MCP-Protocol-Version", legacyVersion)
			}
			response := httptest.NewRecorder()
			peer.ServeHTTP(response, request)
			return response.Body.String()
		}
	}
	executable, err := os.Executable()
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 10*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, executable, "-test.run=^TestCodexMCPStdioPeer$")
	cmd.Env = []string{"SDK_CODEX_MCP_JOURNAL=" + journal, "SDK_CODEX_MCP_MODE=" + mode, "GORACE=atexit_sleep_ms=0"}
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		require.NoError(t, stdin.Close())
		require.NoError(t, cmd.Wait())
	})
	decoder := json.NewDecoder(stdout)
	return func(method, params string) string {
		_, err := fmt.Fprintln(stdin, testMCPRequest(method, params))
		require.NoError(t, err)
		var response json.RawMessage
		require.NoError(t, decoder.Decode(&response))
		return string(response)
	}
}

func testMCPRequest(method, params string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":%q,"params":%s}`, method, params)
}

func TestCodexMCPControlledResponses(t *testing.T) {
	model := controlledResponses{phase: "warm-attach"}
	for _, test := range []struct {
		name, input, tools, want string
		status                   int
	}{
		{"seed", `{"role":"user","content":[{"text":"ticket01 seed turn"}]}`, `[]`, seedReply, http.StatusOK},
		{
			"namespaced call", `{"role":"user","content":[{"text":"ticket01 call the wire probe tool"}]}`,
			`[{"type":"namespace","name":"mcp__wire_probe","tools":[{"type":"function","name":"` + probeTool + `","description":"` + probeDesc + `"}]}]`,
			`"namespace":"mcp__wire_probe"`, http.StatusOK,
		},
		{
			"missing tool", `{"role":"user","content":[{"text":"ticket01 call the wire probe tool"}]}`, `[]`,
			"did not expose the MCP tool", http.StatusBadRequest,
		},
		{
			"tool output", `{"call_id":"` + probeCallID + `","output":[{"type":"input_text","text":"` + resultPrefix + `warm-attach"}]}`, `[]`,
			probeReply, http.StatusOK,
		},
		{"wrong tool output", `{"call_id":"` + probeCallID + `","output":"wrong"}`, `[]`, "lacks the fixture result", http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", bytes.NewBufferString(`{"input":[`+test.input+`],"tools":`+test.tools+`}`))
			model.ServeHTTP(response, request)
			require.Equal(t, test.status, response.Code)
			require.Contains(t, response.Body.String(), test.want)
			if test.status == http.StatusOK {
				require.Contains(t, response.Body.String(), "event: response.completed")
			}
		})
	}
}
