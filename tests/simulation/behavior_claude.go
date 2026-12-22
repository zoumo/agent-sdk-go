package simulate

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zoumo/agent-sdk-go/client/claude/types"
	"github.com/zoumo/agent-sdk-go/replay"
)

func init() { registerBehaviorObserver("claude", readClaudeBehaviorAssertions) }

type claudeBehaviorFrame struct {
	Ordinal   int
	Direction string
	Wire      struct {
		Type, Subtype, UUID, Model, State, Result, CWD string
		APIError                                       *int     `json:"api_error_status"`
		Queued                                         int      `json:"queued_turn_count"`
		Submission                                     string   `json:"user_message_uuid"`
		Submissions                                    []string `json:"user_message_uuids"`
		AgentID                                        *string  `json:"agent_id"`
		Origin                                         *types.MessageOrigin
		SessionID                                      string          `json:"session_id"`
		Parent                                         string          `json:"parent_tool_use_id"`
		Terminal                                       string          `json:"terminal_reason"`
		IsError                                        *bool           `json:"is_error"`
		RequestID                                      string          `json:"request_id"`
		ToolResult                                     json.RawMessage `json:"tool_use_result"`
		Message                                        types.Message
		ModelUsage                                     map[string]json.RawMessage
		Request                                        struct {
			Subtype, Model, AppendSystemPrompt string
			ToolName                           string `json:"tool_name"`
			ToolUseID                          string `json:"tool_use_id"`
			Input                              claudeBehaviorInput
			Settings                           struct {
				EffortLevel string
				Ultracode   *bool
			}
		}
		Response struct {
			Subtype   string
			RequestID string `json:"request_id"`
			Response  struct {
				Behavior, ToolUseID string
				Applied             struct {
					Effort    string
					Ultracode *bool
				}
			}
		}
	}
}

type claudeBehaviorInput struct {
	FilePath         string `json:"file_path"`
	Command, Content string
}

type claudeBehaviorDelivery struct {
	Kind, Connection, SessionID, SubmissionID, Instruction, Result, Raw string
	Messages, Shutdowns                                                 int
	ReadInputs                                                          *int
	RepeatStop                                                          bool
	Rejected                                                            []string
}

type claudeBehaviorTrace struct {
	dir, executionID string
	main             []claudeBehaviorFrame
	deliveries       []claudeBehaviorDelivery
	delivered        map[string]bool
	results, inputs  []claudeBehaviorFrame
	assertions       []replay.BehaviorAssertion
}

func readClaudeBehaviorAssertions(selected replay.BehaviorSelection, run runResult) ([]replay.BehaviorAssertion, error) {
	trace, err := readClaudeBehaviorTrace(filepath.Join(run.Output, "sdk"), run.RunID)
	if err != nil {
		return nil, err
	}
	switch selected.Case {
	case "conversation.follow-up":
		trace.followUp()
	case "conversation.append-during-execution":
		trace.activeInput()
	case "tools.use-file-tool":
		trace.fileTool()
	case "decision.allow-file-write", "decision.deny-file-write", "decision.allow-command", "decision.deny-command":
		err = trace.permission(selected.Case)
	case "config.select-model-at-open", "config.switch-model-before-input", "config.switch-model-between-turns":
		err = trace.model(selected.Case)
	case "config.select-effort-at-open", "config.switch-effort-between-turns":
		err = trace.effort(selected.Case)
	case "session.execution-failure":
		err = trace.executionFailure()
	case "session.interrupt-after-progress":
		trace.interrupt()
	case "session.close-and-release", "session.stop-core", "history.read-main-messages", "session.resume-with-context",
		"config.append-system-instruction-at-open", "config.replace-system-instruction-at-resume":
		trace.lifecycle(selected.Case)
	case "tools.call-external-mcp":
		err = trace.mcp(selected.Variant)
	default:
		extra := observations{runID: run.RunID}
		err = extra.regression(selected, run)
		return extra.assertions, err
	}
	return trace.assertions, err
}

func readClaudeBehaviorJSONLines[T any](path string) ([]T, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var rows []T
	decoder := json.NewDecoder(f)
	for {
		var row T
		if err := decoder.Decode(&row); err != nil {
			if errors.Is(err, io.EOF) {
				return rows, nil
			}
			return nil, err
		}
		rows = append(rows, row)
	}
}

func readClaudeBehaviorTrace(dir, executionID string) (*claudeBehaviorTrace, error) {
	frames, err := readClaudeBehaviorJSONLines[claudeBehaviorFrame](filepath.Join(dir, "raw", "raw.jsonl"))
	if err != nil {
		return nil, err
	}
	deliveries, err := readClaudeBehaviorJSONLines[claudeBehaviorDelivery](filepath.Join(dir, "deliveries.jsonl"))
	if err != nil {
		return nil, err
	}
	trace := &claudeBehaviorTrace{dir: dir, executionID: executionID, main: frames, deliveries: deliveries, delivered: map[string]bool{}}
	for _, delivery := range deliveries {
		if delivery.Raw == "" || (delivery.Connection != "" && delivery.Connection != "main") {
			continue
		}
		var wire struct {
			UUID      string
			RequestID string `json:"request_id"`
		}
		if err := json.Unmarshal([]byte(delivery.Raw), &wire); err != nil {
			return nil, err
		}
		if wire.UUID != "" {
			trace.delivered[wire.UUID] = true
		}
		if wire.RequestID != "" {
			trace.delivered[wire.RequestID] = true
		}
	}
	for _, frame := range frames {
		if frame.Wire.Parent != "" {
			continue
		}
		if frame.Direction == "c2s" && frame.Wire.Type == "user" {
			trace.inputs = append(trace.inputs, frame)
		}
		if frame.Direction == "s2c" && frame.Wire.Type == "result" && trace.delivered[frame.Wire.UUID] {
			trace.results = append(trace.results, frame)
		}
	}
	return trace, nil
}

func (t *claudeBehaviorTrace) observe(id, source string) {
	t.assertions = append(t.assertions, replay.BehaviorAssertion{
		ID: id, ExecutionID: t.executionID, Observation: source,
	})
}

func (t *claudeBehaviorTrace) frame(id string, row claudeBehaviorFrame) {
	t.observe(id, fmt.Sprintf("sdk/raw/raw.jsonl#ordinal=%d", row.Ordinal))
}

func (t *claudeBehaviorTrace) find(predicate func(claudeBehaviorFrame) bool) (claudeBehaviorFrame, bool) {
	for _, frame := range t.main {
		if predicate(frame) {
			return frame, true
		}
	}
	return claudeBehaviorFrame{}, false
}

func (t *claudeBehaviorTrace) control(subtype string) (claudeBehaviorFrame, bool) {
	return t.find(func(frame claudeBehaviorFrame) bool {
		return frame.Direction == "c2s" && frame.Wire.Type == "control_request" &&
			frame.Wire.Request.Subtype == subtype && frame.Wire.RequestID != ""
	})
}

func (t *claudeBehaviorTrace) response(direction string, request claudeBehaviorFrame) (claudeBehaviorFrame, bool) {
	return t.find(func(frame claudeBehaviorFrame) bool {
		return frame.Ordinal > request.Ordinal && frame.Direction == direction &&
			frame.Wire.Type == "control_response" && frame.Wire.Response.Subtype == "success" &&
			frame.Wire.Response.RequestID == request.Wire.RequestID && request.Wire.RequestID != ""
	})
}

func claudeSuccess(frame claudeBehaviorFrame) bool {
	return frame.Wire.Subtype == "success" && frame.Wire.IsError != nil && !*frame.Wire.IsError && frame.Wire.SessionID != ""
}

func claudeContent(content types.Content) string {
	if content.Text != nil {
		return *content.Text
	}
	var text strings.Builder
	for _, block := range content.Blocks {
		if block.Text != nil {
			text.WriteString(block.Text.Text)
		}
	}
	return text.String()
}

func claudeUser(frame claudeBehaviorFrame, sessionID string) bool {
	// Before a CLI-managed session binds, the native stream-json default
	// alias continues to refer to its only root session.
	return frame.Wire.Message.Role == "user" && (frame.Wire.SessionID == sessionID ||
		frame.Wire.SessionID == "default" || frame.Wire.SessionID == "")
}

func (t *claudeBehaviorTrace) followUp() {
	if len(t.inputs) != 2 || len(t.results) != 2 {
		return
	}
	first, second := t.results[0], t.results[1]
	sessionID := first.Wire.SessionID
	if claudeSuccess(first) && claudeUser(t.inputs[0], sessionID) &&
		strings.TrimSuffix(strings.TrimSpace(first.Wire.Result), ".") == "Ready" && t.inputs[0].Ordinal < first.Ordinal {
		t.frame("first-result", first)
	}
	_, idle := t.find(func(frame claudeBehaviorFrame) bool {
		return frame.Ordinal > first.Ordinal && frame.Ordinal < t.inputs[1].Ordinal && frame.Direction == "s2c" &&
			frame.Wire.Type == "system" && frame.Wire.Subtype == "session_state_changed" && frame.Wire.State == "idle" &&
			frame.Wire.SessionID == sessionID && t.delivered[frame.Wire.UUID]
	})
	if idle && claudeSuccess(second) && second.Wire.SessionID == sessionID && claudeUser(t.inputs[1], sessionID) &&
		strings.TrimSuffix(strings.TrimSpace(second.Wire.Result), ".") == "Done" && t.inputs[1].Ordinal < second.Ordinal {
		t.frame("second-result", second)
	}
}

func (t *claudeBehaviorTrace) progress(before int, sessionID string) (claudeBehaviorFrame, bool) {
	return t.find(func(frame claudeBehaviorFrame) bool {
		return frame.Ordinal > t.inputs[0].Ordinal && frame.Ordinal < before &&
			frame.Direction == "s2c" && frame.Wire.Type == "stream_event" && frame.Wire.Parent == "" &&
			frame.Wire.SessionID != "" && (sessionID == "" || frame.Wire.SessionID == sessionID) &&
			t.delivered[frame.Wire.UUID]
	})
}

func (t *claudeBehaviorTrace) activeInput() {
	if len(t.inputs) != 2 {
		return
	}
	input := t.inputs[1]
	progress, found := t.progress(input.Ordinal, "")
	if found && (len(t.results) == 0 || (input.Ordinal < t.results[0].Ordinal &&
		t.results[0].Wire.SessionID == progress.Wire.SessionID)) {
		t.frame("progress-before-send", progress)
		if claudeContent(input.Wire.Message.Content) == "Also include the word sample." &&
			claudeUser(input, progress.Wire.SessionID) {
			t.frame("complete-native-write", input)
		}
	}
}

func (t *claudeBehaviorTrace) interrupt() {
	if len(t.inputs) != 1 || len(t.results) != 1 {
		return
	}
	request, ok := t.control("interrupt")
	if !ok {
		return
	}
	terminal := t.results[0]
	progress, observed := t.progress(request.Ordinal, terminal.Wire.SessionID)
	if !observed || terminal.Wire.SessionID == "" {
		return
	}
	t.frame("progress", progress)
	ack, ok := t.response("s2c", request)
	var initialized, idle bool
	requests, results := 0, 0
	for _, frame := range t.main {
		w := frame.Wire
		if frame.Direction == "c2s" && w.Type == "control_request" && w.Request.Subtype == "interrupt" {
			requests++
		}
		if frame.Direction != "s2c" || w.Parent != "" || w.AgentID != nil {
			continue
		}
		if w.Type == "result" {
			results++
		}
		if w.Type != "system" || w.SessionID != terminal.Wire.SessionID {
			continue
		}
		if w.Subtype == "init" && frame.Ordinal < request.Ordinal {
			initialized = true
		}
		if w.Subtype == "session_state_changed" && w.State == "idle" && frame.Ordinal > terminal.Ordinal && t.delivered[w.UUID] {
			idle = true
		}
	}
	if initialized && idle && requests == 1 && results == 1 && terminal.Wire.APIError == nil && terminal.Wire.Queued == 0 &&
		ok && ack.Ordinal < terminal.Ordinal && terminal.Wire.Subtype == "error_during_execution" &&
		terminal.Wire.IsError != nil && *terminal.Wire.IsError &&
		(terminal.Wire.Terminal == "aborted_streaming" || terminal.Wire.Terminal == "aborted_tools") {
		t.frame("interrupt", terminal)
	}
}

type claudeBehaviorPlan struct {
	Args                []string
	Model, InitialModel string
}

func (t *claudeBehaviorTrace) plan() (claudeBehaviorPlan, error) {
	var plan claudeBehaviorPlan
	raw, err := os.ReadFile(filepath.Join(t.dir, "plan.json"))
	if err == nil {
		err = json.Unmarshal(raw, &plan)
	}
	return plan, err
}

func exactLaunchArg(args []string, name, value string) bool {
	pos := slices.Index(args, name)
	return value != "" && pos >= 0 && pos+1 < len(args) && args[pos+1] == value
}

func (t *claudeBehaviorTrace) observedInit(model, sessionID string, after, before int) (claudeBehaviorFrame, bool) {
	return t.find(func(frame claudeBehaviorFrame) bool {
		return frame.Ordinal > after && frame.Ordinal < before && frame.Direction == "s2c" && frame.Wire.Type == "system" &&
			frame.Wire.Subtype == "init" && frame.Wire.Model == model && frame.Wire.SessionID == sessionID && t.delivered[frame.Wire.UUID]
	})
}

func (t *claudeBehaviorTrace) model(key string) error {
	plan, err := t.plan()
	if err != nil || len(t.inputs) == 0 || len(t.results) == 0 {
		return err
	}
	first := t.results[0]
	if key == "config.select-model-at-open" {
		if exactLaunchArg(plan.Args, "--model", plan.Model) {
			t.observe("request", "sdk/plan.json#/args")
		}
		if init, ok := t.observedInit(plan.Model, first.Wire.SessionID, t.inputs[0].Ordinal, first.Ordinal); ok {
			t.frame("observed", init)
		}
		if claudeSuccess(first) {
			t.frame("result", first)
		}
		return nil
	}
	if len(t.inputs) != 2 || len(t.results) != 2 {
		return nil
	}
	changed := key == "config.switch-model-between-turns"
	start := t.inputs[0]
	second := t.results[1]
	if changed {
		start = t.inputs[1]
	}
	req, present := t.control("set_model")
	ack, accepted := t.response("s2c", req)
	if present && accepted && ack.Ordinal < start.Ordinal && req.Wire.Request.Model == plan.Model &&
		plan.Model != plan.InitialModel && exactLaunchArg(plan.Args, "--model", plan.InitialModel) {
		if !changed {
			t.frame("before-input", ack)
		} else if first.Ordinal < req.Ordinal {
			if _, ok := t.observedInit(plan.InitialModel, first.Wire.SessionID, t.inputs[0].Ordinal, first.Ordinal); ok {
				t.frame("between-turns", ack)
			}
		}
	}
	if init, ok := t.observedInit(plan.Model, second.Wire.SessionID, start.Ordinal, second.Ordinal); ok && second.Wire.ModelUsage[plan.Model] != nil {
		t.frame("effective-model", init)
	}
	if claudeSuccess(first) && claudeSuccess(second) && first.Wire.SessionID == second.Wire.SessionID &&
		t.inputs[0].Ordinal < first.Ordinal && first.Ordinal < t.inputs[1].Ordinal && t.inputs[1].Ordinal < second.Ordinal {
		id := "result"
		if changed {
			id = "turn-results"
		}
		t.frame(id, second)
	}
	return nil
}

func (t *claudeBehaviorTrace) effort(key string) error {
	plan, err := t.plan()
	if err != nil || len(t.results) != 2 || len(t.inputs) != 2 {
		return err
	}
	first, second := t.results[0], t.results[1]
	read, ok := t.control("get_settings")
	observed, readOK := t.response("s2c", read)
	preflight := observed.Wire.Response.Response.Applied
	if !ok || !readOK || read.Ordinal <= first.Ordinal || !claudeSuccess(first) ||
		preflight.Ultracode == nil || !exactLaunchArg(plan.Args, "--effort", preflight.Effort) {
		return nil
	}
	if key == "config.select-effort-at-open" {
		t.frame("creation-effort", observed)
		return nil
	}
	update, present := t.control("apply_flag_settings")
	ack, accepted := t.response("s2c", update)
	target := update.Wire.Request.Settings
	if !present || !accepted || update.Ordinal <= observed.Ordinal || target.EffortLevel == "" ||
		target.EffortLevel == preflight.Effort || target.Ultracode == nil ||
		*target.Ultracode != (target.EffortLevel == "xhigh" && *preflight.Ultracode) ||
		!claudeSuccess(second) || first.Wire.SessionID != second.Wire.SessionID || second.Ordinal <= t.inputs[1].Ordinal {
		return nil
	}
	postRead, found := t.find(func(frame claudeBehaviorFrame) bool {
		return frame.Ordinal > ack.Ordinal && frame.Direction == "c2s" && frame.Wire.Type == "control_request" &&
			frame.Wire.Request.Subtype == "get_settings"
	})
	post, readBack := t.response("s2c", postRead)
	applied := post.Wire.Response.Response.Applied
	if found && readBack && post.Ordinal < t.inputs[1].Ordinal && applied.Ultracode != nil &&
		applied.Effort == target.EffortLevel && *applied.Ultracode == *target.Ultracode {
		t.frame("runtime-effort", post)
	}
	return nil
}

func (t *claudeBehaviorTrace) lifecycle(key string) {
	for index, receipt := range t.deliveries {
		if receipt.SessionID == "" {
			continue
		}
		var checks []string
		switch {
		case key == "session.close-and-release" && receipt.Kind == "session-closed":
			checks = []string{"session-close"}
		case key == "session.stop-core" && receipt.Kind == "core-stopped" && receipt.Shutdowns == 1 && receipt.RepeatStop &&
			slices.Equal(receipt.Rejected, []string{"Start", "Open", "Resume"}):
			checks = []string{"core-stop", "stop-once", "post-stop-rejection"}
		case key == "history.read-main-messages" && receipt.Kind == "ordered-main-history" && receipt.Messages == 4 &&
			receipt.ReadInputs != nil && *receipt.ReadInputs == 0 && len(t.results) == 2 &&
			t.results[0].Wire.SessionID == receipt.SessionID && t.results[1].Wire.SessionID == receipt.SessionID:
			checks = []string{"saved-session", "ordered-messages", "read-only"}
		case key == "config.append-system-instruction-at-open" && receipt.Kind == "open-instruction" &&
			receipt.Connection == "main" && strings.Contains(receipt.Instruction, receipt.Result) && receipt.Result != "":
			checks = []string{"open-instruction"}
		case receipt.Kind == "ordinary-resume" && receipt.Connection == "probe" && receipt.SubmissionID != "" &&
			len(t.results) == 1 && t.results[0].Wire.SessionID == receipt.SessionID:
			if key == "config.replace-system-instruction-at-resume" && strings.Contains(receipt.Instruction, receipt.Result) && receipt.Result != "" {
				checks = []string{"same-session", "resume-instruction"}
			}
			if key == "session.resume-with-context" && receipt.Result == "marble-river-617" && receipt.Instruction == "" {
				checks = []string{"same-session", "continuation-result"}
			}
		}
		for _, id := range checks {
			t.observe(id, fmt.Sprintf("sdk/deliveries.jsonl#line=%d", index+1))
		}
	}
}

func (t *claudeBehaviorTrace) call(name, id, sessionID string, after, before int) (claudeBehaviorFrame, *types.ToolUseBlock) {
	for _, frame := range t.main {
		if frame.Ordinal <= after || frame.Ordinal >= before || frame.Direction != "s2c" ||
			frame.Wire.Type != "assistant" || frame.Wire.Parent != "" || frame.Wire.SessionID != sessionID ||
			!t.delivered[frame.Wire.UUID] {
			continue
		}
		for _, block := range frame.Wire.Message.Content.Blocks {
			if call := block.ToolUse; call != nil && call.Name == name && call.ID != "" && (id == "" || call.ID == id) {
				return frame, call
			}
		}
	}
	return claudeBehaviorFrame{}, nil
}

func (t *claudeBehaviorTrace) toolResult(id, sessionID string, after, before int) (claudeBehaviorFrame, *types.ToolResultBlock) {
	for _, frame := range t.main {
		if frame.Ordinal <= after || frame.Ordinal >= before || frame.Direction != "s2c" || frame.Wire.Type != "user" ||
			frame.Wire.Parent != "" || frame.Wire.SessionID != sessionID || !t.delivered[frame.Wire.UUID] {
			continue
		}
		for _, block := range frame.Wire.Message.Content.Blocks {
			if result := block.ToolResult; result != nil && result.ToolUseID == id {
				return frame, result
			}
		}
	}
	return claudeBehaviorFrame{}, nil
}

func (t *claudeBehaviorTrace) mcp(variant string) error {
	var receipt struct {
		Transport, Tool, Marker string
		Evidence                *struct {
			ProtocolVersion      string `json:"protocolVersion"`
			Transport            string `json:"transport"`
			FirstMethod          string `json:"firstMethod"`
			FirstProtocolVersion string `json:"firstProtocolVersion"`
			CallProtocolVersion  string `json:"callProtocolVersion"`
			Marker               string `json:"marker"`
		} `json:"evidence"`
	}
	// Replay checks the sealed service report against the actual launch and
	// fixture tool call before emitting successful business evidence.
	raw, err := os.ReadFile(filepath.Join(t.dir, "..", "material", "claude-mcp.json"))
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, &receipt); err != nil {
		return err
	}
	transport := variant
	if transport == "streamable-http" {
		transport = "http"
	}
	if receipt.Transport != transport || receipt.Tool != "replay_token" ||
		!strings.HasPrefix(receipt.Marker, "REPLAY_MCP_") || len(t.inputs) != 1 || len(t.results) != 1 {
		return nil
	}
	if receipt.Evidence != nil && (receipt.Evidence.ProtocolVersion != "2026-07-28" ||
		receipt.Evidence.Transport != receipt.Transport || receipt.Evidence.Marker != receipt.Marker ||
		receipt.Evidence.FirstMethod == "" || receipt.Evidence.FirstMethod == "initialize" ||
		receipt.Evidence.FirstProtocolVersion != "2026-07-28" ||
		receipt.Evidence.CallProtocolVersion != "2026-07-28") {
		return errors.New("claude: external MCP evidence is not a modern protocol call")
	}
	terminal := t.results[0]
	callFrame, call := t.call("mcp__fixture__replay_token", "", terminal.Wire.SessionID, t.inputs[0].Ordinal, terminal.Ordinal)
	if call == nil {
		return nil
	}
	t.frame("tool-call", callFrame)
	resultFrame, result := t.toolResult(call.ID, terminal.Wire.SessionID, callFrame.Ordinal, terminal.Ordinal)
	if result != nil && !result.IsError && strings.Contains(string(result.Content), receipt.Marker) {
		t.frame("tool-result", resultFrame)
		if claudeSuccess(terminal) && strings.Contains(terminal.Wire.Result, receipt.Marker) &&
			!strings.Contains(claudeContent(t.inputs[0].Wire.Message.Content), receipt.Marker) {
			t.frame("execution-result", terminal)
		}
	}
	return nil
}

func claudeFileResult(frame claudeBehaviorFrame, expectedPath, content string) bool {
	var result struct{ Type, FilePath, Content string }
	return json.Unmarshal(frame.Wire.ToolResult, &result) == nil && result.Type == "create" &&
		result.FilePath == expectedPath && result.Content == content
}

func (t *claudeBehaviorTrace) fileTool() {
	if len(t.inputs) != 1 || len(t.results) != 1 {
		return
	}
	terminal := t.results[0]
	sessionID := terminal.Wire.SessionID
	readFrame, read := t.call("Read", "", sessionID, t.inputs[0].Ordinal, terminal.Ordinal)
	if read == nil {
		return
	}
	readOutput, returned := t.toolResult(read.ID, sessionID, readFrame.Ordinal, terminal.Ordinal)
	if returned == nil || returned.IsError {
		return
	}
	writeFrame, write := t.call("Write", "", sessionID, readOutput.Ordinal, terminal.Ordinal)
	if write == nil {
		return
	}
	var readInput, writeInput claudeBehaviorInput
	if json.Unmarshal(read.Input, &readInput) != nil || json.Unmarshal(write.Input, &writeInput) != nil ||
		filepath.Base(readInput.FilePath) != "numbers.txt" || filepath.Base(writeInput.FilePath) != "summary.txt" ||
		filepath.Dir(readInput.FilePath) != filepath.Dir(writeInput.FilePath) {
		return
	}
	t.frame("tool-call", writeFrame)
	writeOutput, output := t.toolResult(write.ID, sessionID, writeFrame.Ordinal, terminal.Ordinal)
	if output != nil && !output.IsError && claudeFileResult(writeOutput, writeInput.FilePath, "total=18\n") {
		t.frame("tool-result", writeOutput)
	}
	if claudeSuccess(terminal) {
		t.frame("task-result", terminal)
	}
}

func (t *claudeBehaviorTrace) permission(key string) error {
	if len(t.inputs) != 1 || len(t.results) != 1 {
		return nil
	}
	allow := strings.HasPrefix(key, "decision.allow")
	file := strings.HasSuffix(key, "file-write")
	tool, behavior := "Bash", "deny"
	if allow {
		behavior = "allow"
	}
	if file {
		tool = "Write"
	}
	terminal := t.results[0]
	sessionID := terminal.Wire.SessionID
	request, found := t.find(func(frame claudeBehaviorFrame) bool {
		return frame.Direction == "s2c" && frame.Wire.Type == "control_request" &&
			frame.Wire.Request.Subtype == "can_use_tool" && frame.Wire.Request.ToolName == tool &&
			frame.Wire.Request.ToolUseID != "" && t.delivered[frame.Wire.RequestID]
	})
	if !found {
		return nil
	}
	id := request.Wire.Request.ToolUseID
	_, call := t.call(tool, id, sessionID, t.inputs[0].Ordinal, request.Ordinal)
	if call == nil {
		return nil
	}
	target := request.Wire.Request.Input
	raw, err := os.ReadFile(filepath.Join(t.dir, "..", "material", "raw", "manifest.json"))
	if err != nil {
		return err
	}
	var manifest struct{ Native struct{ CWD string } }
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return err
	}
	cwd := manifest.Native.CWD
	_, confirmed := t.find(func(frame claudeBehaviorFrame) bool {
		return frame.Direction == "s2c" && frame.Wire.Type == "system" && frame.Wire.Subtype == "init" &&
			cwd != "" && frame.Wire.CWD == cwd && frame.Wire.SessionID == sessionID &&
			frame.Ordinal < request.Ordinal && t.delivered[frame.Wire.UUID]
	})
	if !confirmed {
		return nil
	}
	if file {
		filename := "denied.txt"
		if allow {
			filename = "approved.txt"
		}
		if target.FilePath != filepath.Join(cwd, filename) {
			return nil
		}
	} else if target.Command != "printf SYNTHETIC_COMMAND" {
		return nil
	}
	t.frame("request", request)
	decision, valid := t.response("c2s", request)
	if !valid || decision.Wire.Response.Response.Behavior != behavior || decision.Wire.Response.Response.ToolUseID != id {
		return nil
	}
	decisionCheck := behavior
	if file {
		decisionCheck = "decision"
	}
	t.frame(decisionCheck, decision)
	resultFrame, result := t.toolResult(id, sessionID, decision.Ordinal, terminal.Ordinal)
	if result == nil || result.IsError == allow {
		return nil
	}
	// A denial must leave no successful fallback invocation of the same tool.
	if !allow {
		if _, retry := t.call(tool, "", sessionID, decision.Ordinal, terminal.Ordinal); retry != nil {
			return nil
		}
	}
	switch {
	case file && claudeSuccess(terminal):
		if !allow || claudeFileResult(resultFrame, target.FilePath, "SYNTHETIC_APPROVED") {
			t.frame("side-effect", resultFrame)
		}
	case allow:
		var output string
		if json.Unmarshal(result.Content, &output) == nil && output == "SYNTHETIC_COMMAND" {
			t.frame("command-result", resultFrame)
			if claudeSuccess(terminal) && strings.Contains(terminal.Wire.Result, output) {
				t.frame("task-result", terminal)
			}
		}
	case strings.Contains(strings.ToLower(terminal.Wire.Result), "denied"):
		t.frame("outcome", terminal)
	}
	return nil
}
