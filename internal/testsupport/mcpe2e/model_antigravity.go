package mcpe2e

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

const antigravityMCPTool = "replay_token"

// GeminiModel is a loopback Gemini generateContent endpoint. It asks
// Antigravity to call the fixture tool once, then echoes the marker returned
// through the functionResponse so the test can prove the ACP MCP round trip.
type GeminiModel struct {
	Endpoint string
	Model    string
	t        *testing.T
}

func StartGeminiModel(t *testing.T, model string) *GeminiModel {
	t.Helper()
	gemini := &GeminiModel{Model: model, t: t}
	server := httptest.NewServer(http.HandlerFunc(gemini.serve))
	t.Cleanup(server.Close)
	gemini.Endpoint = server.URL
	return gemini
}

func AntigravityEnv(t *testing.T, endpoint string) map[string]string {
	t.Helper()
	return map[string]string{
		"HOME":                      t.TempDir(),
		"PATH":                      os.Getenv("PATH"),
		"GEMINI_API_KEY":            "fixture",
		"GOOGLE_GEMINI_BASE_URL":    endpoint,
		"GOOGLE_GENAI_USE_VERTEXAI": "false",
	}
}

type geminiModelRequest struct {
	Contents []struct {
		Role  string            `json:"role"`
		Parts []json.RawMessage `json:"parts"`
	} `json:"contents"`
	Tools []struct {
		FunctionDeclarations []struct {
			Name string `json:"name"`
		} `json:"functionDeclarations"`
	} `json:"tools"`
}

func (m *GeminiModel) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"models":[]}`))
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<24))
	if err != nil {
		http.Error(w, "unreadable Gemini request", http.StatusBadRequest)
		return
	}
	if strings.Contains(r.URL.Path, "countTokens") {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"totalTokens":17}`))
		return
	}
	var request geminiModelRequest
	_ = json.Unmarshal(raw, &request)
	parts := m.responseParts(request)
	m.t.Logf("Gemini model request path=%s contents=%d tools=%d parts=%d",
		r.URL.Path, len(request.Contents), len(request.Tools), len(parts))
	payload := map[string]any{
		"candidates": []any{map[string]any{
			"index": 0, "content": map[string]any{"role": "model", "parts": parts},
			"finishReason": "STOP",
		}},
		"usageMetadata": map[string]any{
			"promptTokenCount": 17, "candidatesTokenCount": 4, "totalTokenCount": 21,
		},
	}
	if strings.Contains(r.URL.Path, "streamGenerateContent") {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		data, err := json.Marshal(payload)
		if err != nil {
			m.t.Errorf("marshal Gemini stream response: %v", err)
			return
		}
		_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		m.t.Errorf("encode Gemini response: %v", err)
	}
}

func (m *GeminiModel) responseParts(request geminiModelRequest) []any {
	if len(request.Contents) != 0 {
		last := request.Contents[len(request.Contents)-1]
		var lastBody strings.Builder
		for _, part := range last.Parts {
			lastBody.Write(part)
		}
		if strings.Contains(lastBody.String(), `"functionResponse"`) {
			marker := replayMarker.FindString(lastBody.String())
			text := "MCP_PROBE_MISSING"
			if marker != "" {
				text = "MCP_PROBE_OK " + marker
			}
			return []any{map[string]any{"text": text}}
		}
	}
	for _, tool := range request.Tools {
		for _, declaration := range tool.FunctionDeclarations {
			var args map[string]any
			switch {
			case strings.Contains(declaration.Name, antigravityMCPTool):
				args = map[string]any{}
			case declaration.Name == "call_mcp_tool":
				args = map[string]any{"ServerName": "fixture", "ToolName": antigravityMCPTool, "Arguments": map[string]any{}}
			}
			if args != nil {
				signature := base64.StdEncoding.EncodeToString([]byte("skip_thought_signature_validator"))
				return []any{map[string]any{
					"functionCall":     map[string]any{"name": declaration.Name, "args": args},
					"thoughtSignature": signature,
				}}
			}
		}
	}
	return []any{map[string]any{"text": "MCP_PROBE_READY"}}
}
