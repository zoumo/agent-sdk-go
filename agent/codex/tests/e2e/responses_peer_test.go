package e2e_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

const (
	seedPrompt  = "ticket01 seed turn"
	seedReply   = "TICKET01_PERSISTED"
	probePrompt = "ticket01 call the wire probe tool"
	probeReply  = "TICKET01_TOOL_ROUND_TRIP"
	probeCallID = "call_ticket01_probe"
)

type modelTool struct {
	Type        string      `json:"type"`
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Tools       []modelTool `json:"tools"`
}

type controlledResponses struct{ phase string }

func (model controlledResponses) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/v1/responses" || r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	var request struct {
		Tools []modelTool `json:"tools"`
		Input []struct {
			Role    string          `json:"role"`
			CallID  string          `json:"call_id"`
			Output  json.RawMessage `json:"output"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"input"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, "invalid controlled Responses request", http.StatusBadRequest)
		return
	}
	for _, item := range slices.Backward(request.Input) {
		if item.CallID == probeCallID && len(item.Output) > 0 {
			if !strings.Contains(string(item.Output), resultPrefix+model.phase) {
				http.Error(w, "tool output lacks the fixture result", http.StatusBadRequest)
				return
			}
			writeModelReply(w, "probe_done", assistantReply(probeReply))
			return
		}
		if item.Role != "user" {
			continue
		}
		for _, part := range item.Content {
			switch part.Text {
			case seedPrompt:
				writeModelReply(w, "seed", assistantReply(seedReply))
				return
			case probePrompt:
				if call := probeCall(request.Tools, model.phase); call != nil {
					writeModelReply(w, "probe_call", call)
					return
				}
				http.Error(w, "Codex did not expose the MCP tool to the model", http.StatusBadRequest)
				return
			}
		}
		break
	}
	http.Error(w, "unexpected controlled Responses input", http.StatusBadRequest)
}

func probeCall(tools []modelTool, phase string) map[string]any {
	for _, tool := range tools {
		if tool.Type == "namespace" {
			if call := probeCall(tool.Tools, phase); call != nil {
				call["namespace"] = tool.Name
				return call
			}
		}
		if tool.Type == "function" && strings.HasSuffix(tool.Name, probeTool) && strings.Contains(tool.Description, probeDesc) {
			return map[string]any{
				"type": "function_call", "call_id": probeCallID, "name": tool.Name,
				"arguments": fmt.Sprintf(`{"phase":%q}`, phase),
			}
		}
	}
	return nil
}

func assistantReply(text string) map[string]any {
	return map[string]any{
		"type": "message", "role": "assistant", "id": "msg_" + text,
		"content": []any{map[string]string{"type": "output_text", "text": text}},
	}
}

func writeModelReply(w http.ResponseWriter, id string, item map[string]any) {
	response := map[string]any{"id": "resp_" + id, "usage": map[string]int{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2}}
	w.Header().Set("Content-Type", "text/event-stream")
	for _, event := range []map[string]any{
		{"type": "response.created", "response": response},
		{"type": "response.output_item.done", "item": item},
		{"type": "response.completed", "response": response},
	} {
		data, err := json.Marshal(event)
		if err != nil {
			return
		}
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event["type"], data)
	}
}
