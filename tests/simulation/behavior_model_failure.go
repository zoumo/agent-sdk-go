package simulate

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/replay"
)

const (
	failurePrompt   = "Reply only TEST065."
	failureMarker   = "fixture065_model_rejected"
	failureModel    = "group/free-worker"
	failureProvider = "fixture065"
)

type modelFailureError struct {
	Message string
	Type    string
	Code    string
}

func (e modelFailureError) matchesFixture() bool {
	return e.Message == failureMarker && e.Type == "invalid_request_error" && e.Code == "invalid_request"
}

type modelFailureReceipt struct {
	SessionID string
	agent.InputReceipt
}

type modelFailure struct {
	start, failure, end nativeRecord
	reason, stopReason  string
	message, terminal   string
}

func observeModelFailure(selected replay.BehaviorSelection, run runResult) ([]replay.BehaviorAssertion, error) {
	const assertion = "execution-failure"
	if selected.Assertions[assertion] == "" || !businessPassed(run.Business) || !run.Replay.passed(run.RunID) {
		return nil, nil
	}
	dir := filepath.Join(run.Output, "sdk")
	var plan struct {
		CaseID, DriverProfile string
		Prompts               []string
	}
	if err := readJSON(filepath.Join(dir, "plan.json"), &plan); err != nil {
		return nil, err
	}
	if plan.CaseID != "SDK-CASE-065" || plan.DriverProfile != assertion || len(plan.Prompts) != 1 || plan.Prompts[0] != failurePrompt {
		return nil, nil
	}
	var receipt modelFailureReceipt
	var events []agent.Event
	err := readRecords(filepath.Join(dir, "deliveries.jsonl"), func(index int, raw json.RawMessage) error {
		if index == 1 {
			return json.Unmarshal(raw, &receipt)
		}
		var event agent.Event
		if err := json.Unmarshal(raw, &event); err != nil {
			return err
		}
		events = append(events, event)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !receipt.applied() {
		return nil, nil
	}
	trace, err := readClaudeBehaviorJSONLines[nativeRecord](filepath.Join(dir, "raw", "raw.jsonl"))
	if err != nil {
		return nil, err
	}
	lastOrdinal := 0
	for _, frame := range trace {
		if frame.Ordinal <= lastOrdinal {
			return nil, nil
		}
		lastOrdinal = frame.Ordinal
	}
	var failure modelFailure
	switch selected.Provider {
	case "codex":
		failure = codexModelFailure(trace, receipt)
	case "pi":
		failure = piModelFailure(trace, receipt)
	}
	start, failed, end := failure.projected(selected.Provider, receipt.SessionID, events)
	if end == "" {
		return nil, nil
	}
	return []replay.BehaviorAssertion{{
		ID: assertion, ExecutionID: run.RunID,
		Observation: fmt.Sprintf("sdk/raw/raw.jsonl#ordinals=%d,%d,%d; sdk/deliveries.jsonl#submission=%s&events=%s,%s,%s",
			failure.start.Ordinal, failure.failure.Ordinal, failure.end.Ordinal, receipt.Submission, start, failed, end),
	}}, nil
}

func (r modelFailureReceipt) applied() bool {
	return r.SessionID != "" && r.Submission != "" && r.Result == agent.InputApplied &&
		r.Acceptance.Sent != nil && *r.Acceptance.Sent && r.Acceptance.NativeAccepted != nil && *r.Acceptance.NativeAccepted
}

// An expanded projection carries its raw frame on the preceding native-event
// envelope. A subsequent native envelope always replaces that association.
func (f modelFailure) projected(provider, session string, events []agent.Event) (string, string, string) {
	if f.start.Ordinal == 0 || f.failure.Ordinal <= f.start.Ordinal || f.end.Ordinal <= f.failure.Ordinal {
		return "", "", ""
	}
	var source map[string]any
	var start, failed, end string
	seen := map[string]bool{}
	for _, event := range events {
		if event.SessionID != session || event.EventID == "" || seen[event.EventID] || event.Replay != nil {
			return "", "", ""
		}
		seen[event.EventID] = true
		if event.Native != nil {
			source = nil
			if event.Native.AgentType != provider || json.Unmarshal(event.Native.Raw, &source) != nil {
				return "", "", ""
			}
		}
		if event.Type() == agent.EventSessionNativeEvent {
			continue
		}
		origin := source
		// The next projection without its own frame may only use a native
		// envelope from the current batch. Metadata is checked as well.
		if event.Native != nil {
			source = nil
		}
		switch payload := event.Payload.(type) {
		case agent.StateUpdatePayload:
			switch {
			case failureOrigin(event, provider, origin, f.start):
				if start != "" || payload.State != agent.StateRunning || payload.StopReason != "" || payload.Error != nil {
					return "", "", ""
				}
				start = event.EventID
			case payload.StopReason == f.stopReason:
				validState := payload.State == agent.StateIdle || provider == "codex" && payload.State == agent.StateUnknown
				if failed == "" || end != "" || !validState || payload.Error == nil || payload.Error.Message != f.terminal ||
					!failureOrigin(event, provider, origin, f.end) {
					return "", "", ""
				}
				end = event.EventID
			case start != "" && payload.StopReason != "" && payload.StopReason != "systemError",
				payload.Error != nil, end != "" && payload.State == agent.StateRunning:
				return "", "", ""
			}
		case agent.SessionErrorPayload:
			if start == "" || failed != "" || payload.Reason != f.reason || payload.Message != f.message ||
				!failureOrigin(event, provider, origin, f.failure) {
				return "", "", ""
			}
			failed = event.EventID
		case agent.InteractionRequestedPayload:
			return "", "", ""
		}
	}
	return start, failed, end
}

func failureOrigin(event agent.Event, provider string, raw map[string]any, frame nativeRecord) bool {
	if !reflect.DeepEqual(raw, frame.Wire) {
		return false
	}
	meta := codexObject(event.Meta[provider])
	if provider == "pi" {
		return meta["nativeType"] == frame.method()
	}
	fact := codexFact{params: frame.params()}
	return meta["method"] == frame.method() && meta["sourceThreadId"] == fact.thread() && meta["turnId"] == fact.turn() &&
		meta["parentThreadId"] == nil
}

func codexModelFailure(trace nativeTrace, receipt modelFailureReceipt) modelFailure {
	open := trace.find("thread/start", 0)
	opened := trace.reply(open)
	config := opened.response()
	if open.Direction != "c2s" || open.params()["model"] != failureModel ||
		config["model"] != failureModel || config["modelProvider"] != failureProvider ||
		codexObject(config["thread"])["id"] != receipt.SessionID {
		return modelFailure{}
	}
	f := modelFailure{reason: "native_error", stopReason: "failed"}
	var input, accepted, user int
	for _, frame := range trace {
		p := frame.params()
		turn := codexObject(p["turn"])
		if frame.Direction == "c2s" {
			switch frame.method() {
			case "turn/start":
				req := codexFact{params: p}
				result := trace.reply(frame)
				if input != 0 || frame.Ordinal <= opened.Ordinal || req.thread() != receipt.SessionID ||
					req.inputText() != failurePrompt || codexObject(result.response()["turn"])["id"] != receipt.Submission {
					return modelFailure{}
				}
				input, accepted = frame.Ordinal, result.Ordinal
			case "turn/interrupt", "turn/steer", "thread/resume":
				return modelFailure{}
			}
			continue
		}
		fact := codexFact{params: p}
		sameTurn := frame.Direction == "s2c" && fact.sameTurn(receipt.SessionID, receipt.Submission)
		rootTurn := codexString(turn["rootTurnId"])
		switch frame.method() {
		case "turn/started":
			if !sameTurn || (rootTurn != "" && rootTurn != receipt.Submission) ||
				input == 0 || frame.Ordinal <= input || f.start.Ordinal != 0 || turn["status"] != "inProgress" || turn["error"] != nil {
				return modelFailure{}
			}
			f.start = frame
		case "item/completed":
			item := fact.item()
			if item["type"] == "userMessage" {
				content := codexArray(item["content"])
				if !sameTurn || f.start.Ordinal == 0 || f.failure.Ordinal != 0 || user != 0 ||
					len(content) != 1 || codexObject(content[0])["text"] != failurePrompt {
					return modelFailure{}
				}
				user = frame.Ordinal
			}
		case "error":
			message := codexString(codexObject(p["error"])["message"])
			var response struct{ Error modelFailureError }
			if !sameTurn || user == 0 || f.failure.Ordinal != 0 || p["willRetry"] != false ||
				json.Unmarshal([]byte(message), &response) != nil || !response.Error.matchesFixture() {
				return modelFailure{}
			}
			f.failure, f.message = frame, message
		case "turn/completed":
			message := codexString(codexObject(turn["error"])["message"])
			if !sameTurn || (rootTurn != "" && rootTurn != receipt.Submission) || f.failure.Ordinal == 0 ||
				f.end.Ordinal != 0 || turn["status"] != "failed" || message != f.message {
				return modelFailure{}
			}
			f.end, f.terminal = frame, message
		}
	}
	if accepted == 0 || accepted >= f.end.Ordinal {
		return modelFailure{}
	}
	return f
}

func piModelFailure(trace nativeTrace, receipt modelFailureReceipt) modelFailure {
	state := trace.find("get_state", 0)
	session := piFailureReply(trace, state)
	data := codexObject(session.Wire["data"])
	model := codexObject(data["model"])
	if state.Direction != "c2s" || data["sessionId"] != receipt.SessionID ||
		model["provider"] != failureProvider || model["id"] != failureModel {
		return modelFailure{}
	}
	f := modelFailure{reason: "assistant_error", stopReason: "error"}
	var prompt, accepted, turn, user, turnEnd, agentEnd int
	for _, frame := range trace {
		if frame.Direction == "c2s" {
			switch frame.method() {
			case "prompt":
				reply := piFailureReply(trace, frame)
				if prompt != 0 || frame.Ordinal <= session.Ordinal || frame.Wire["message"] != failurePrompt ||
					codexObject(reply.Wire["data"])["disposition"] != "started" {
					return modelFailure{}
				}
				prompt, accepted = frame.Ordinal, reply.Ordinal
			case "abort", "steer", "follow_up", "new_session", "switch_session":
				return modelFailure{}
			}
			continue
		}
		if frame.Direction != "s2c" {
			return modelFailure{}
		}
		message := codexObject(frame.Wire["message"])
		switch frame.method() {
		case "agent_start":
			if prompt == 0 || f.start.Ordinal != 0 {
				return modelFailure{}
			}
			f.start = frame
		case "turn_start":
			if f.start.Ordinal == 0 || turn != 0 {
				return modelFailure{}
			}
			turn = frame.Ordinal
		case "message_end":
			switch message["role"] {
			case "user":
				if turn == 0 || user != 0 || !piFailurePrompt(message["content"]) {
					return modelFailure{}
				}
				user = frame.Ordinal
			case "assistant":
				if user == 0 || f.failure.Ordinal != 0 || !piFailureMessage(message) {
					return modelFailure{}
				}
				f.failure, f.message = frame, codexString(message["errorMessage"])
			}
		case "turn_end":
			if f.failure.Ordinal == 0 || turnEnd != 0 || !piFailureMessage(message) || message["errorMessage"] != f.message {
				return modelFailure{}
			}
			turnEnd = frame.Ordinal
		case "agent_end":
			if turnEnd == 0 || agentEnd != 0 {
				return modelFailure{}
			}
			var assistantFound bool
			for _, item := range codexArray(frame.Wire["messages"]) {
				msg := codexObject(item)
				if msg["role"] != "assistant" {
					continue
				}
				if assistantFound || !piFailureMessage(msg) || msg["errorMessage"] != f.message {
					return modelFailure{}
				}
				assistantFound = true
			}
			if !assistantFound {
				return modelFailure{}
			}
			agentEnd = frame.Ordinal
		case "agent_settled":
			if agentEnd == 0 || f.end.Ordinal != 0 || frame.Wire["aborted"] != false {
				return modelFailure{}
			}
			f.end, f.terminal = frame, f.message
		case "auto_retry_start", "auto_retry_end":
			return modelFailure{}
		}
	}
	if accepted == 0 || accepted >= f.end.Ordinal {
		return modelFailure{}
	}
	return f
}

func piFailureReply(trace nativeTrace, req nativeRecord) nativeRecord {
	for _, frame := range trace {
		if id := codexString(req.Wire["id"]); id != "" && frame.Ordinal > req.Ordinal && frame.Direction == "s2c" &&
			frame.method() == "response" && frame.Wire["id"] == id && frame.Wire["command"] == req.method() &&
			frame.Wire["success"] == true {
			return frame
		}
	}
	return nativeRecord{}
}

func piFailurePrompt(content any) bool {
	if text, ok := content.(string); ok {
		return text == failurePrompt
	}
	blocks := codexArray(content)
	return len(blocks) == 1 && codexObject(blocks[0])["type"] == "text" && codexObject(blocks[0])["text"] == failurePrompt
}

func piFailureMessage(message map[string]any) bool {
	if message["role"] != "assistant" || message["stopReason"] != "error" ||
		message["provider"] != failureProvider || message["model"] != failureModel {
		return false
	}
	// Pi's Chat Completions adapter reports the HTTP status followed by the
	// contents of the error object. Match both parts against the fixture.
	body, ok := strings.CutPrefix(codexString(message["errorMessage"]), "400: ")
	var response modelFailureError
	return ok && json.Unmarshal([]byte(body), &response) == nil && response.matchesFixture()
}
