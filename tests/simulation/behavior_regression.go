package simulate

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"

	"github.com/zoumo/agent-sdk-go/replay"
)

// Each index points into the immutable stream consumed by this SDK execution.
// Keep both halves of a control exchange. A sibling sharing the recording must
// still establish its own decision and terminal result.
type nativeRecord struct {
	Ordinal   int
	Direction string
	Wire      map[string]any
}

func (r nativeRecord) method() string {
	if method := codexString(r.Wire["method"]); method != "" {
		return method
	}
	if request := codexObject(r.Wire["request"]); request != nil {
		return codexString(request["subtype"])
	}
	return codexString(r.Wire["type"])
}

func (r nativeRecord) params() map[string]any {
	if request := codexObject(r.Wire["request"]); request != nil {
		return request
	}
	return codexObject(r.Wire["params"])
}

func (r nativeRecord) response() map[string]any {
	if reply := codexObject(r.Wire["response"]); reply != nil {
		return codexObject(reply["response"])
	}
	return codexObject(r.Wire["result"])
}

type nativeTrace []nativeRecord

func (t nativeTrace) find(method string, after int) nativeRecord {
	for _, r := range t {
		if r.Ordinal > after && r.method() == method {
			return r
		}
	}
	return nativeRecord{}
}

func (t nativeTrace) reply(req nativeRecord) nativeRecord {
	for _, r := range t {
		if r.Ordinal <= req.Ordinal || r.Direction == req.Direction || r.Wire["error"] != nil {
			continue
		}
		if id := req.Wire["id"]; id != nil && r.Wire["id"] == id && r.Wire["result"] != nil {
			return r
		}
		if id := req.Wire["request_id"]; id != nil {
			resp := codexObject(r.Wire["response"])
			if resp["request_id"] == id && resp["subtype"] == "success" {
				return r
			}
		}
	}
	return nativeRecord{}
}

func (o *observations) frames(id string, records ...nativeRecord) {
	var positions []string
	for _, r := range records {
		if r.Ordinal == 0 {
			return
		}
		positions = append(positions, strconv.Itoa(r.Ordinal))
	}
	o.add(id, "sdk/raw/raw.jsonl#ordinals="+strings.Join(positions, ","))
}

func (t nativeTrace) terminal(after int) (nativeRecord, string) {
	var answer, session, thread, turn string
	for _, r := range t {
		if r.Wire["subtype"] == "init" {
			session = codexString(r.Wire["session_id"])
		}
		if r.Ordinal <= after && r.method() == "turn/started" {
			thread = codexString(r.params()["threadId"])
			turn = codexString(codexObject(r.params()["turn"])["id"])
		}
		if r.Ordinal == after && r.params()["threadId"] != nil {
			thread = codexString(r.params()["threadId"])
			if id := codexString(r.params()["turnId"]); id != "" {
				turn = id
			}
			if r.method() == "turn/start" {
				turn = codexString(codexObject(t.reply(r).response()["turn"])["id"])
			}
		}

		if r.Ordinal <= after {
			continue
		}
		switch r.method() {
		case "item/completed":
			item := codexObject(r.params()["item"])
			if item["type"] == "agentMessage" && r.params()["turnId"] == turn && r.params()["threadId"] == thread {
				answer = codexString(item["text"])
			}
		case "turn/completed":
			completed := codexObject(r.params()["turn"])
			if completed["status"] == "completed" && r.params()["threadId"] == thread && completed["id"] == turn && turn != "" {
				return r, answer
			}
		case "result":
			if r.Direction == "s2c" && session != "" && r.Wire["is_error"] == false && r.Wire["num_turns"] != float64(0) && r.Wire["session_id"] == session {
				return r, codexString(r.Wire["result"])
			}
		}
	}
	return nativeRecord{}, ""
}

func decodeAttachment(encoded string) ([]byte, bool) {
	data, err := base64.StdEncoding.DecodeString(encoded)
	return data, err == nil && len(data) > 0
}

func (o *observations) regression(selected replay.BehaviorSelection, run runResult) error {
	dir := filepath.Join(run.Output, "sdk")
	frames, err := readClaudeBehaviorJSONLines[nativeRecord](filepath.Join(dir, "raw", "raw.jsonl"))
	if err != nil {
		return err
	}
	trace := nativeTrace(frames)
	claude := selected.Provider == "claude"
	input := trace.find("turn/start", 0)
	if claude {
		for _, r := range trace {
			if r.method() == "user" && r.Direction == "c2s" && r.Wire["parent_tool_use_id"] == nil {
				input = r
				break
			}
		}
	}
	terminal, answer := trace.terminal(input.Ordinal)
	switch selected.Case {
	case "conversation.read-attachment", "conversation.follow-mixed-input":
		blocks := codexArray(input.params()["input"])
		if claude {
			blocks = codexArray(codexObject(input.Wire["message"])["content"])
		}
		if len(blocks) < 2 || codexObject(blocks[0])["type"] != "text" || codexObject(blocks[1])["type"] != "image" {
			break
		}
		if input.Direction != "c2s" || codexString(codexObject(blocks[0])["text"]) == "" {
			break
		}
		image := codexObject(blocks[1])
		encoded, ok := strings.CutPrefix(codexString(image["url"]), "data:image/png;base64,")
		if claude {
			source := codexObject(image["source"])
			encoded = codexString(source["data"])
			ok = source["type"] == "base64" && source["media_type"] == "image/png"
		}
		data, valid := decodeAttachment(encoded)
		if !ok || !valid {
			break
		}
		mixed := selected.Case == "conversation.follow-mixed-input"
		if mixed {
			if len(blocks) != 3 || codexObject(blocks[2])["type"] != "text" || codexString(codexObject(blocks[2])["text"]) == "" {
				break
			}
			o.frames("blocks", input)
		} else if len(blocks) == 2 {
			o.frames("native-content", input)
		} else {
			break
		}
		// The original blue PNG is identical across both captures.
		if fmt.Sprintf("%x", sha256.Sum256(data)) != "1a437fcc10528d50d82eab290a588c5cc0d94255e0da66bfd842f0e82d23122b" || !strings.EqualFold(strings.TrimSpace(answer), "blue") {
			break
		}
		if !mixed {
			o.frames("content-result", input, terminal)
			break
		}
		o.frames("attachment-results", input, terminal)
		if codexObject(blocks[0])["text"] == "Reply with only the dominant color name of the supplied image. Do not use tools." && codexObject(blocks[2])["text"] == "This final text block belongs to the same mixed input." {
			o.frames("text-instruction", input, terminal)
		}
	case "decision.answer-question", "decision.answer-multiple-questions":
		trace.questions(o, selected, claude)
	case "decision.grant-extra-permissions", "decision.deny-extra-permissions":
		trace.permissions(o, selected)
	case "decision.accept-elicitation", "decision.decline-elicitation", "decision.cancel-elicitation":
		trace.elicitation(o, selected, claude)
	case "decision.approve-mcp-tool":
		req := trace.find("mcpServer/elicitation/request", 0)
		reply := trace.reply(req)
		thread := codexString(req.params()["threadId"])
		meta := codexObject(req.params()["_meta"])
		if meta["codex_approval_kind"] != "mcp_tool_call" || meta["tool_name"] != "token" || thread == "" || req.params()["serverName"] != "approval_fixture" || (thread == input.params()["threadId"]) != (selected.Variant == "root") {
			break
		}
		o.frames("origin", input, req)
		if reply.response()["action"] == "accept" {
			o.frames("answer", req, reply)
			for _, r := range trace {
				if r.Ordinal <= reply.Ordinal || r.method() != "item/completed" || r.params()["threadId"] != thread || r.params()["turnId"] != req.params()["turnId"] {
					continue
				}
				item := codexObject(r.params()["item"])
				if item["type"] == "mcpToolCall" && item["server"] == "approval_fixture" && item["tool"] == "token" && item["status"] == "completed" {
					var start nativeRecord
					for _, candidate := range trace {
						other := codexObject(candidate.params()["item"])
						if candidate.Ordinal < r.Ordinal && candidate.method() == "item/started" && candidate.params()["threadId"] == thread && candidate.params()["turnId"] == req.params()["turnId"] && other["id"] == item["id"] && other["tool"] == "token" && other["server"] == "approval_fixture" {
							start = candidate
						}
					}
					end, _ := trace.terminal(r.Ordinal)
					o.frames("result", req, reply, start, r, end)
					break
				}
			}
		}
	case "tools.answer-application-tool":
		for _, req := range trace {
			if req.method() != "item/tool/call" && req.method() != "mcp_message" {
				continue
			}
			params := req.params()
			if claude {
				msg := codexObject(params["message"])
				if msg["method"] != "tools/call" {
					continue
				}
				params = codexObject(msg["params"])
			}
			if (params["tool"] != "fixture_read" && params["name"] != "fixture_read") || codexObject(params["arguments"])["path"] != "numbers.txt" {
				continue
			}
			reply := trace.reply(req)
			o.frames("native-request", req)
			content := codexArray(reply.response()["contentItems"])
			want := "17\n25\n"
			if claude {
				mcp := codexObject(reply.response()["mcp_response"])
				if mcp["id"] != codexObject(req.params()["message"])["id"] {
					break
				}
				content = codexArray(codexObject(mcp["result"])["content"])
				want = "7\n11\n"
			} else if reply.response()["success"] != true {
				break
			}
			if len(content) == 1 && codexObject(content[0])["text"] == want {
				o.frames("answer", req, reply)
				numbers := strings.Fields(want)
				if terminal.Ordinal > reply.Ordinal && strings.Contains(answer, numbers[0]) && strings.Contains(answer, numbers[1]) {
					o.frames("outcome", req, reply, terminal)
				}
			}
			break
		}
	case "decision.hold-approval":
		trace.heldApproval(o, claude)
	case "config.request-model-during-execution", "config.select-thinking-display", "config.select-thinking-mode":
		return trace.configuration(o, selected, dir, input, terminal)
	case "conversation.inject-context-while-idle", "conversation.inject-context-during-execution":
		var plan struct {
			Scenario struct{ Parameters struct{ ContextValue string } }
		}
		if err := readJSON(filepath.Join(dir, "plan.json"), &plan); err != nil {
			return err
		}
		code := plan.Scenario.Parameters.ContextValue
		if code == "" {
			break
		}
		for _, r := range trace {
			if r.Direction != "c2s" || (r.method() != "thread/inject_items" && r.method() != "user") {
				continue
			}
			raw, err := json.Marshal(r.Wire)
			if err != nil {
				return err
			}
			if !strings.Contains(string(raw), code) {
				continue
			}
			next := trace.find(input.method(), r.Ordinal)
			if next.Ordinal == 0 || next.Direction != "c2s" || next.Ordinal <= terminal.Ordinal || input.Ordinal == 0 || terminal.Ordinal == 0 {
				continue
			}
			ack := trace.reply(r)
			if !claude && ack.Ordinal == 0 && r.params()["threadId"] == input.params()["threadId"] && r.Ordinal > input.Ordinal && r.Ordinal < terminal.Ordinal && selected.Case == "conversation.inject-context-during-execution" {
				for _, rejected := range trace {
					if rejected.Direction == "s2c" && rejected.Ordinal > r.Ordinal && rejected.Ordinal < terminal.Ordinal && r.Wire["id"] != nil && rejected.Wire["id"] == r.Wire["id"] && codexString(codexObject(rejected.Wire["error"])["message"]) != "" {
						o.frames("handling", input, r, rejected, terminal)
						return nil
					}
				}
			}
			query, err := json.Marshal(next.Wire)
			if err != nil {
				return err
			}
			if strings.Contains(string(query), code) {
				continue
			}
			if claude {
				if r.Wire["shouldQuery"] != false || next.Wire["shouldQuery"] != true || r.Wire["session_id"] != input.Wire["session_id"] || next.Wire["session_id"] != r.Wire["session_id"] {
					continue
				}
			} else if ack.Ordinal == 0 || ack.Ordinal >= next.Ordinal || r.params()["threadId"] != input.params()["threadId"] || next.params()["threadId"] != r.params()["threadId"] {
				continue
			}
			if selected.Case == "conversation.inject-context-while-idle" {
				if terminal.Ordinal < r.Ordinal && terminal.Ordinal != 0 {
					o.frames("context-only", terminal, r, next)
				}
			} else if input.Ordinal < r.Ordinal && r.Ordinal < terminal.Ordinal {
				if claude {
					o.frames("handling", input, r, terminal)
				} else {
					o.frames("handling", input, r, ack, terminal)
				}
			}
			end, result := trace.terminal(next.Ordinal)
			if strings.TrimSpace(result) == code {
				o.frames("later-use", r, next, end)
			}
			break
		}
	case "session.disconnect-remote":
		probe, err := readClaudeBehaviorJSONLines[nativeRecord](filepath.Join(dir, "remote-probe", "raw", "raw.jsonl"))
		if err != nil {
			return err
		}
		if run.Replay.passed(run.RunID) && len(probe) > 0 {
			o.frames("disconnected", terminal)
			o.add("service-live", "sdk/remote-probe/raw/raw.jsonl#connection=probe")
		}
	default:
		return trace.historyAndChildren(o, selected, dir, run)
	}
	return nil
}

func (t nativeTrace) questions(o *observations, s replay.BehaviorSelection, claude bool) {
	method := "item/tool/requestUserInput"
	if claude {
		method = "can_use_tool"
	}
	request := t.find(method, 0)
	reply := t.reply(request)
	params := request.params()
	answers := codexObject(reply.response()["answers"])
	field := "id"
	if claude {
		if params["tool_name"] != "AskUserQuestion" {
			return
		}
		params = codexObject(params["input"])
		answers = codexObject(codexObject(reply.response()["updatedInput"])["answers"])
		field = "question"
	}
	questions := codexArray(params["questions"])
	want := 1
	id := "native-question"
	if s.Case == "decision.answer-multiple-questions" {
		want = 2
		id = "question"
	}
	if len(questions) != want {
		return
	}
	o.frames(id, request)
	if len(answers) != want || request.Direction != "s2c" || reply.Direction != "c2s" {
		return
	}
	if claude && (reply.response()["behavior"] != "allow" || reply.response()["toolUseID"] != request.params()["tool_use_id"]) {
		return
	}
	seen := map[string]bool{}
	counts := map[string]int{}
	for _, q := range questions {
		question := codexObject(q)
		key := codexString(question[field])
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		value := codexString(answers[key])
		if !claude {
			choices := codexArray(codexObject(answers[key])["answers"])
			if len(choices) != 1 {
				return
			}
			value = codexString(choices[0])
		}
		if value == "" {
			return
		}
		if s.Variant == "free-text" {
			if value != "SYNTHETIC_FREE_TEXT" || (!claude && question["isOther"] != true) {
				return
			}
		} else {
			options := codexArray(question["options"])
			if len(options) == 0 || codexObject(options[0])["label"] != value {
				return
			}
		}
		counts[value]++
	}
	o.frames("answer", request, reply)
	end, text := t.terminal(request.Ordinal)
	if end.Ordinal <= reply.Ordinal {
		return
	}
	for value, n := range counts {
		if strings.Count(text, value) < n {
			return
		}
	}
	o.frames("result", request, reply, end)
}

func (t nativeTrace) permissions(o *observations, s replay.BehaviorSelection) {
	for _, req := range t {
		if req.method() != "item/permissions/requestApproval" || req.Direction != "s2c" {
			continue
		}
		thread, turn := codexString(req.params()["threadId"]), codexString(req.params()["turnId"])
		requested := map[string]any{}
		for field, value := range codexObject(req.params()["permissions"]) {
			if value != nil {
				requested[field] = value
			}
		}
		reply := t.reply(req)
		granted := codexObject(reply.response()["permissions"])
		if thread == "" || turn == "" || len(requested) == 0 || reply.Direction != "c2s" || granted == nil {
			continue
		}
		assertion := "outcome"
		if s.Case == "decision.deny-extra-permissions" {
			if len(granted) != 0 {
				continue
			}
			assertion = "deny"
		} else {
			if reply.response()["scope"] != s.Variant {
				continue
			}
			o.frames("original-request", req, reply)
			if !reflect.DeepEqual(requested, granted) {
				return
			}
			o.frames("granted-scope", req, reply)
		}
		for _, end := range t {
			if end.Ordinal <= reply.Ordinal || end.Direction != "s2c" || end.method() != "turn/completed" || end.params()["threadId"] != thread {
				continue
			}
			result := codexObject(end.params()["turn"])
			if result["id"] != turn {
				continue
			}
			switch result["status"] {
			case "completed", "failed", "interrupted":
				o.add(assertion, fmt.Sprintf("sdk/raw/raw.jsonl#status=%s&ordinals=%d,%d,%d", result["status"], req.Ordinal, reply.Ordinal, end.Ordinal))
			}
			return
		}
		return
	}
}

func (t nativeTrace) elicitation(o *observations, s replay.BehaviorSelection, claude bool) {
	action := strings.TrimSuffix(strings.TrimPrefix(s.Case, "decision."), "-elicitation")
	for _, req := range t {
		if req.method() != "elicitation" && req.method() != "mcpServer/elicitation/request" {
			continue
		}
		p := req.params()
		schema := codexObject(p["requestedSchema"])
		if claude {
			schema = codexObject(p["requested_schema"])
		}
		if p["mode"] != s.Variant || schema["type"] != "object" || p["message"] != "SYNTHETIC form "+action {
			continue
		}
		if req.Direction != "s2c" {
			continue
		}
		o.frames("request", req)
		if (!claude && p["serverName"] != "elicitation_fixture") || (claude && p["mcp_server_name"] != "elicitation_fixture") {
			continue
		}
		fields := codexObject(schema["properties"])
		required := codexArray(schema["required"])
		if len(fields) != 1 || len(required) != 1 || required[0] != "value" || len(codexObject(fields["value"])) != 1 || codexObject(fields["value"])["type"] != "string" {
			return
		}
		reply := t.reply(req)
		decision := reply.response()
		if decision["action"] != action {
			return
		}
		if action == "accept" {
			if len(codexObject(decision["content"])) != 1 || codexObject(decision["content"])["value"] != "SYNTHETIC_FORM" {
				return
			}
		} else if decision["content"] != nil {
			return
		}
		o.frames("decision", req, reply)
		t.elicitationResult(o, req, reply, claude)
		return
	}
}

// The fixture handles three decisions during one tool call. Require the
// individual resolution before accepting the matching tool's final receipt.
func (t nativeTrace) elicitationResult(o *observations, req, reply nativeRecord, claude bool) {
	var start, resolved nativeRecord
	var id string
	session := codexString(req.params()["threadId"])
	for _, r := range t {
		if r.Direction != "s2c" {
			continue
		}
		var content []any
		if claude {
			if r.Wire["parent_tool_use_id"] != nil {
				continue
			}
			if r.Wire["subtype"] == "init" {
				session = codexString(r.Wire["session_id"])
			}
			if session == "" || r.Wire["session_id"] != session {
				continue
			}
			if r.method() == "system" && r.Wire["subtype"] == "session_state_changed" && r.Wire["state"] == "running" && r.Ordinal == reply.Ordinal+1 {
				resolved = r
			}
			for _, block := range codexArray(codexObject(r.Wire["message"])["content"]) {
				b := codexObject(block)
				if r.Ordinal < req.Ordinal && r.method() == "assistant" && b["type"] == "tool_use" && b["name"] == "mcp__elicitation_fixture__roundtrip" {
					id = codexString(b["id"])
					start = r
				}
				if r.method() == "user" && b["type"] == "tool_result" && b["tool_use_id"] == id && b["is_error"] != true {
					content = codexArray(b["content"])
				}
			}
		} else {
			p := r.params()
			if session == "" || p["threadId"] != session {
				continue
			}
			if r.method() == "serverRequest/resolved" && p["requestId"] == req.Wire["id"] && r.Ordinal > reply.Ordinal {
				resolved = r
			}
			item := codexObject(p["item"])
			if p["turnId"] != req.params()["turnId"] || item["type"] != "mcpToolCall" || item["server"] != "elicitation_fixture" || item["tool"] != "roundtrip" {
				continue
			}
			if r.method() == "item/started" && r.Ordinal < req.Ordinal {
				id = codexString(item["id"])
				start = r
			}
			if r.method() == "item/completed" && item["id"] == id && item["status"] == "completed" && item["error"] == nil {
				content = codexArray(codexObject(item["result"])["content"])
			}
		}
		if id == "" || resolved.Ordinal == 0 || r.Ordinal <= resolved.Ordinal || len(content) != 1 || codexObject(content[0])["text"] != "SYNTHETIC_ELICITATION_SEQUENCE_DONE" {
			continue
		}
		end, _ := t.terminal(r.Ordinal)
		o.frames("result", start, req, reply, resolved, r, end)
		return
	}
}

func (t nativeTrace) heldApproval(o *observations, claude bool) {
	method, control, notice := "item/commandExecution/requestApproval", "thread/name/set", "thread/name/updated"
	if claude {
		method, control, notice = "can_use_tool", "set_permission_mode", "system"
	}
	pending := t.find(method, 0)
	answer := t.reply(pending)
	update := t.find(control, pending.Ordinal)
	ack := t.reply(update)
	event := t.find(notice, pending.Ordinal)
	if pending.Ordinal == 0 || answer.Ordinal == 0 {
		return
	}
	if claude {
		if event.Wire["subtype"] != "status" || event.Wire["permissionMode"] != update.params()["mode"] || event.Wire["session_id"] != t.find("user", 0).Wire["session_id"] && event.Wire["session_id"] != t.find("result", 0).Wire["session_id"] {
			return
		}
	} else if update.params()["threadId"] != pending.params()["threadId"] || event.params()["threadId"] != pending.params()["threadId"] || event.params()["threadName"] != update.params()["name"] {
		return
	}
	if event.Ordinal > update.Ordinal && event.Ordinal < answer.Ordinal {
		o.frames("pending-event", pending, event, answer)
	}
	if ack.Ordinal < answer.Ordinal {
		o.frames("pending-control", pending, update, ack, answer)
	}
	end, _ := t.terminal(answer.Ordinal)
	o.frames("completion", pending, answer, end)
}

func (t nativeTrace) configuration(o *observations, s replay.BehaviorSelection, dir string, input, end nativeRecord) error {
	var plan struct {
		Model string
		Args  []string
	}
	if err := readJSON(filepath.Join(dir, "plan.json"), &plan); err != nil {
		return err
	}
	claude := s.Provider == "claude"
	switch s.Case {
	case "config.select-thinking-mode":
		if exactLaunchArg(plan.Args, "--max-thinking-tokens", "1024") {
			for _, r := range t {
				if r.Wire["subtype"] == "thinking_tokens" {
					o.frames("native-mode", r)
					o.frames("task-result", input, end)
					break
				}
			}
		}
	case "config.request-model-during-execution":
		method := "thread/settings/update"
		if claude {
			method = "set_model"
		}
		req := t.find(method, input.Ordinal)
		if req.params()["model"] == plan.Model && plan.Model != "" && input.Ordinal > 0 && req.Ordinal < end.Ordinal {
			o.frames("active-request", input, req, end)
			o.frames("outcome", req, t.reply(req))
			o.frames("current-result", input, end)
		}
	case "config.select-thinking-display":
		method := "thread/settings/update"
		if claude {
			method = "set_max_thinking_tokens"
		}
		req := t.find(method, 0)
		if req.params()["summary"] == "none" || req.params()["thinking_display"] == "omitted" {
			o.frames("value", req)
			o.frames("response", req, t.reply(req))
			o.frames("result", input, end)
		}
	}
	return nil
}

func (t nativeTrace) historyAndChildren(o *observations, s replay.BehaviorSelection, dir string, run runResult) error {
	type deliveryRecord struct {
		Raw          string
		Kind, Origin string
		Observation  struct {
			Reason, ThreadID, ParentThreadID string
			Source                           struct {
				AgentID string `json:"agent_id"`
				TaskID  string `json:"task_id"`
				ToolID  string `json:"tool_use_id"`
			}
			Parent struct {
				SessionID string `json:"session_id"`
			}
		}
	}
	deliveries, err := readClaudeBehaviorJSONLines[deliveryRecord](filepath.Join(dir, "deliveries.jsonl"))
	if err != nil {
		return err
	}
	parents := map[string]string{}
	toolOwners := map[string]string{}
	for _, delivery := range deliveries {
		obs := delivery.Observation
		if obs.Reason != "parent-confirmed" {
			continue
		}
		child, parent := obs.ThreadID, obs.ParentThreadID
		if s.Provider == "claude" {
			child, parent = obs.Source.AgentID, obs.Parent.SessionID
			if obs.Source.TaskID != "" {
				child = obs.Source.TaskID
			}
			if obs.Source.ToolID != "" {
				toolOwners[obs.Source.ToolID] = child
			}
		}
		if child != "" && parent != "" && child != parent {
			parents[child] = parent
		}
	}
	outputs := map[string]bool{}
	for _, delivery := range deliveries {
		if delivery.Kind != "event" || delivery.Origin != "live" {
			continue
		}
		var wire map[string]any
		if err := json.Unmarshal([]byte(delivery.Raw), &wire); err != nil {
			return err
		}
		v := nativeRecord{Wire: wire}
		item := codexObject(v.params()["item"])
		if v.method() == "item/completed" && item["type"] == "agentMessage" && strings.TrimSpace(codexString(item["text"])) != "" {
			outputs[codexString(v.params()["threadId"])] = true
		}
		if wire["subtype"] == "task_notification" && wire["status"] == "completed" && codexString(wire["summary"]) != "" {
			outputs[codexString(wire["task_id"])] = true
		}
	}
	const relation = "sdk/deliveries.jsonl#parent-confirmed"
	const delivery = "sdk/deliveries.jsonl#event"
	const saved = "sdk/history/runtime"
	switch s.Case {
	case "delegation.observe-child", "delegation.trace-nested-children", "delegation.observe-parallel-children", "delegation.observe-background-child":
		// The driver has checked the public deliveries against the recorded child
		// identities and completion boundaries before publishing its business result.
		if len(parents) == 0 || !businessPassed(run.Business) {
			break
		}
		switch s.Case {
		case "delegation.observe-child":
			o.add("relation", relation)
		case "delegation.trace-nested-children":
			for _, parent := range parents {
				if parents[parent] != "" {
					o.add("edges", relation)
					break
				}
			}
		case "delegation.observe-parallel-children":
			t.childTiming(o, parents, false, outputs)
		case "delegation.observe-background-child":
			t.childTiming(o, parents, true, outputs)
			return nil
		}
		for id := range parents {
			if !outputs[id] {
				return nil
			}
		}
		o.add("delivery", delivery)
	case "delegation.select-detail-delivery":
		// CompareDelivery checks the pair before the enclosing summary can pass.
		if run.ChildDetailPolicy != "" && len(parents) > 0 {
			o.add("preserve", "preserve/sdk/deliveries.jsonl")
			o.add("suppress", "suppress/sdk/deliveries.jsonl")
			o.add("protected", delivery)
		}
	case "delegation.observe-inherited-model":
		if len(parents) == 0 {
			break
		}
		var plan struct{ Model string }
		if err := readJSON(filepath.Join(dir, "plan.json"), &plan); err != nil {
			return err
		}
		if plan.Model == "" {
			break
		}
		var root, child nativeRecord
		for _, r := range t {
			if (r.method() == "thread/start" && r.params()["model"] == plan.Model) || (r.Wire["subtype"] == "init" && r.Wire["model"] == plan.Model) {
				root = r
			}
			if r.method() == "assistant" && parents[toolOwners[codexString(r.Wire["parent_tool_use_id"])]] == r.Wire["session_id"] && codexObject(r.Wire["message"])["model"] == plan.Model {
				child = r
			}
			item := codexObject(r.params()["item"])
			if r.method() == "item/completed" && item["type"] == "collabAgentToolCall" && item["model"] == plan.Model {
				for _, id := range codexArray(item["receiverThreadIds"]) {
					if parents[codexString(id)] == r.params()["threadId"] {
						child = r
					}
				}
			}
		}
		o.frames("root-model", root)
		if s.Provider == "claude" {
			o.frames("child-model", root, child)
			break
		}
		if child.Ordinal == 0 {
			break
		}
		for _, r := range t {
			th := codexObject(r.params()["thread"])
			if r.method() == "thread/started" && parents[codexString(th["id"])] == child.params()["threadId"] && codexString(th["model"]) != "" {
				o.frames("child-model", root, child, r)
				return nil
			}
		}
		o.add("child-model", fmt.Sprintf("sdk/raw/raw.jsonl#ordinals=%d,%d; spawn model requested, child execution model unknown", root.Ordinal, child.Ordinal))
	case "history.discover-existing-child":
		if len(parents) > 0 {
			if _, err := os.Stat(filepath.Join(dir, "history", "seed")); err != nil {
				return err
			}
			o.add("setup-proof", "sdk/history/seed")
			o.add("observed-child", relation)
		}
	case "history.discover-session-metadata", "history.read-saved-child", "history.browse-saved-records":
		if !businessPassed(run.Business) {
			break
		}
		if _, err := os.Stat(filepath.Join(dir, "history", "runtime")); err != nil {
			return err
		}
		if s.Provider == "codex" {
			list := t.find("thread/list", 0)
			if s.Case == "history.read-saved-child" {
				list = t.find("thread/list", t.reply(list).Ordinal)
			}
			read := t.find("thread/read", list.Ordinal)
			id := codexString(read.params()["threadId"])
			found := false
			for _, entry := range codexArray(t.reply(list).response()["data"]) {
				if codexObject(entry)["id"] == id {
					found = true
				}
			}
			if id == "" || !found || codexObject(t.reply(read).response()["thread"])["id"] != id || t.reply(list).Ordinal >= read.Ordinal {
				break
			}
			if s.Case == "history.read-saved-child" {
				full := t.find("thread/read", t.reply(read).Ordinal)
				thread := codexObject(t.reply(full).response()["thread"])
				if parents[id] != "" && full.params()["threadId"] == id && full.params()["includeTurns"] == true && thread["id"] == id && len(codexArray(thread["turns"])) > 0 {
					o.frames("identity", list, t.reply(list), read, t.reply(read))
					o.frames("content", full, t.reply(full))
				}
				break
			}
			if s.Case == "history.discover-session-metadata" {
				o.frames("independent-discovery", list, t.reply(list))
				o.frames("session-metadata", read, t.reply(read))
				break
			}
			if s.Case == "history.browse-saved-records" {
				first := t.find("thread/turns/list", read.Ordinal)
				second := t.find(first.method(), first.Ordinal)
				cursor := codexString(t.reply(first).response()["nextCursor"])
				if cursor == "" || first.params()["threadId"] != id || second.params()["threadId"] != id || second.params()["cursor"] != cursor || t.reply(first).Ordinal >= second.Ordinal || len(codexArray(t.reply(second).response()["data"])) == 0 {
					break
				}
				o.frames("windows", first, t.reply(first), second, t.reply(second))
				for _, r := range t {
					if r.Ordinal == second.Ordinal && r.method() == "thread/turns/list" && t.reply(r).response()["nextCursor"] == nil {
						o.frames("end", r, t.reply(r))
						break
					}
				}
				break
			}
		}
		// Claude's public file-backed history reader verifies the discovered IDs,
		// paginated windows and ordered contents in AcceptSavedHistory.
		switch s.Case {
		case "history.discover-session-metadata":
			o.add("independent-discovery", saved)
			o.add("session-metadata", saved+"#sessionId")
		case "history.read-saved-child":
			if len(parents) > 0 {
				o.add("identity", relation)
				o.add("content", saved+"#child")
			}
		case "history.browse-saved-records":
			var plan struct {
				Scenario struct {
					Parameters struct{ HistoryTarget string }
				}
				HistoryBindings []struct{ Role, SessionID, Source string }
			}
			if err := readJSON(filepath.Join(dir, "plan.json"), &plan); err != nil {
				return err
			}
			if plan.Scenario.Parameters.HistoryTarget != "pagination" {
				break
			}
			for _, b := range plan.HistoryBindings {
				if b.Role == "runtime" && b.SessionID != "" && strings.HasSuffix(b.Source, ".jsonl") && filepath.IsLocal(b.Source) {
					o.add("windows", "sdk/"+b.Source+"#history-slice(1,0),(2,1)")
					o.add("end", "sdk/"+b.Source+"#history-slice(2,len),(1,len+1)")
					break
				}
			}
		}
	}
	return nil
}

func (t nativeTrace) childTiming(o *observations, parents map[string]string, background bool, outputs map[string]bool) {
	type execution struct{ session, turn string }
	type interval struct {
		id         string
		start, end nativeRecord
	}
	starts := map[execution]nativeRecord{}
	var intervals []interval
	var roots []interval
	for _, r := range t {
		if r.Direction != "s2c" {
			continue
		}
		session := codexString(r.params()["threadId"])
		turn := codexObject(r.params()["turn"])
		id := session
		key := execution{session, codexString(turn["id"])}
		switch r.method() {
		case "turn/started":
			if key.turn != "" {
				starts[key] = r
			}
			continue
		case "turn/completed":
			if turn["status"] != "completed" {
				continue
			}
		case "system":
			id = codexString(r.Wire["task_id"])
			key = execution{codexString(r.Wire["session_id"]), id}
			if parents[id] != key.session || key.session == "" {
				continue
			}
			if r.Wire["subtype"] == "task_started" {
				starts[key] = r
			}
			if r.Wire["subtype"] != "task_notification" || r.Wire["status"] != "completed" {
				continue
			}
		case "result":
			if r.Wire["is_error"] == false && r.Wire["num_turns"] != float64(0) {
				roots = append(roots, interval{id: codexString(r.Wire["session_id"]), end: r})
			}
			continue
		default:
			continue
		}
		start, ok := starts[key]
		if !ok || start.Ordinal >= r.Ordinal {
			continue
		}
		delete(starts, key)
		pair := interval{id, start, r}
		if parents[id] == "" {
			roots = append(roots, pair)
		} else {
			intervals = append(intervals, pair)
		}
	}
	for _, child := range intervals {
		if background {
			for _, root := range roots {
				if parents[child.id] == root.id && child.start.Ordinal < root.end.Ordinal && root.end.Ordinal < child.end.Ordinal {
					o.frames("after-root", child.start, root.end, child.end)
					if outputs[child.id] {
						o.frames("child-result", child.end)
					}
					return
				}
			}
			continue
		}
		for _, other := range intervals {
			if other.id != child.id && parents[child.id] == parents[other.id] && child.start.Ordinal < other.start.Ordinal && other.start.Ordinal < child.end.Ordinal {
				o.frames("overlap", child.start, other.start, child.end, other.end)
				return
			}
		}
	}
}
