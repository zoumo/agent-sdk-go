package simulate

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

const codexFailureMessage = `"{\"error\":{\"message\":\"fixture065_model_rejected\",\"type\":\"invalid_request_error\",\"code\":\"invalid_request\"}}"`

const codexFailureFrames = `
> {"id":1,"method":"thread/start","params":{"model":"group/free-worker"}}
< {"id":1,"result":{"thread":{"id":"session"},"model":"group/free-worker","modelProvider":"fixture065"}}
> {"id":2,"method":"turn/start","params":{"threadId":"session","input":[{"type":"text","text":"Reply only TEST065."}]}}
< {"id":2,"result":{"turn":{"id":"turn","status":"inProgress"}}}
< {"method":"turn/started","params":{"threadId":"session","turn":{"id":"turn","status":"inProgress"}}}
< {"method":"item/completed","params":{"threadId":"session","turnId":"turn","item":{"type":"userMessage","content":[{"type":"text","text":"Reply only TEST065."}]}}}
< {"method":"thread/status/changed","params":{"threadId":"session","status":{"type":"systemError"}}}
< {"method":"error","params":{"threadId":"session","turnId":"turn","error":{"message":` + codexFailureMessage + `},"willRetry":false}}
< {"method":"turn/completed","params":{"threadId":"session","turn":{"id":"turn","status":"failed","error":{"message":` + codexFailureMessage + `}}}}`

const (
	piFailedAssistant = `{"role":"assistant","provider":"fixture065","model":"group/free-worker","stopReason":"error","errorMessage":"400: {\"message\":\"fixture065_model_rejected\",\"type\":\"invalid_request_error\",\"code\":\"invalid_request\"}"}`
	piEndMessages     = `"messages":[{"role":"system"},{"role":"user"},` + piFailedAssistant + `]`
)

const piFailureFrames = `
> {"id":"state","type":"get_state"}
< {"id":"state","type":"response","command":"get_state","success":true,"data":{"sessionId":"session","model":{"provider":"fixture065","id":"group/free-worker"}}}
> {"id":"prompt","type":"prompt","message":"Reply only TEST065."}
< {"id":"prompt","type":"response","command":"prompt","success":true,"data":{"disposition":"started"}}
< {"type":"agent_start"}
< {"type":"turn_start"}
< {"type":"message_end","message":{"role":"user","content":[{"type":"text","text":"Reply only TEST065."}]}}
< {"type":"message_end","message":` + piFailedAssistant + `}
< {"type":"turn_end","message":` + piFailedAssistant + `}
< {"type":"agent_end",` + piEndMessages + `}
< {"type":"agent_settled","aborted":false}`

func checkModelFailure(t *testing.T) {
	receipt := modelFailureReceipt{"session", agent.InputReceipt{
		Result: agent.InputApplied, Submission: "turn",
		Acceptance: agent.Acceptance{Sent: new(true), NativeAccepted: new(true)},
	}}
	require.True(t, receipt.applied())
	rejected := receipt
	rejected.Acceptance.NativeAccepted = new(false)
	require.False(t, rejected.applied())

	providers := []struct {
		name, frames string
		observe      func(nativeTrace, modelFailureReceipt) modelFailure
		state        agent.SessionState
	}{
		{"codex", codexFailureFrames, codexModelFailure, agent.StateUnknown},
		{"pi", piFailureFrames, piModelFailure, agent.StateIdle},
	}
	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			trace := failureTestTrace(t, p.frames)
			failure := p.observe(trace, receipt)
			require.NotZero(t, failure.end.Ordinal)
			events := failureTestEvents(t, p.name, p.state, failure)
			_, _, end := failure.projected(p.name, receipt.SessionID, events)
			require.Equal(t, "completed", end)
			t.Run("projection mutations", func(t *testing.T) {
				for name, change := range map[string]func([]agent.Event) []agent.Event{
					"wrong session": func(events []agent.Event) []agent.Event {
						events[0].SessionID = "other"
						return events
					},
					"missing running": func(events []agent.Event) []agent.Event { return events[1:] },
					"missing SDK error": func(events []agent.Event) []agent.Event {
						return []agent.Event{events[0], events[2]}
					},
					"missing SDK terminal": func(events []agent.Event) []agent.Event { return events[:2] },
					"wrong native origin": func(events []agent.Event) []agent.Event {
						events[2].Native = events[0].Native
						return events
					},
					"wrong terminal payload": func(events []agent.Event) []agent.Event {
						state := events[2].Payload.(agent.StateUpdatePayload)
						state.Error = &agent.ObservedError{Message: "different error"}
						events[2].Payload = state
						return events
					},
					"terminal before error": func(events []agent.Event) []agent.Event {
						events[1], events[2] = events[2], events[1]
						return events
					},
					"wrong projected origin": func(events []agent.Event) []agent.Event {
						events[0].Meta = nil
						return events
					},
				} {
					t.Run(name, func(t *testing.T) {
						_, _, rejectedEnd := failure.projected(p.name, receipt.SessionID, change(failureTestEvents(t, p.name, p.state, failure)))
						require.Empty(t, rejectedEnd)
					})
				}
			})
			// Pi may expand an assistant error into a native envelope and an
			// adjacent business event. The native frame is still the source.
			native := events[1]
			native.EventID = "expanded"
			native.Payload = agent.NativeEventPayload{Reason: agent.NativeEventExpanded}
			events[1].Native = nil
			_, _, end = failure.projected(p.name, receipt.SessionID, []agent.Event{events[0], native, events[1], events[2]})
			require.Equal(t, "completed", end)
		})
	}
	for _, mutation := range []struct {
		name, provider, from, to string
	}{
		{"wrong root", "codex", `"threadId":"session","turn":{"id":"turn","status":"failed"`, `"threadId":"child","turn":{"id":"turn","status":"failed"`},
		{"wrong model provider", "codex", `"modelProvider":"fixture065"`, `"modelProvider":"other"`},
		{"wrong turn", "codex", `"turnId":"turn","error"`, `"turnId":"other","error"`},
		{"retry scheduled", "codex", `"willRetry":false`, `"willRetry":true`},
		{"success", "codex", `"status":"failed"`, `"status":"completed"`},
		{"missing start", "codex", `"method":"turn/started"`, `"method":"unknown"`},
		{"missing terminal", "codex", `"method":"turn/completed"`, `"method":"unknown"`},
		{"wrong marker", "codex", failureMarker, "unrelated"},
		{"marker substring", "codex", failureMarker, "unrelated_" + failureMarker + "_temporary"},
		{"wrong error code", "codex", `\"code\":\"invalid_request\"`, `\"code\":\"other\"`},
		{"input refusal", "pi", `"disposition":"started"`, `"disposition":"handled"`},
		{"wrong session", "pi", `"sessionId":"session"`, `"sessionId":"child"`},
		{"aborted", "pi", `"aborted":false`, `"aborted":true`},
		{"missing start", "pi", `"type":"agent_start"`, `"type":"unknown"`},
		{"missing terminal", "pi", `"type":"agent_settled"`, `"type":"unknown"`},
		{"marker substring", "pi", failureMarker, "unrelated_" + failureMarker + "_temporary"},
		{"upstream unavailable", "pi", "400: ", "503: "},
		{"wrong assistant provider", "pi", `"role":"assistant","provider":"fixture065"`, `"role":"assistant","provider":"other"`},
		{"wrong assistant model", "pi", `"model":"group/free-worker"`, `"model":"other"`},
		{"empty agent end", "pi", piEndMessages, `"messages":[]`},
		{"missing failed assistant at agent end", "pi", piEndMessages, `"messages":[{"role":"system"},{"role":"user"}]`},
		{"wrong terminal assistant", "pi", piEndMessages, strings.Replace(piEndMessages, `"model":"group/free-worker"`, `"model":"other"`, 1)},
		{"duplicate failed assistant", "pi", piEndMessages, `"messages":[` + piFailedAssistant + "," + piFailedAssistant + "]"},
		{"retry recovered", "pi", `< {"type":"agent_end"`, `< {"type":"auto_retry_end","success":true}
< {"type":"agent_end"`},
		{"second successful assistant", "pi", `< {"type":"agent_end"`, `< {"type":"message_end","message":{"role":"assistant","stopReason":"stop"}}
< {"type":"agent_end"`},
	} {
		t.Run(mutation.provider+"/"+mutation.name, func(t *testing.T) {
			for _, p := range providers {
				if p.name != mutation.provider {
					continue
				}
				require.Contains(t, p.frames, mutation.from)
				trace := failureTestTrace(t, strings.ReplaceAll(p.frames, mutation.from, mutation.to))
				failure := p.observe(trace, receipt)
				require.Zero(t, failure.end.Ordinal)
			}
		})
	}
}

func failureTestTrace(t *testing.T, frames string) nativeTrace {
	t.Helper()
	var trace nativeTrace
	for index, line := range strings.Split(strings.TrimSpace(frames), "\n") {
		direction := "s2c"
		if line[0] == '>' {
			direction = "c2s"
		}
		var wire map[string]any
		require.NoError(t, json.Unmarshal([]byte(line[2:]), &wire))
		trace = append(trace, nativeRecord{index + 1, direction, wire})
	}
	return trace
}

func failureTestEvents(t *testing.T, provider string, terminal agent.SessionState, f modelFailure) []agent.Event {
	t.Helper()
	event := func(id string, frame nativeRecord, payload agent.Payload) agent.Event {
		raw, err := json.Marshal(frame.Wire)
		require.NoError(t, err)
		meta := map[string]any{"nativeType": frame.method()}
		if provider == "codex" {
			fact := codexFact{params: frame.params()}
			meta = map[string]any{"method": frame.method(), "sourceThreadId": fact.thread(), "turnId": fact.turn()}
		}
		return agent.Event{
			EventID: id, SessionID: "session", Payload: payload,
			Native: &agent.NativeEvent{AgentType: provider, Raw: raw}, Meta: map[string]any{provider: meta},
		}
	}
	return []agent.Event{
		event("started", f.start, agent.StateUpdatePayload{SessionStatus: agent.SessionStatus{State: agent.StateRunning}}),
		event("failed", f.failure, agent.SessionErrorPayload{Reason: f.reason, Message: f.message}),
		event("completed", f.end, agent.StateUpdatePayload{
			SessionStatus: agent.SessionStatus{State: terminal}, StopReason: f.stopReason, Error: &agent.ObservedError{Message: f.terminal},
		}),
	}
}
