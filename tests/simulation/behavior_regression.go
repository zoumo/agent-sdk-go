package simulate

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
		positions = append(positions, fmt.Sprint(r.Ordinal))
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
			if r.Wire["is_error"] == false && r.Wire["num_turns"] != float64(0) && r.Wire["session_id"] == session {
				return r, codexString(r.Wire["result"])
			}
		}
	}
	return nativeRecord{}, ""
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
		input = trace.find("user", 0)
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
		image := codexObject(blocks[1])
		if codexString(image["url"]) == "" && codexString(codexObject(image["source"])["data"]) == "" {
			break
		}
		if selected.Case == "conversation.read-attachment" {
			o.frames("native-content", input)
			if strings.EqualFold(strings.TrimSpace(answer), "blue") {
				o.frames("content-result", input, terminal)
			}
		} else if len(blocks) == 3 && codexObject(blocks[2])["type"] == "text" {
			o.frames("blocks", input)
			if strings.EqualFold(strings.TrimSpace(answer), "blue") {
				o.frames("text-instruction", input, terminal)
				o.frames("attachment-results", input, terminal)
			}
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
		if thread == "" || req.params()["serverName"] != "approval_fixture" || (thread == input.params()["threadId"]) != (selected.Variant == "root") {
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
				if item["type"] == "mcpToolCall" && item["server"] == "approval_fixture" && item["status"] == "completed" {
					end, _ := trace.terminal(r.Ordinal)
					o.frames("result", req, r, end)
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
			if reply.response()["success"] == true || codexObject(reply.response()["mcp_response"])["result"] != nil {
				o.frames("answer", req, reply)
				if terminal.Ordinal > reply.Ordinal && answer != "" {
					o.frames("outcome", reply, terminal)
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
			raw, _ := json.Marshal(r.Wire)
			if !strings.Contains(string(raw), code) {
				continue
			}
			next := trace.find(input.method(), r.Ordinal)
			if next.Ordinal == 0 {
				continue
			}
			if selected.Case == "conversation.inject-context-while-idle" {
				if terminal.Ordinal < r.Ordinal && terminal.Ordinal != 0 {
					o.frames("context-only", terminal, r, next)
				}
			} else if input.Ordinal < r.Ordinal && r.Ordinal < terminal.Ordinal {
				o.frames("handling", input, r, terminal)
			}
			end, result := trace.terminal(next.Ordinal)
			if strings.Contains(result, code) {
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
	seen := map[string]bool{}
	for _, q := range questions {
		key := codexString(codexObject(q)[field])
		if key == "" || seen[key] || answers[key] == nil {
			return
		}
		seen[key] = true
	}
	if len(answers) != want {
		return
	}
	answer, _ := json.Marshal(answers)
	if (s.Variant == "free-text") != strings.Contains(string(answer), "SYNTHETIC_FREE_TEXT") {
		return
	}
	o.frames("answer", request, reply)
	end, text := t.terminal(reply.Ordinal)
	if text != "" {
		o.frames("result", reply, end)
	}
}

func (t nativeTrace) permissions(o *observations, s replay.BehaviorSelection) {
	for _, req := range t {
		if req.method() != "item/permissions/requestApproval" {
			continue
		}
		reply := t.reply(req)
		granted := codexObject(reply.response()["permissions"])
		if granted == nil {
			continue
		}
		for _, end := range t {
			if end.Ordinal <= reply.Ordinal || end.method() != "turn/completed" || end.params()["threadId"] != req.params()["threadId"] || codexObject(end.params()["turn"])["id"] != req.params()["turnId"] {
				continue
			}
			if s.Case == "decision.deny-extra-permissions" {
				if len(granted) == 0 {
					o.frames("deny", req, reply, end)
					return
				}
			} else if len(granted) > 0 && reply.response()["scope"] == s.Variant {
				o.frames("original-request", req)
				o.frames("granted-scope", req, reply)
				o.frames("outcome", reply, end)
				return
			}
		}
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
		o.frames("request", req)
		reply := t.reply(req)
		decision := reply.response()
		if decision["action"] != action {
			return
		}
		if action == "accept" {
			if codexObject(decision["content"])["value"] != "SYNTHETIC_FORM" {
				return
			}
		} else if decision["content"] != nil {
			return
		}
		o.frames("decision", req, reply)
		for _, r := range t {
			if r.Ordinal <= reply.Ordinal || r.Direction != "s2c" || (r.method() != "item/completed" && r.method() != "user") {
				continue
			}
			raw, _ := json.Marshal(r.Wire)
			if strings.Contains(string(raw), "SYNTHETIC_ELICITATION_SEQUENCE_DONE") {
				end, _ := t.terminal(r.Ordinal)
				o.frames("result", reply, r, end)
				return
			}
		}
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
	if event.Ordinal < answer.Ordinal {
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
		if slices.Contains(plan.Args, "--max-thinking-tokens") && slices.Contains(plan.Args, "1024") {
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
		Observation struct {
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
			t.childTiming(o, parents, false)
		case "delegation.observe-background-child":
			t.childTiming(o, parents, true)
			return nil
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
		o.frames("child-model", root, child)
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
			read := t.find("thread/read", list.Ordinal)
			if t.reply(list).Ordinal == 0 || t.reply(read).Ordinal == 0 {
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
				o.frames("windows", first, t.reply(first), second, t.reply(second))
				for _, r := range t {
					if r.Ordinal >= second.Ordinal && r.method() == "thread/turns/list" && t.reply(r).response()["nextCursor"] == nil {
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
			o.add("windows", saved+"#history-slice")
			o.add("end", saved+"#complete")
		}
	}
	return nil
}

func (t nativeTrace) childTiming(o *observations, parents map[string]string, background bool) {
	starts := map[string]nativeRecord{}
	ends := map[string]nativeRecord{}
	for _, r := range t {
		id := codexString(r.params()["threadId"])
		switch r.method() {
		case "turn/started":
			starts[id] = r
		case "turn/completed":
			completed := codexObject(r.params()["turn"])
			if completed["status"] == "completed" && r.params()["threadId"] == thread && completed["id"] == turn && turn != "" {
				ends[id] = r
			}
		case "system":
			id = codexString(r.Wire["task_id"])
			if r.Wire["subtype"] == "task_started" {
				starts[id] = r
			}
			if r.Wire["subtype"] == "task_notification" && r.Wire["status"] == "completed" {
				ends[id] = r
			}
		case "result":
			id = codexString(r.Wire["session_id"])
			if r.Wire["is_error"] == false && ends[id].Ordinal == 0 {
				ends[id] = r
			}
		}
	}
	for child, parent := range parents {
		start, end := starts[child], ends[child]
		if start.Ordinal == 0 || end.Ordinal <= start.Ordinal {
			continue
		}
		if background {
			root := ends[parent]
			if start.Ordinal < root.Ordinal && root.Ordinal < end.Ordinal {
				o.frames("after-root", start, root, end)
				o.frames("child-result", end)
				return
			}
			continue
		}
		for sibling, owner := range parents {
			other := starts[sibling]
			if owner == parent && start.Ordinal < other.Ordinal && other.Ordinal < end.Ordinal && other.Ordinal < ends[sibling].Ordinal {
				o.frames("overlap", start, other, end, ends[sibling])
				return
			}
		}
	}
}
