package conformance

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

func controlledACPAgent(mode string, input io.Reader, output io.Writer) error {
	decoder := json.NewDecoder(input)
	encoder := json.NewEncoder(output)
	prompts := 0
	resumed := false
	for {
		var request struct {
			ID     int
			Method string
			Params Object
		}
		if err := decoder.Decode(&request); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		response := Object{"jsonrpc": "2.0", "id": request.ID}
		result := Object{}
		switch request.Method {
		case "initialize":
			result = Object{"protocolVersion": 1, "authMethods": []Object{{"id": "gemini-api-key"}}}
		case "authenticate", "session/set_mode":
		case "session/new", "session/resume":
			result["sessionId"] = "synthetic-acp-session"
			resumed = request.Method == "session/resume"
		case "session/set_config_option":
			if mode == "model-rejected" {
				response["error"] = Object{"code": -32602, "message": "Unknown model ID"}
			} else {
				result["configOptions"] = []Object{{"id": "model", "currentValue": request.Params["value"]}}
			}
		case "session/prompt":
			text := "ACP-REPLAY-ORCHID"
			if !resumed {
				if prompts >= 2 {
					return errors.New("unexpected additional prompt on main")
				}
				text = []string{"Ready", "Done"}[prompts]
				prompts++
			}
			if err := encoder.Encode(Object{"jsonrpc": "2.0", "method": "session/update", "params": Object{
				"sessionId": request.Params["sessionId"], "update": Object{"sessionUpdate": "agent_message_chunk", "content": Object{"type": "text", "text": text}},
			}}); err != nil {
				return err
			}
			result["stopReason"] = "end_turn"
		default:
			return fmt.Errorf("unexpected ACP method %s", request.Method)
		}
		if response["error"] == nil {
			response["result"] = result
		}
		if err := encoder.Encode(response); err != nil {
			return err
		}
	}
}
