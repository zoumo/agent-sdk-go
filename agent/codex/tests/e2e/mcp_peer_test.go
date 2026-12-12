package e2e_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	modernVersion = "2026-07-28"
	legacyVersion = "2025-06-18"
	probeTool     = "ticket01_echo"
	probeDesc     = "Return the Ticket 01 MCP wire probe value."
	resultPrefix  = "TICKET01_MCP_RESULT_"
)

type mcpRequest struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method"`
	Params struct {
		LegacyVersion string `json:"protocolVersion,omitempty"`
		Name          string `json:"name,omitempty"`
		Arguments     struct {
			Phase string `json:"phase,omitempty"`
		} `json:"arguments"`
		Meta struct {
			Version      string         `json:"io.modelcontextprotocol/protocolVersion,omitempty"`
			Capabilities map[string]any `json:"io.modelcontextprotocol/clientCapabilities"`
		} `json:"_meta"`
	} `json:"params"`
	HeaderVersion string `json:"headerVersion,omitempty"`
	HeaderMethod  string `json:"headerMethod,omitempty"`
	HeaderName    string `json:"headerName,omitempty"`
	PeerPID       int    `json:"peerPID,omitempty"`
}

func (request mcpRequest) isModern(httpTransport bool) bool {
	return request.Method != "initialize" && request.Method != "notifications/initialized" &&
		request.Params.Meta.Version == modernVersion && request.Params.Meta.Capabilities != nil &&
		(!httpTransport || request.HeaderVersion == modernVersion && request.HeaderMethod == request.Method &&
			(request.Method != "tools/call" || request.HeaderName == request.Params.Name))
}

type mcpPeer struct {
	journal string
	dual    bool
}

func (peer mcpPeer) observe(request mcpRequest) error {
	file, err := os.OpenFile(peer.journal, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	return errors.Join(json.NewEncoder(file).Encode(request), file.Close())
}

func (peer mcpPeer) reply(request mcpRequest, httpTransport, legacyStdioInitialized bool) (int, map[string]any) {
	modern := request.isModern(httpTransport)
	legacy := peer.dual && request.Params.Meta.Version == "" &&
		(request.Method == "initialize" && request.Params.LegacyVersion == legacyVersion ||
			httpTransport && request.HeaderVersion == legacyVersion ||
			!httpTransport && legacyStdioInitialized)
	if request.Method == "notifications/initialized" && legacy {
		return http.StatusAccepted, nil
	}
	response := map[string]any{"jsonrpc": "2.0", "id": request.ID}
	result := map[string]any{}
	serverInfo := map[string]string{"name": "wire-probe", "version": "1"}
	capabilities := map[string]any{"tools": map[string]any{}}
	switch {
	case !modern && !legacy:
		response["error"] = map[string]any{"code": -32022, "message": "Unexpected MCP protocol", "data": map[string]any{"supported": []string{modernVersion}}}
		return http.StatusBadRequest, response
	case modern && request.Method == "server/discover":
		result["supportedVersions"] = []string{modernVersion}
		result["capabilities"] = capabilities
		result["ttlMs"] = 0
		result["cacheScope"] = "private"
	case legacy && request.Method == "initialize":
		result["protocolVersion"] = legacyVersion
		result["capabilities"] = capabilities
		result["serverInfo"] = serverInfo
	case request.Method == "tools/list":
		result["tools"] = []any{map[string]any{
			"name": probeTool, "description": probeDesc,
			"inputSchema": map[string]any{"type": "object", "required": []string{"phase"}, "properties": map[string]any{
				"phase": map[string]string{"type": "string"},
			}},
		}}
	case request.Method == "tools/call" && request.Params.Name == probeTool && request.Params.Arguments.Phase != "":
		result["content"] = []any{map[string]string{"type": "text", "text": resultPrefix + request.Params.Arguments.Phase}}
	default:
		response["error"] = map[string]any{"code": -32601, "message": "Unexpected MCP method or tool"}
		return http.StatusOK, response
	}
	if modern {
		result["resultType"] = "complete"
		result["_meta"] = map[string]any{"io.modelcontextprotocol/serverInfo": serverInfo}
	}
	response["result"] = result
	return http.StatusOK, response
}

func (peer mcpPeer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Connection", "close")
	if r.URL.Path != "/mcp" || r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var request mcpRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	request.HeaderVersion = r.Header.Get("MCP-Protocol-Version")
	request.HeaderMethod = r.Header.Get("Mcp-Method")
	request.HeaderName = r.Header.Get("Mcp-Name")
	if err := peer.observe(request); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	status, response := peer.reply(request, true, false)
	data, err := json.Marshal(response)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if response != nil {
		_, _ = w.Write(data)
	}
}

func TestCodexMCPStdioPeer(t *testing.T) {
	journal := os.Getenv("SDK_CODEX_MCP_JOURNAL")
	if journal == "" {
		t.Skip("launched as the stdio MCP peer")
	}
	peer := mcpPeer{journal: journal, dual: os.Getenv("SDK_CODEX_MCP_MODE") == "dual"}
	input, output := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	initialized := false
	for {
		var request mcpRequest
		if err := input.Decode(&request); err != nil {
			if errors.Is(err, io.EOF) {
				os.Exit(0)
			}
			os.Exit(2)
		}
		request.PeerPID = os.Getpid()
		if err := peer.observe(request); err != nil {
			os.Exit(2)
		}
		status, response := peer.reply(request, false, initialized)
		if status == http.StatusOK && request.Method == "initialize" {
			initialized = true
		}
		if response != nil && len(request.ID) > 0 {
			if err := output.Encode(response); err != nil {
				os.Exit(2)
			}
		}
	}
}

func readMCPRequests(t *testing.T, journal string) []mcpRequest {
	t.Helper()
	file, err := os.Open(journal)
	require.NoError(t, err)
	defer file.Close()
	decoder := json.NewDecoder(file)
	var requests []mcpRequest
	for decoder.More() {
		var request mcpRequest
		require.NoError(t, decoder.Decode(&request))
		requests = append(requests, request)
	}
	return requests
}
