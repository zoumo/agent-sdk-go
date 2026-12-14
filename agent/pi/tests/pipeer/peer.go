// Package pipeer serves the controlled Pi RPC peer used by adapter tests.
// It performs no model call and never reads a real user session.
package pipeer

import (
	"bufio"
	"encoding/json"
	"os"
	"slices"
	"strings"
)

// Serve answers Pi RPC requests on stdin with the reviewed synthetic frames.
// It is only invoked by a purpose-built test subprocess.
func Serve() {
	if expected := os.Getenv("SDK_PI_EXPECT_ENVIRONMENT"); expected != "" {
		var values map[string]*string
		if json.Unmarshal([]byte(expected), &values) != nil || slices.Contains(os.Args, "--session-dir") {
			os.Exit(37)
		}
		for key, want := range values {
			value, found := os.LookupEnv(key)
			if want == nil && found || want != nil && (!found || value != *want) {
				os.Exit(38)
			}
		}
	}
	if marker := os.Getenv("SDK_PI_LAUNCH_MARKER"); marker != "" {
		if err := os.WriteFile(marker, nil, 0o600); err != nil {
			os.Exit(26)
		}
	}
	if slices.Contains(os.Args, "--no-extensions") || slices.Contains(os.Args, "-ne") {
		os.Exit(20)
	}
	if expected := os.Getenv("SDK_PI_EXPECT_SESSION"); expected != "" {
		index := slices.Index(os.Args, "--session")
		if index < 0 || index+1 >= len(os.Args) || os.Args[index+1] != expected {
			os.Exit(33)
		}
	}
	thinking := "off"
	sessionID := os.Getenv("SDK_PI_PEER_SESSION_ID")
	if sessionID == "" {
		sessionID = "01-test"
	}
	if os.Getenv("SDK_PI_CHECK_OPTIONS") == "1" {
		for flag, want := range map[string]string{
			"--provider": "magpie",
			"--model":    "auto/deepseek-v4.1-flash-1017",
			"--thinking": "medium",
		} {
			index := slices.Index(os.Args, flag)
			if index < 0 || index+1 >= len(os.Args) || os.Args[index+1] != want {
				os.Exit(27)
			}
		}
		index := slices.Index(os.Args, "--append-system-prompt")
		if index < 0 || index+1 >= len(os.Args) || !slices.Contains(os.Args, "--no-tools") {
			os.Exit(28)
		}
		data, err := os.ReadFile(os.Args[index+1])
		if err != nil || string(data) != "Use the supplied context." {
			os.Exit(29)
		}
		thinking = "medium"
	}
	emit := json.NewEncoder(os.Stdout)
	scan := bufio.NewScanner(os.Stdin)
	active := false
	history := os.Getenv("SDK_PI_HISTORY_RESPONSE")
	historyRead := false
	var delayedPrompt map[string]any
	for scan.Scan() {
		var req struct {
			ID                string `json:"id"`
			Type              string `json:"type"`
			StreamingBehavior string `json:"streamingBehavior"`
			Message           string `json:"message"`
			Level             string `json:"level"`
			Provider          string `json:"provider"`
			Model             string `json:"modelId"`
			Images            []struct {
				Type     string `json:"type"`
				Data     string `json:"data"`
				MIMEType string `json:"mimeType"`
			} `json:"images"`
		}
		if err := json.Unmarshal(scan.Bytes(), &req); err != nil {
			os.Exit(21)
		}
		resp := map[string]any{"id": req.ID, "type": "response", "success": true, "command": req.Type}
		var events []string
		switch req.Type {
		case "get_state":
			resp["data"] = map[string]any{"sessionId": sessionID, "isStreaming": active, "thinkingLevel": thinking}
		case "get_commands":
			index := slices.Index(os.Args, "-e")
			if index < 0 || index+1 >= len(os.Args) {
				os.Exit(36)
			}
			extension := os.Args[index+1]
			resp["data"] = map[string]any{"commands": []map[string]any{
				{"name": "agent-sdk-session-ready", "source": "extension", "sourceInfo": map[string]string{"path": extension}},
				{"name": "agent-sdk-inject", "source": "extension", "sourceInfo": map[string]string{"path": extension}},
			}}
		case "get_entries":
			var fields map[string]json.RawMessage
			if history == "" || historyRead || json.Unmarshal(scan.Bytes(), &fields) != nil || fields["since"] != nil {
				os.Exit(35)
			}
			historyRead = true
			resp["data"] = json.RawMessage(history)
		case "set_thinking_level":
			if delayedPrompt != nil {
				if err := emit.Encode(delayedPrompt); err != nil {
					os.Exit(25)
				}
				delayedPrompt = nil
			}
			thinking = req.Level
			if thinking == "max" {
				thinking = "high"
			}
		case "set_model":
			if req.Provider != "magpie" || req.Model != "auto/another-model" {
				os.Exit(30)
			}
		case "prompt":
			if historyRead && req.StreamingBehavior == "" && strings.HasPrefix(req.Message, "/agent-sdk-inject ") {
				resp["data"] = map[string]string{"disposition": "handled"}
				break
			}
			if req.StreamingBehavior != "steer" || delayedPrompt != nil || (history != "" && !historyRead) {
				os.Exit(22)
			}
			// Check that local tracing adds no fields to the Pi prompt.
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(scan.Bytes(), &fields); err != nil {
				os.Exit(21)
			}
			for key := range fields {
				switch key {
				case "id", "type", "message", "images", "streamingBehavior":
				default:
					os.Exit(34)
				}
			}
			if req.Message == "/fixture" {
				resp["data"] = map[string]string{"disposition": "handled"}
				break
			}
			if req.Message == "settle before reply" && !active {
				resp["data"] = map[string]string{"disposition": "started"}
				delayedPrompt = resp
				if _, err := os.Stdout.WriteString(`{"type":"agent_start"}` + "\n" + `{"type":"agent_settled","aborted":false}` + "\n"); err != nil {
					os.Exit(32)
				}
				continue
			}
			if active {
				if len(req.Images) != 1 || req.Images[0].Type != "image" || req.Images[0].Data != "aGk=" || req.Images[0].MIMEType != "image/png" {
					os.Exit(31)
				}
				resp["data"] = map[string]string{"disposition": "queued"}
				break
			}
			active = true
			resp["data"] = map[string]string{"disposition": "started"}
			events = []string{
				`{"type":"agent_start"}`, `{"type":"message_start","message":{"role":"assistant","content":[]}}`,
				`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"Hi"}}`,
				`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"Hi"}],"stopReason":"stop"}}`,
				`{"type":"tool_execution_start","toolCallId":"t1","toolName":"read","args":{"path":"a"}}`,
				`{"type":"tool_execution_end","toolCallId":"t1","toolName":"read","result":{"content":[]},"isError":false}`,
				`{"type":"future_event","future":{"priority":7,"values":[1,true,null]}}`,
			}
			switch req.Message {
			case "exit peer":
				os.Exit(42)
			case "hello":
			case "retain frames":
				active = false
				events = append(events[:2],
					`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"first "}}`,
					`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"second"}}`,
					`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":42}}`,
				)
				for _, fill := range []string{"a", "b", "c"} {
					events = append(events, `{"type":"tool_execution_end","toolCallId":"`+fill+`","toolName":"read","result":{ "future":1e2, "text":"`+strings.Repeat(fill, 8192)+`" }}`)
				}
				events = append(events, `{"type":"agent_settled","aborted":false}`)
			case "think and answer":
				active = false
				events = append(events[:2],
					`{"type":"message_end","message":{"role":"assistant","content":[{"type":"thinking","thinking":"Consider the question."},{"type":"text","text":"Hi"}],"stopReason":"stop"}}`,
					`{"type":"agent_settled","aborted":false}`,
				)
			case "continue":
				active = false
				events = append(events[:2],
					`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"Continued."}],"stopReason":"stop"}}`,
					`{"type":"agent_settled","aborted":false}`,
				)
			case "fail":
				active = false
				events = append(events[:2],
					`{"type":"message_end","message":{"role":"assistant","content":[],"stopReason":"error","errorMessage":"connection lost"}}`,
					`{"type":"agent_end","willRetry":false}`,
					`{"type":"agent_settled","aborted":false}`,
				)
			default:
				os.Exit(22)
			}
		case "abort":
			if !active {
				os.Exit(23)
			}
			switch os.Getenv("SDK_PI_ABORT") {
			case "reject":
				resp["success"], resp["error"] = false, "abort refused"
			case "disconnect":
				os.Exit(42)
			default:
				active = false
				_, _ = os.Stdout.WriteString(`{"type":"agent_settled","aborted":true}` + "\n")
			}
		default:
			os.Exit(24)
		}
		if err := emit.Encode(resp); err != nil {
			os.Exit(25)
		}
		for _, frame := range events {
			if _, err := os.Stdout.WriteString(frame + "\n"); err != nil {
				os.Exit(32)
			}
		}
	}
	os.Exit(0)
}
