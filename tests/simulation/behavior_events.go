package simulate

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/replay"
)

type observations struct {
	runID      string
	assertions []replay.BehaviorAssertion
}

func (o *observations) add(id, source string) {
	o.assertions = append(o.assertions, replay.BehaviorAssertion{ID: id, ExecutionID: o.runID, Observation: source})
}

func readRecords(path string, visit func(int, json.RawMessage) error) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	for index := 1; ; index++ {
		var row json.RawMessage
		err := decoder.Decode(&row)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := visit(index, row); err != nil {
			return err
		}
	}
}

type toolIdentityKey struct {
	session, id, name string
	provider          agent.ToolProvider
	kind              agent.ToolKind
}

type lifecycle struct {
	calls    map[toolIdentityKey]string
	terminal map[toolIdentityKey]string
}

func (l *lifecycle) observe(event agent.Event) {
	if event.SessionID == "" || event.EventID == "" || event.Replay != nil {
		return
	}
	switch v := event.Payload.(type) {
	case agent.ToolCallPayload:
		if v.ToolCallID == "" || v.ToolName == "" || v.Kind == "" || (v.Provider != "mcp" && !strings.HasPrefix(string(v.Provider), "mcp:")) {
			return
		}
		if l.calls == nil {
			l.calls = map[toolIdentityKey]string{}
			l.terminal = map[toolIdentityKey]string{}
		}
		key := toolIdentityKey{event.SessionID, v.ToolCallID, v.ToolName, v.Provider, v.Kind}
		l.calls[key] = event.EventID
	case agent.ToolResultPayload:
		key := toolIdentityKey{event.SessionID, v.ToolCallID, v.ToolName, v.Provider, v.Kind}
		call := l.calls[key]
		if call != "" && call != event.EventID && (v.Status == "completed" || v.Status == "failed" || v.Status == "declined") {
			l.terminal[key] = event.EventID
		}
	}
}

func agentEvents(dir string) ([]agent.Event, error) {
	var events []agent.Event
	err := readRecords(filepath.Join(dir, "deliveries.jsonl"), func(_ int, raw json.RawMessage) error {
		var header struct {
			Type  string
			Event json.RawMessage
		}
		if err := json.Unmarshal(raw, &header); err != nil {
			return err
		}
		if len(header.Event) > 0 {
			raw = header.Event
		} else if header.Type != "session.state_update" && header.Type != "session.error" && header.Type != "agent.message" && header.Type != "agent.tool_call" && header.Type != "agent.tool_result" {
			return nil
		}
		var event agent.Event
		if err := json.Unmarshal(raw, &event); err != nil {
			return err
		}
		if event.EventID != "" && event.SessionID != "" && event.Replay == nil {
			events = append(events, event)
		}
		return nil
	})
	return events, err
}

func (o *observations) observeAgent(selected replay.BehaviorSelection, dir string) error {
	events, err := agentEvents(dir)
	if err != nil {
		return err
	}
	var tools lifecycle
	var start, message, session, failed string
	for _, event := range events {
		tools.observe(event)
		switch v := event.Payload.(type) {
		case agent.StateUpdatePayload:
			if v.State == agent.StateRunning && start == "" {
				start = event.EventID
				session = event.SessionID
			}
			if v.State != agent.StateIdle || event.SessionID != session || start == "" {
				continue
			}
			if selected.Case == "session.interrupt-after-progress" && (v.Error != nil || failed != "") && v.StopReason != "cancelled" && v.StopReason != "interrupted" {
				o.add("execution-failure", "sdk/deliveries.jsonl#eventId="+event.EventID)
				return nil
			}
			if selected.Case == "session.resume-with-context" && message != "" && v.Error == nil && failed == "" {
				o.add("execution-start", "sdk/deliveries.jsonl#eventId="+start)
				o.add("agent-message", "sdk/deliveries.jsonl#eventId="+message)
				o.add("execution-end", "sdk/deliveries.jsonl#eventId="+event.EventID)
				return nil
			}
			start, message, failed = "", "", ""
		case agent.SessionErrorPayload:
			if event.SessionID == session && v.Message != "" {
				failed = event.EventID
			}
		case agent.AgentMessage:
			if event.SessionID == session && strings.TrimSpace(behaviorText(v.Content)) == "marble-river-617" {
				message = event.EventID
			}
		}
	}
	if selected.Case == "tools.call-external-mcp" {
		for key, end := range tools.terminal {
			if key.name != "replay_token" && key.name != "call_mcp_tool" && !strings.HasSuffix(key.name, "__replay_token") {
				continue
			}
			o.add("native-lifecycle", fmt.Sprintf("sdk/deliveries.jsonl#session=%s&toolCallId=%s&events=%s,%s", key.session, key.id, tools.calls[key], end))
			break
		}
	}
	return nil
}

func (o *observations) resumeConfiguration(s replay.BehaviorSelection, dir string, run runResult) error {
	var runtime struct{ ProtocolCwd string }
	var plan struct {
		Project, Model string
		Args           []string
		Scenario       struct{ Parameters struct{ Effort string } }
	}
	if err := readJSON(filepath.Join(dir, "runtime.json"), &runtime); err != nil {
		return err
	}
	if err := readJSON(filepath.Join(dir, "plan.json"), &plan); err != nil {
		return err
	}
	if !run.Replay.passed(run.RunID) || !businessPassed(run.Business) {
		return nil
	}
	o.add("headless-start", "sdk/raw/raw.jsonl#main; sdk/remote-probe/raw/raw.jsonl")
	if !filepath.IsAbs(runtime.ProtocolCwd) || !filepath.IsAbs(plan.Project) {
		return nil
	}
	if s.Provider == "pi" {
		o.add("absolute-cwd", "sdk/runtime.json#protocolCwd")
		return nil
	}
	model, effort := plan.Model != "", plan.Scenario.Parameters.Effort != ""
	var session string
	for i, path := range []string{"", "remote-probe"} {
		records, err := readClaudeBehaviorJSONLines[nativeRecord](filepath.Join(dir, path, "raw", "raw.jsonl"))
		if err != nil {
			return err
		}
		t := nativeTrace(records)
		var id string
		switch s.Provider {
		case "codex":
			req := t.find([]string{"thread/start", "thread/resume"}[i], 0)
			p := req.params()
			id = codexString(codexObject(t.reply(req).response()["thread"])["id"])
			if p["cwd"] != plan.Project || i == 1 && p["threadId"] != session {
				return nil
			}
			model = model && p["model"] == plan.Model
			effort = effort && codexObject(p["config"])["model_reasoning_effort"] == plan.Scenario.Parameters.Effort
		case "antigravity":
			req := t.find([]string{"session/new", "session/resume"}[i], 0)
			if req.params()["cwd"] != plan.Project || t.reply(req).Ordinal == 0 {
				return nil
			}
			id = codexString(t.reply(req).response()["sessionId"])
			if i == 1 {
				id = codexString(req.params()["sessionId"])
			}
			settings := map[string]string{}
			for _, r := range t {
				if r.method() == "session/set_config_option" && r.params()["sessionId"] == id && t.reply(r).Ordinal != 0 {
					settings[codexString(r.params()["configId"])] = codexString(r.params()["value"])
				}
			}
			model = model && settings["model"] == plan.Model
			effort = effort && settings["thought_level"] == plan.Scenario.Parameters.Effort
		case "claude":
			for _, r := range t {
				if r.Wire["subtype"] != "init" {
					continue
				}
				if !filepath.IsAbs(codexString(r.Wire["cwd"])) {
					return nil
				}
				id = codexString(r.Wire["session_id"])
				model = model && r.Wire["model"] == plan.Model && optionMatches(plan.Args, "--model", plan.Model)
				effort = effort && optionMatches(plan.Args, "--effort", plan.Scenario.Parameters.Effort)
				break
			}
		}
		if id == "" || i == 1 && id != session {
			return nil
		}
		session = id
	}
	source := "sdk/raw/raw.jsonl; sdk/remote-probe/raw/raw.jsonl#session=" + session
	o.add("absolute-cwd", source)
	if model {
		o.add("resume-model", source)
	}
	if effort {
		o.add("resume-effort", source)
	}
	return nil
}

func optionMatches(args []string, key, value string) bool {
	for i, arg := range args {
		if arg == key && i+1 < len(args) {
			return args[i+1] == value
		}
	}
	return false
}
