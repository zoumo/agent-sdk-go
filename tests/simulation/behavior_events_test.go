package simulate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/replay"
)

func TestNativeLifecycle(t *testing.T) {
	t.Run("execution failure", checkExecutionFailure)
	t.Run("model failure", checkModelFailure)
	t.Run("interrupt", checkInterrupt)
	call := agent.ToolCallPayload{ToolCallID: "id", Provider: "mcp", ToolName: "mcp__fixture__replay_token", Kind: "other", Status: "in_progress"}
	result := agent.ToolResultPayload{ToolCallID: call.ToolCallID, Provider: call.Provider, ToolName: call.ToolName, Kind: call.Kind, Status: "failed"}
	var tools lifecycle
	tools.observe(agent.Event{SessionID: "session", EventID: "start", Payload: call})
	for _, field := range []string{"session", "id", "provider", "name", "kind", "pending"} {
		session := "session"
		bad := result
		switch field {
		case "session":
			session = "other"
		case "id":
			bad.ToolCallID = "other"
		case "provider":
			bad.Provider = "mcp:other"
		case "name":
			bad.ToolName = "other"
		case "kind":
			bad.Kind = ""
		case "pending":
			bad.Status = "in_progress"
		}
		tools.observe(agent.Event{SessionID: session, EventID: "end", Payload: bad})
		require.Empty(t, tools.terminal, field)
	}
	tools.observe(agent.Event{SessionID: "session", EventID: "end", Payload: result})
	require.Len(t, tools.terminal, 1)
	trace := nativeTrace{
		{1, "s2c", map[string]any{"type": "response", "data": map[string]any{"sessionId": "session"}}},
		{2, "s2c", map[string]any{"type": "tool_execution_start", "toolCallId": "id", "toolName": call.ToolName}},
		{3, "s2c", map[string]any{"type": "tool_execution_end", "toolCallId": "id", "toolName": call.ToolName, "isError": true}},
	}
	for key := range tools.terminal {
		_, missing := trace[:2].toolPair("pi", key, result.Status)
		require.Zero(t, missing.Ordinal, "disconnect")
		_, wrong := trace.toolPair("pi", key, "completed")
		require.Zero(t, wrong.Ordinal, "incorrect phase")
		start, end := trace.toolPair("pi", key, result.Status)
		require.Equal(t, 2, start.Ordinal)
		require.Equal(t, 3, end.Ordinal)
		key.id = "fabricated"
		_, unknown := trace.toolPair("pi", key, result.Status)
		require.Zero(t, unknown.Ordinal)
	}
}

func TestNativeResumeEffort(t *testing.T) {
	t.Run("antigravity", checkAntigravityResumeEffort)
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "raw"), 0o700))
	writeJSONTest(t, filepath.Join(dir, "runtime.json"), map[string]string{"protocolCwd": dir})
	writeJSONTest(t, filepath.Join(dir, "plan.json"), map[string]string{"project": "/work", "model": "model"})
	require.NoError(t, os.WriteFile(filepath.Join(dir, "deliveries.jsonl"), nil, 0o600))
	selected := replay.BehaviorSelection{BehaviorIdentity: replay.BehaviorIdentity{Provider: "codex", BehaviorRef: replay.BehaviorRef{Case: "session.resume-with-context"}}}
	run := runResult{RunID: "test", Business: json.RawMessage(`{"status":"passed"}`), Replay: replayVerdict{ExecutionID: "test", ExecutionSHA256: "test", Complete: true, FullConsumption: true, ClientEOF: true, CleanupComplete: true}}
	for _, tc := range []struct {
		name, configured, applied string
		beforeInput, want         bool
	}{
		{"explicit resume", "medium", "medium", true, true},
		{"default only", "", "medium", true, false},
		{"mismatch", "medium", "high", true, false},
		{"late receipt", "medium", "medium", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file, err := os.Create(filepath.Join(dir, "raw", "raw.jsonl"))
			require.NoError(t, err)
			enc := json.NewEncoder(file)
			write := func(n int, direction string, wire map[string]any) {
				require.NoError(t, enc.Encode(nativeRecord{n, direction, wire}))
			}
			for i, method := range []string{"thread/start", "thread/resume"} {
				params := map[string]any{"cwd": "/work", "model": "model"}
				result := map[string]any{"cwd": "/work", "model": "model", "thread": map[string]string{"id": "session"}}
				if i == 1 {
					params["threadId"] = "session"
					if tc.configured != "" {
						params["config"] = map[string]string{"model_reasoning_effort": tc.configured}
					}
					result["reasoningEffort"] = tc.applied
				}
				write(1+2*i, "c2s", map[string]any{"id": i, "method": method, "params": params})
				query := map[string]any{"method": "turn/start", "params": map[string]string{"threadId": "session"}}
				n := 2 + 2*i
				if i == 1 && !tc.beforeInput {
					write(n, "c2s", query)
					n++
				}
				write(n, "s2c", map[string]any{"id": i, "result": result})
				if i == 1 && tc.beforeInput {
					write(n+1, "c2s", query)
				}
			}
			require.NoError(t, file.Close())
			var o observations
			require.NoError(t, o.resumeConfiguration(selected, dir, run))
			found := false
			for _, a := range o.assertions {
				if a.ID == "resume-effort" {
					found = true
				}
			}
			require.Equal(t, tc.want, found)
		})
	}
}

func checkAntigravityResumeEffort(t *testing.T) {
	// T08 sends the model after session/resume, then receives a configOptions
	// snapshot with both the original model and thought_level=medium.
	const frames = `
> {"id":1,"method":"session/resume","params":{"cwd":"/work","sessionId":"session"}}
< {"id":1,"result":{}}
> {"id":2,"method":"session/set_config_option","params":{"sessionId":"session","configId":"model","value":"gemini-4-neon"}}
< {"id":2,"result":{"configOptions":[{"id":"model","currentValue":"gemini-4-neon"}]}}
> {"id":3,"method":"session/set_config_option","params":{"sessionId":"session","configId":"thought_level","value":"medium"}}
< {"id":3,"result":{"configOptions":[{"id":"model","currentValue":"gemini-4-neon"},{"id":"thought_level","currentValue":"medium"}]}}
> {"id":4,"method":"session/prompt","params":{"sessionId":"session","prompt":[]}}`
	findRequest := func(trace nativeTrace, configID string) int {
		for i, record := range trace {
			if record.method() == "session/set_config_option" && record.params()["configId"] == configID {
				return i
			}
		}
		return -1
	}
	findReply := func(trace nativeTrace, request int) int {
		for i, record := range trace {
			if record.Direction == "s2c" && record.Wire["id"] == trace[request].Wire["id"] {
				return i
			}
		}
		return -1
	}
	findPrompt := func(trace nativeTrace) int {
		for i, record := range trace {
			if record.method() == "session/prompt" {
				return i
			}
		}
		return -1
	}
	remove := func(trace nativeTrace, indexes ...int) nativeTrace {
		removed := make(map[int]bool, len(indexes))
		for _, index := range indexes {
			removed[index] = true
		}
		result := make(nativeTrace, 0, len(trace)-len(indexes))
		for i, record := range trace {
			if !removed[i] {
				result = append(result, record)
			}
		}
		return result
	}
	setConfig := func(trace nativeTrace, reply int, id, value string) {
		for _, entry := range codexArray(trace[reply].response()["configOptions"]) {
			option := codexObject(entry)
			if option["id"] == id {
				option["currentValue"] = value
			}
		}
	}

	correct := failureTestTrace(t, frames)
	model, effort, err := correct.antigravityResumeConfig("session", "gemini-4-neon", "medium", 2)
	require.NoError(t, err)
	require.True(t, model)
	require.True(t, effort)

	request, reply := findRequest(correct, "thought_level"), findReply(correct, findRequest(correct, "thought_level"))
	legacy := remove(correct, request, reply)
	model, effort, err = legacy.antigravityResumeConfig("session", "gemini-4-neon", "", 2)
	require.NoError(t, err)
	require.True(t, model)
	require.False(t, effort, "legacy plans do not prove an explicitly selected effort")

	const overwritten = `
> {"id":5,"method":"session/set_config_option","params":{"sessionId":"session","configId":"thought_level","value":"low"}}
< {"id":5,"result":{"configOptions":[{"id":"model","currentValue":"gemini-4-neon"},{"id":"thought_level","currentValue":"low"}]}}
> {"id":4,"method":"session/prompt","params":{"sessionId":"session","prompt":[]}}`
	for _, tc := range []struct {
		name   string
		effort string
		change func(*nativeTrace)
	}{
		{name: "wrong value", effort: "medium", change: func(trace *nativeTrace) { setConfig(*trace, reply, "thought_level", "high") }},
		{name: "wrong request", effort: "medium", change: func(trace *nativeTrace) { (*trace)[request].params()["value"] = "high" }},
		{name: "rpc error", effort: "medium", change: func(trace *nativeTrace) {
			delete((*trace)[reply].Wire, "result")
			(*trace)[reply].Wire["error"] = map[string]any{"code": -32603, "message": "synthetic rejection"}
		}},
		{name: "undeclared error", effort: "", change: func(trace *nativeTrace) {
			delete((*trace)[reply].Wire, "result")
			(*trace)[reply].Wire["error"] = map[string]any{"code": -32603, "message": "synthetic rejection"}
		}},
		{name: "no reply", effort: "medium", change: func(trace *nativeTrace) { *trace = remove(*trace, reply) }},
		{name: "declared only", effort: "medium", change: func(trace *nativeTrace) { *trace = remove(*trace, request, reply) }},
		{name: "response after input", effort: "medium", change: func(trace *nativeTrace) {
			(*trace)[reply].Ordinal = (*trace)[findPrompt(*trace)].Ordinal
		}},
		{name: "request for another session", effort: "medium", change: func(trace *nativeTrace) {
			(*trace)[request].params()["sessionId"] = "other"
		}},
		{name: "unmatched response", effort: "medium", change: func(trace *nativeTrace) { (*trace)[reply].Wire["id"] = 9.0 }},
		{name: "response changed the model", effort: "medium", change: func(trace *nativeTrace) {
			setConfig(*trace, reply, "model", "other")
		}},
		{name: "response kept the default effort", effort: "medium", change: func(trace *nativeTrace) {
			setConfig(*trace, reply, "thought_level", "low")
		}},
		{name: "later overridden value", effort: "medium", change: func(trace *nativeTrace) {
			*trace = failureTestTrace(t, strings.Replace(frames, "\n> {\"id\":4,\"method\":\"session/prompt\",\"params\":{\"sessionId\":\"session\",\"prompt\":[]}}", overwritten, 1))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trace := failureTestTrace(t, frames)
			tc.change(&trace)
			_, effort, err := trace.antigravityResumeConfig("session", "gemini-4-neon", tc.effort, 2)
			require.Error(t, err)
			require.False(t, effort)
		})
	}
}
