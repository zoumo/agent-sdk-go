package mcpe2e

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const claudeMCPTool = "mcp__fixture__replay_token"

var replayMarker = regexp.MustCompile(`REPLAY_(?:MCP_)?[0-9a-f]+`)

// ClaudeModel is a loopback Anthropic Messages endpoint. It asks Claude Code
// to call the fixture tool once, then echoes the marker returned through the
// tool_result so the test can prove the native MCP round trip completed.
type ClaudeModel struct {
	Endpoint string
	Model    string
	t        *testing.T
}

func StartClaudeModel(t *testing.T, model string) *ClaudeModel {
	t.Helper()
	claude := &ClaudeModel{Model: model, t: t}
	server := httptest.NewServer(http.HandlerFunc(claude.serve))
	t.Cleanup(server.Close)
	claude.Endpoint = server.URL
	return claude
}

func ClaudeEnv(t *testing.T, endpoint, model string) []string {
	t.Helper()
	home := t.TempDir()
	env := []string{
		"HOME=" + home,
		"PATH=" + os.Getenv("PATH"),
		"CLAUDE_CONFIG_DIR=" + filepath.Join(home, ".claude"),
		"CLAUDE_CODE_SIMPLE=1",
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
		"DISABLE_AUTOUPDATER=1",
		"ANTHROPIC_BASE_URL=" + endpoint,
		"ANTHROPIC_AUTH_TOKEN=fixture",
		"ANTHROPIC_MODEL=" + model,
	}
	for _, key := range []string{
		"ANTHROPIC_DEFAULT_HAIKU_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL",
		"ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_SMALL_FAST_MODEL",
	} {
		env = append(env, key+"="+model)
	}
	return env
}

type claudeModelRequest struct {
	Stream   bool `json:"stream"`
	Messages []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"messages"`
	Tools []struct {
		Name string `json:"name"`
	} `json:"tools"`
}

func (m *ClaudeModel) serve(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/v1/messages/count_tokens":
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"input_tokens":17}`))
		return
	case "/v1/messages":
	default:
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<24))
	if err != nil {
		http.Error(w, "unreadable Claude model request", http.StatusBadRequest)
		return
	}
	var request claudeModelRequest
	if json.Unmarshal(raw, &request) != nil {
		http.Error(w, "invalid Claude model request", http.StatusBadRequest)
		return
	}
	hasTool := m.hasTool(request)
	awaiting := m.awaitingToolResult(request)
	m.t.Logf("Claude model request path=%s stream=%t messages=%d tools=%d fixture_tool=%t awaiting_tool_result=%t",
		r.URL.Path, request.Stream, len(request.Messages), len(request.Tools), hasTool, awaiting)
	if awaiting {
		marker := replayMarker.FindString(string(raw))
		if marker == "" {
			m.reply(w, request.Stream, textBlocks("MCP_PROBE_MISSING"), "end_turn")
			return
		}
		m.reply(w, request.Stream, textBlocks("MCP_PROBE_OK "+marker), "end_turn")
		return
	}
	if !hasTool {
		m.reply(w, request.Stream, textBlocks("MCP_PROBE_READY"), "end_turn")
		return
	}
	m.reply(w, request.Stream, toolUseBlocks(), "tool_use")
}

func (m *ClaudeModel) hasTool(request claudeModelRequest) bool {
	for _, tool := range request.Tools {
		if tool.Name == claudeMCPTool {
			return true
		}
	}
	return false
}

func (m *ClaudeModel) awaitingToolResult(request claudeModelRequest) bool {
	if len(request.Messages) == 0 {
		return false
	}
	last := request.Messages[len(request.Messages)-1]
	return last.Role == "user" && strings.Contains(string(last.Content), `"tool_result"`)
}

func (m *ClaudeModel) reply(w http.ResponseWriter, stream bool, blocks []map[string]any, stopReason string) {
	// Each reply starts a new block index space, even within the same turn.
	messageID := "msg_fixture_" + rand.Text()
	if !stream {
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{
			"id": messageID, "type": "message", "role": "assistant", "model": m.Model,
			"content": blocks, "stop_reason": stopReason, "stop_sequence": nil,
			"usage": map[string]any{"input_tokens": 17, "output_tokens": 9},
		}); err != nil {
			m.t.Errorf("encode Claude response: %v", err)
		}
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	writeEvent(w, "message_start", map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id": messageID, "type": "message", "role": "assistant", "model": m.Model,
			"content": []any{}, "stop_reason": nil, "stop_sequence": nil,
			"usage": map[string]any{"input_tokens": 17, "output_tokens": 1},
		},
	})
	for index, block := range blocks {
		switch block["type"] {
		case "tool_use":
			writeEvent(w, "content_block_start", map[string]any{
				"type": "content_block_start", "index": index, "content_block": block,
			})
			writeEvent(w, "content_block_delta", map[string]any{
				"type": "content_block_delta", "index": index,
				"delta": map[string]any{"type": "input_json_delta", "partial_json": "{}"},
			})
		default:
			writeEvent(w, "content_block_start", map[string]any{
				"type": "content_block_start", "index": index,
				"content_block": map[string]any{"type": "text", "text": ""},
			})
			writeEvent(w, "content_block_delta", map[string]any{
				"type": "content_block_delta", "index": index,
				"delta": map[string]any{"type": "text_delta", "text": block["text"]},
			})
		}
		writeEvent(w, "content_block_stop", map[string]any{"type": "content_block_stop", "index": index})
	}
	writeEvent(w, "message_delta", map[string]any{
		"type": "message_delta", "delta": map[string]any{"stop_reason": stopReason, "stop_sequence": nil},
		"usage": map[string]any{"output_tokens": 9},
	})
	writeEvent(w, "message_stop", map[string]any{"type": "message_stop"})
}

func writeEvent(w http.ResponseWriter, name string, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, data)
}

func textBlocks(text string) []map[string]any {
	return []map[string]any{{"type": "text", "text": text}}
}

func toolUseBlocks() []map[string]any {
	return []map[string]any{{
		"type": "tool_use", "id": "toolu_fixture", "name": claudeMCPTool, "input": map[string]any{},
	}}
}
