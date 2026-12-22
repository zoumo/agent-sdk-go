package simulate

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

func checkExecutionFailure(t *testing.T) {
	native := []string{
		`{"type":"system","subtype":"init","session_id":"s","cwd":"/work"}`,
		`{"type":"system","subtype":"session_state_changed","session_id":"s","state":"running","uuid":"start"}`,
		`{"type":"assistant","uuid":"a","session_id":"s","user_message_uuid":"input","message":{"role":"assistant","content":[{"type":"tool_use","name":"Read","id":"read","input":{"file_path":"/work/sample.txt"}}]}}`,
		`{"type":"user","uuid":"u","session_id":"s","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"read","content":"turquoise"}]}}`,
		`{"type":"result","uuid":"r","session_id":"s","user_message_uuid":"input","user_message_uuids":["input"],"is_error":true,"subtype":"error_max_turns","terminal_reason":"max_turns"}`,
		`{"type":"system","subtype":"session_state_changed","session_id":"s","state":"idle","uuid":"end"}`,
	}
	fixture := func() (*claudeBehaviorTrace, []failureDelivery) {
		trace := &claudeBehaviorTrace{inputs: make([]claudeBehaviorFrame, 1)}
		trace.inputs[0].Wire.UUID = "input"
		trace.inputs[0].Wire.Message.Role = "user"
		rows := []failureDelivery{{Connection: "main", Kind: "submission", SessionID: "s", Sent: true, Submission: "input"}}
		for i, raw := range native {
			frame := claudeBehaviorFrame{Ordinal: 2 * (i + 1), Direction: "s2c"}
			require.NoError(t, json.Unmarshal([]byte(raw), &frame.Wire))
			trace.main = append(trace.main, frame)
			meta := map[string]any{"type": frame.Wire.Type, "uuid": frame.Wire.UUID, "userMessageUuid": "input"}
			if frame.Wire.Subtype == "session_state_changed" {
				meta["source"] = map[string]any{"sessionId": "s"}
				meta["subtype"] = frame.Wire.Subtype
				meta["nativeState"] = frame.Wire.State
			}
			event := &agent.Event{EventID: strconv.Itoa(i), SessionID: "s", Native: &agent.NativeEvent{AgentType: "claude", Raw: json.RawMessage(raw)}, Meta: map[string]any{"claude": meta}}
			switch i {
			case 1:
				event.Payload = agent.StateUpdatePayload{PreviousState: agent.StateUnknown, State: agent.StateRunning}
			case 2:
				event.Payload = agent.ToolCallPayload{ToolCallID: "read", ToolName: "Read", RawInput: map[string]any{"file_path": "/work/sample.txt"}}
			case 3:
				event.Payload = agent.ToolResultPayload{ToolCallID: "read", Status: "completed"}
			case 4:
				meta["resultSubtype"] = "error_max_turns"
				meta["terminalReason"] = "max_turns"
				event.Payload = agent.SessionErrorPayload{Reason: "native_result_error", Message: "max turns"}
			case 5:
				event.Payload = agent.StateUpdatePayload{PreviousState: agent.StateRunning, State: agent.StateIdle}
			}
			rows = append(rows, failureDelivery{Connection: "main", Kind: "execution-failure", Event: event})
		}
		return trace, rows
	}
	for state, index := range map[string]int{"running": 1, "idle": 5} {
		for _, mutation := range []string{"missing raw", "missing delivery", "duplicate raw", "raw session", "raw child", "raw UUID", "delivery child", "delivery parent", "delivery source", "delivery UUID", "projection UUID", "wrong state", "wrong ordinal"} {
			t.Run(state+"/"+mutation, func(t *testing.T) {
				trace, rows := fixture()
				frame := &trace.main[index]
				event := rows[index+1].Event
				meta := event.Meta["claude"].(map[string]any)
				switch mutation {
				case "missing raw":
					trace.main = slices.Delete(trace.main, index, index+1)
				case "missing delivery":
					rows = slices.Delete(rows, index+1, index+2)
				case "duplicate raw":
					duplicate := *frame
					duplicate.Ordinal++
					trace.main = slices.Insert(trace.main, index+1, duplicate)
				case "raw session":
					frame.Wire.SessionID = "other"
				case "raw child":
					frame.Wire.AgentID = new("child")
				case "raw UUID":
					frame.Wire.UUID = "other"
				case "delivery child", "delivery parent":
					key := "agent_id"
					if mutation == "delivery parent" {
						key = "parent_tool_use_id"
					}
					event.Native.Raw = json.RawMessage(strings.Replace(string(event.Native.Raw), `"state":`, `"`+key+`":"child","state":`, 1))
				case "delivery source":
					meta["source"].(map[string]any)["agentId"] = "child"
				case "delivery UUID":
					event.Native.Raw = json.RawMessage(strings.Replace(string(event.Native.Raw), frame.Wire.UUID, "foreign", 1))
					meta["uuid"] = "foreign"
				case "projection UUID":
					meta["uuid"] = "foreign"
				case "wrong state":
					frame.Wire.State = "running"
					if state == "running" {
						frame.Wire.State = "idle"
					}
				case "wrong ordinal":
					frame.Ordinal = 1
				}
				require.False(t, trace.matchesFailure(rows))
			})
		}
	}
	t.Run("reversed boundaries", func(t *testing.T) {
		trace, rows := fixture()
		trace.main[1].Wire, trace.main[5].Wire = trace.main[5].Wire, trace.main[1].Wire
		require.False(t, trace.matchesFailure(rows))
		trace, rows = fixture()
		rows[2], rows[6] = rows[6], rows[2]
		require.False(t, trace.matchesFailure(rows))
	})
	t.Run("split Read", func(t *testing.T) {
		trace, rows := fixture()
		thinking := `{"type":"assistant","uuid":"thinking","session_id":"s","user_message_uuid":"input","message":{"id":"msg","role":"assistant","content":[{"type":"thinking","thinking":"read"}]}}`
		var first claudeBehaviorFrame
		first.Ordinal = 5
		first.Direction = "s2c"
		require.NoError(t, json.Unmarshal([]byte(thinking), &first.Wire))
		call := &trace.main[2].Wire
		call.Submission = ""
		call.Message.ID = "msg"
		trace.main = slices.Insert(trace.main, 2, first)
		event := rows[3].Event
		event.Native.Raw = json.RawMessage(strings.Replace(native[2], `"user_message_uuid":"input","message":{`, `"message":{"id":"msg",`, 1))
		meta := event.Meta["claude"].(map[string]any)
		delete(meta, "userMessageUuid")
		rows = slices.Insert(rows, 3, failureDelivery{Connection: "main", Kind: "execution-failure", Event: &agent.Event{SessionID: "s", EventID: "thinking", Native: &agent.NativeEvent{AgentType: "claude", Raw: json.RawMessage(thinking)}}})
		require.True(t, trace.matchesFailure(rows))
		meta["userMessageUuid"] = "other"
		require.False(t, trace.matchesFailure(rows))
		delete(meta, "userMessageUuid")
		trace.main[3].Wire.Message.ID = "other"
		require.False(t, trace.matchesFailure(rows))
		trace.main[3].Wire.Message.ID = "msg"
		trace.main[2].Wire.Submission = "conflict"
		require.False(t, trace.matchesFailure(rows))
	})
	trace, rows := fixture()
	require.True(t, trace.matchesFailure(rows))
	// The usage projection may own the raw result before the SDK error.
	projection := *rows[5].Event
	projection.EventID = "usage"
	projection.Payload = agent.UsageUpdatePayload{}
	rows[5].Event.Native = nil
	split := append([]failureDelivery{}, rows[:5]...)
	split = append(split, failureDelivery{Connection: "main", Kind: "execution-failure", Event: &projection})
	split = append(split, rows[5:]...)
	trace.inputs[0].Wire.UUID = "recorded"
	trace.main[2].Wire.Submission = "recorded"
	trace.main[4].Wire.Submission = "recorded"
	trace.main[4].Wire.Submissions = []string{"recorded"}
	require.True(t, trace.matchesFailure(split))
	for _, name := range []string{"unsent", "submission", "session", "child", "tool", "result", "wrong turn", "list", "canceled", "startup", "transport", "no error", "wrong projection", "report only", "retry", "no idle", "cancel idle", "no content", "no progress", "no raw"} {
		t.Run(name, func(t *testing.T) {
			trace, rows := fixture()
			result := &trace.main[4].Wire
			switch name {
			case "unsent":
				rows[0].Sent = false
			case "submission":
				rows[0].Submission = "other"
			case "session":
				rows[5].Event.SessionID = "child"
			case "child":
				trace.main[2].Wire.Parent = "parent"
			case "tool":
				trace.main[2].Wire.Message.Content.Blocks[0].ToolUse.Name = "Write"
			case "result":
				result.UUID = "wrong"
			case "wrong turn":
				result.Submission = "wrong"
			case "list":
				result.Submissions = append(result.Submissions, "retry")
			case "canceled":
				result.Terminal = "aborted_tools"
			case "startup", "transport":
				rows[5].Event.Payload = agent.SessionErrorPayload{Reason: name}
			case "no error":
				rows[5].Event.Payload = nil
			case "wrong projection":
				rows[5].Event.Meta["claude"].(map[string]any)["uuid"] = "wrong"
			case "report only":
				rows = nil
			case "retry":
				retry := trace.main[4]
				retry.Wire.Subtype = "success"
				trace.main = append(trace.main, retry)
			case "cancel idle":
				rows[6].Event.Payload = agent.StateUpdatePayload{PreviousState: agent.StateRunning, State: agent.StateIdle, StopReason: "canceled"}
			case "no content":
				trace.main[3].Wire.Message.Content.Blocks[0].ToolResult.Content = nil
			case "no idle":
				rows = rows[:6]
			case "no progress":
				rows = append(rows[:3], rows[4:]...)
			case "no raw":
				rows[5].Event.Native = nil
			}
			require.False(t, trace.matchesFailure(rows))
		})
	}
}

func checkInterrupt(t *testing.T) {
	for _, reason := range []string{"aborted_tools", "aborted_streaming", "max_turns", "interrupted", ""} {
		frames := make([]claudeBehaviorFrame, 6)
		for i := range frames {
			frames[i].Ordinal = i + 1
			frames[i].Direction = "s2c"
			frames[i].Wire.SessionID = "s"
		}
		frames[0].Wire.Type = "system"
		frames[0].Wire.Subtype = "init"
		frames[5].Wire.Type = "system"
		frames[5].Wire.Subtype = "session_state_changed"
		frames[5].Wire.State = "idle"
		frames[5].Wire.UUID = "idle"
		frames[4].Wire.Type = "result"
		frames[1].Wire.Type = "stream_event"
		frames[1].Wire.UUID = "progress"
		frames[2].Direction = "c2s"
		frames[2].Wire.Type = "control_request"
		frames[2].Wire.Request.Subtype = "interrupt"
		frames[2].Wire.RequestID = "id"
		frames[3].Wire.Type = "control_response"
		frames[3].Wire.Response.Subtype = "success"
		frames[3].Wire.Response.RequestID = "id"
		frames[4].Wire.Subtype = "error_during_execution"
		frames[4].Wire.IsError = new(true)
		frames[4].Wire.Terminal = reason
		trace := claudeBehaviorTrace{main: frames, inputs: frames[:1], results: frames[4:5], delivered: map[string]bool{"progress": true, "idle": true}}
		trace.interrupt()
		require.Equal(t, reason == "aborted_tools" || reason == "aborted_streaming", len(trace.assertions) == 2, reason)
		if reason == "aborted_tools" {
			for _, mutation := range []string{"api", "queued", "idle", "duplicate", "success"} {
				changed := trace
				changed.assertions = nil
				changed.main = append([]claudeBehaviorFrame(nil), frames...)
				changed.results = changed.main[4:5]
				switch mutation {
				case "api":
					changed.results[0].Wire.APIError = new(500)
				case "queued":
					changed.results[0].Wire.Queued = 1
				case "idle":
					changed.main[5].Wire.SessionID = "other"
				case "duplicate":
					changed.main = append(changed.main, frames[2])
				case "success":
					changed.results[0].Wire.IsError = new(false)
				}
				changed.interrupt()
				require.Len(t, changed.assertions, 1, mutation)
			}
		}
	}
}
