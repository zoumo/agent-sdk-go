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
	terminal map[toolIdentityKey]agent.Event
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
			l.terminal = map[toolIdentityKey]agent.Event{}
		}
		key := toolIdentityKey{event.SessionID, v.ToolCallID, v.ToolName, v.Provider, v.Kind}
		l.calls[key] = event.EventID
	case agent.ToolResultPayload:
		key := toolIdentityKey{event.SessionID, v.ToolCallID, v.ToolName, v.Provider, v.Kind}
		call := l.calls[key]
		if call != "" && call != event.EventID && (v.Status == "completed" || v.Status == "failed" || v.Status == "declined") {
			l.terminal[key] = event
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

func (o *observations) observeAgent(selected replay.BehaviorSelection, dir, expectedSession string) error {
	events, err := agentEvents(dir)
	if err != nil {
		return err
	}
	var tools lifecycle
	var start, message, session, failed string
	for _, event := range events {
		if expectedSession != "" && event.SessionID != expectedSession {
			continue
		}
		tools.observe(event)
		switch v := event.Payload.(type) {
		case agent.StateUpdatePayload:
			if v.State == agent.StateRunning && start == "" {
				start = event.EventID
				session = event.SessionID
			}
			if v.State != agent.StateIdle || event.SessionID != session || (start == "" && message == "") {
				continue
			}
			if selected.Case == "session.resume-with-context" && message != "" && v.Error == nil && failed == "" && (v.StopReason == "" || v.StopReason == "end_turn" || v.StopReason == "completed" || v.StopReason == "stop") {
				if start != "" {
					o.add("execution-start", "sdk/deliveries.jsonl#eventId="+start)
				}
				o.add("agent-message", "sdk/deliveries.jsonl#eventId="+message)
				o.add("execution-end", "sdk/deliveries.jsonl#eventId="+event.EventID)
				return nil
			}
			start, message, failed, session = "", "", "", ""
		case agent.SessionErrorPayload:
			if event.SessionID == session && v.Message != "" {
				failed = event.EventID
			}
		case agent.AgentMessage:
			if session == "" && selected.Provider == "antigravity" {
				session = event.SessionID
			}
			if event.SessionID == session && strings.TrimSpace(behaviorText(v.Content)) == "marble-river-617" {
				message = event.EventID
			}
		}
	}
	if selected.Case == "tools.call-external-mcp" {
		records, err := readClaudeBehaviorJSONLines[nativeRecord](filepath.Join(dir, "raw", "raw.jsonl"))
		if err != nil {
			return err
		}
		for key, end := range tools.terminal {
			start, terminal := nativeTrace(records).toolPair(selected.Provider, key, end.Payload.(agent.ToolResultPayload).Status)
			if terminal.Ordinal == 0 {
				continue
			}
			o.add("native-lifecycle", fmt.Sprintf("sdk/deliveries.jsonl#session=%s&toolCallId=%s&events=%s,%s; sdk/raw/raw.jsonl#ordinals=%d,%d", key.session, key.id, tools.calls[key], end.EventID, start.Ordinal, terminal.Ordinal))
			break
		}
	}
	return nil
}

func (o *observations) resumeConfiguration(s replay.BehaviorSelection, dir string, run runResult) error {
	var runtime struct{ ProtocolCwd string }
	var plan struct {
		Project, Model, ReasoningEffort string
		Args                            []string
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
	o.add("headless-start", "sdk/raw/raw.jsonl#main")
	if !filepath.IsAbs(runtime.ProtocolCwd) || !filepath.IsAbs(plan.Project) {
		return nil
	}
	model, effort := plan.Model != "", false
	var session string
	probe := "remote-probe"
	source := "sdk/raw/raw.jsonl"
	if s.Provider == "codex" {
		probe = ""
	} else {
		source += "; sdk/remote-probe/raw/raw.jsonl"
	}
	for i, path := range []string{"", probe} {
		records, err := readClaudeBehaviorJSONLines[nativeRecord](filepath.Join(dir, path, "raw", "raw.jsonl"))
		if err != nil {
			return err
		}
		t := nativeTrace(records)
		var id string
		switch s.Provider {
		case "pi":
			// piPeerOutput validates the explicit command line on each connection.
			// Independently require the native state before the first prompt.
			for _, r := range t {
				if r.method() == "prompt" {
					break
				}
				data := codexObject(r.Wire["data"])
				if r.method() != "response" || r.Wire["command"] != "get_state" || r.Wire["success"] != true {
					continue
				}
				id = codexString(data["sessionId"])
				current := codexObject(data["model"])
				model = model && codexString(current["provider"])+"/"+codexString(current["id"]) == plan.Model
				if i == 1 {
					applied := codexString(data["thinkingLevel"])
					effort = exactLaunchArg(plan.Args, "--thinking", applied)
				}
				break
			}
		case "codex":
			req := t.find([]string{"thread/start", "thread/resume"}[i], 0)
			p := req.params()
			id = codexString(codexObject(t.reply(req).response()["thread"])["id"])
			if p["cwd"] != plan.Project || t.reply(req).response()["cwd"] != plan.Project || i == 1 && p["threadId"] != session {
				return nil
			}
			model = model && p["model"] == plan.Model && t.reply(req).response()["model"] == plan.Model
			if i == 1 {
				first := t.find("turn/start", req.Ordinal)
				requested := codexString(codexObject(p["config"])["model_reasoning_effort"])
				effort = requested != "" && t.reply(req).response()["reasoningEffort"] == requested && t.reply(req).Ordinal < first.Ordinal && first.params()["threadId"] == id
			}
		case "antigravity":
			req := t.find([]string{"session/new", "session/resume"}[i], 0)
			opened := t.reply(req)
			if req.Direction != "c2s" || req.params()["cwd"] != plan.Project || opened.Ordinal == 0 {
				return nil
			}
			id = codexString(opened.response()["sessionId"])
			if i == 1 {
				id = codexString(req.params()["sessionId"])
			}
			appliedModel, appliedEffort, configErr := t.antigravityResumeConfig(id, plan.Model, plan.ReasoningEffort, opened.Ordinal)
			model = model && appliedModel
			if i == 1 {
				if configErr != nil {
					return configErr
				}
				effort = appliedEffort
			}
		case "claude":
			for _, r := range t {
				if r.Wire["subtype"] != "init" {
					continue
				}
				if !filepath.IsAbs(codexString(r.Wire["cwd"])) {
					return nil
				}
				id = codexString(r.Wire["session_id"])
				model = model && r.Wire["model"] == plan.Model && exactLaunchArg(plan.Args, "--model", plan.Model)
				if i == 1 {
					settings := t.reply(t.find("get_settings", 0))
					applied := codexObject(settings.response()["applied"])
					effort = settings.Ordinal > 0 && settings.Ordinal < t.find("user", 0).Ordinal && applied["model"] == plan.Model && exactLaunchArg(plan.Args, "--effort", codexString(applied["effort"]))
				}
				break
			}
		}
		if id == "" || i == 1 && id != session {
			return nil
		}
		session = id
	}
	source += "#session=" + session
	o.add("absolute-cwd", source)
	if model {
		o.add("resume-model", source)
	}
	if effort {
		o.add("resume-effort", source)
	}
	return o.observeAgent(s, dir, session)
}

// On 044, the probe explicitly sets the model and then the resume effort.
// Require the matching config replies before the prompt on that connection.
// An absent effort observation can fall under the legacy-material waiver only
// when the plan did not request one and the connection made no effort attempt.
// Every attempted or requested effort path that cannot prove its exact native
// application is an observation error, never an absent assertion.
func (t nativeTrace) antigravityResumeConfig(session, model, effort string, opened int) (bool, bool, error) {
	prompt := t.find("session/prompt", opened)
	if session == "" || model == "" || prompt.Direction != "c2s" || prompt.params()["sessionId"] != session {
		return false, false, nil
	}
	modelApplied := 0
	lastModelConfig := 0
	lastEffort := nativeRecord{}
	modelBeforeEffort := 0
	for _, req := range t {
		params := req.params()
		if req.Ordinal <= opened || req.Ordinal >= prompt.Ordinal || req.Direction != "c2s" ||
			req.method() != "session/set_config_option" || params["sessionId"] != session {
			continue
		}
		reply := t.reply(req)
		switch params["configId"] {
		case "model":
			lastModelConfig = req.Ordinal
			modelApplied = 0
			options := codexArray(reply.response()["configOptions"])
			if reply.Direction == "s2c" && reply.Ordinal < prompt.Ordinal && params["value"] == model &&
				antigravityConfigValue(options, "model") == model {
				modelApplied = reply.Ordinal
			}
		case "thought_level":
			lastEffort = req
			modelBeforeEffort = modelApplied
		}
	}
	if lastEffort.Ordinal == 0 {
		if effort != "" {
			return modelApplied != 0, false, errors.New("declared resume effort has no native configuration request")
		}
		return modelApplied != 0, false, nil
	}
	if effort == "" {
		return modelApplied != 0, false, errors.New("native thought_level request is absent from the plan")
	}
	if modelBeforeEffort == 0 || modelBeforeEffort >= lastEffort.Ordinal || lastModelConfig > lastEffort.Ordinal {
		return false, false, errors.New("resume effort request is not ordered after the accepted model configuration")
	}
	if lastEffort.params()["value"] != effort {
		return false, false, errors.New("resume effort request differs from the plan")
	}
	reply := t.reply(lastEffort)
	if reply.Ordinal == 0 || reply.Direction != "s2c" || reply.Ordinal >= prompt.Ordinal {
		return false, false, errors.New("resume effort request has no successful native reply before the prompt")
	}
	options := codexArray(reply.response()["configOptions"])
	if antigravityConfigValue(options, "model") != model || antigravityConfigValue(options, "thought_level") != effort {
		return false, false, errors.New("native resume effort reply differs from the plan")
	}
	return modelApplied != 0, true, nil
}

func antigravityConfigValue(options []any, id string) string {
	for _, entry := range options {
		value := codexObject(entry)
		if value["id"] == id {
			return codexString(value["currentValue"])
		}
	}
	return ""
}

// Match both SDK events against native frames. An SDK-only terminal after
// transport loss cannot complete the pair.
func (t nativeTrace) toolPair(provider string, key toolIdentityKey, status string) (nativeRecord, nativeRecord) {
	var start nativeRecord
	var piSession string
	for _, r := range t {
		if r.Direction != "s2c" {
			continue
		}
		p := r.params()
		var begin bool
		var end string
		switch provider {
		case "pi":
			if id := codexString(codexObject(r.Wire["data"])["sessionId"]); id != "" {
				piSession = id
			}
			if piSession != key.session || r.Wire["toolCallId"] != key.id || r.Wire["toolName"] != key.name || key.name != "mcp__fixture__replay_token" {
				continue
			}
			begin = r.method() == "tool_execution_start"
			if r.method() == "tool_execution_end" {
				end = toolEndStatus(r.Wire["isError"])
			}
		case "claude":
			if r.Wire["session_id"] != key.session {
				continue
			}
			for _, block := range codexArray(codexObject(r.Wire["message"])["content"]) {
				v := codexObject(block)
				if r.method() == "assistant" && v["type"] == "tool_use" && v["id"] == key.id && v["name"] == "mcp__fixture__replay_token" && (key.name == v["name"] || key.name == "replay_token") {
					begin = true
				}
				if r.method() == "user" && v["type"] == "tool_result" && v["tool_use_id"] == key.id {
					end = toolEndStatus(v["is_error"])
				}
			}
		case "codex":
			item := codexObject(p["item"])
			if p["threadId"] != key.session || item["type"] != "mcpToolCall" || item["id"] != key.id || item["tool"] != key.name || key.name != "replay_token" || "mcp:"+codexString(item["server"]) != string(key.provider) {
				continue
			}
			begin = r.method() == "item/started" && item["status"] == "inProgress"
			if r.method() == "item/completed" && p["turnId"] == start.params()["turnId"] && codexString(p["turnId"]) != "" {
				end = codexString(item["status"])
			}
		case "antigravity":
			update := codexObject(p["update"])
			if p["sessionId"] != key.session || update["toolCallId"] != key.id || (key.name != "mcp_fixture_replay_token" && key.name != "call_mcp_tool") {
				continue
			}
			begin = update["sessionUpdate"] == "tool_call" && strings.Contains(codexString(update["title"]), "replay_token")
			if update["sessionUpdate"] == "tool_call_update" {
				end = codexString(update["status"])
			}
		}
		if begin {
			start = r
		}
		if start.Ordinal > 0 && r.Ordinal > start.Ordinal && end == status {
			return start, r
		}
	}
	return nativeRecord{}, nativeRecord{}
}

func toolEndStatus(isError any) string {
	if isError == true {
		return "failed"
	}
	return "completed"
}
