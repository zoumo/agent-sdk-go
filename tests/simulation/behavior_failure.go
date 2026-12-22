package simulate

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/claude/types"
)

type failureDelivery struct {
	Connection, Kind, Submission, SessionID string
	Sent                                    bool
	Event                                   *agent.Event
}

type failureTurn struct {
	session, submission, cwd, path, startID, endID     string
	message, binding, call, readID, readResult, result string
	called, completed, projected, idle, inherited      bool
}

func (t *claudeBehaviorTrace) executionFailure() error {
	rows, err := readClaudeBehaviorJSONLines[failureDelivery](filepath.Join(t.dir, "deliveries.jsonl"))
	if err != nil {
		return err
	}
	if !t.matchesFailure(rows) {
		return nil
	}
	terminal, _ := t.find(func(frame claudeBehaviorFrame) bool { return frame.Direction == "s2c" && frame.Wire.Type == "result" })
	t.observe("execution-failure", fmt.Sprintf("sdk/raw/raw.jsonl#uuid=%s; sdk/deliveries.jsonl#submission=%s&eventId=%s", terminal.Wire.UUID, rows[0].Submission, rows[len(rows)-1].Event.EventID))
	return nil
}

func (t *claudeBehaviorTrace) matchesFailure(rows []failureDelivery) bool {
	if len(rows) < 2 || len(t.inputs) != 1 {
		return false
	}
	receipt := rows[0]
	if receipt.Kind != "submission" || receipt.Connection != "main" || !receipt.Sent || receipt.Submission == "" || receipt.SessionID == "" || receipt.Event != nil {
		return false
	}
	// Capture and replay use different client-generated submission IDs.
	recorded := failureTurn{session: receipt.SessionID, submission: t.inputs[0].Wire.UUID}
	if recorded.submission == "" || !claudeUser(t.inputs[0], receipt.SessionID) {
		return false
	}
	lastOrdinal := 0
	for _, frame := range t.main {
		if frame.Ordinal <= lastOrdinal {
			return false
		}
		lastOrdinal = frame.Ordinal
		if frame.Direction == "c2s" && frame.Wire.Request.Subtype == "interrupt" {
			return false
		}
		if frame.Direction == "s2c" && frame.Wire.Type == "system" && frame.Wire.Subtype == "session_state_changed" && frame.Ordinal <= t.inputs[0].Ordinal {
			return false
		}
		if frame.Direction == "s2c" && !recorded.native(frame) {
			return false
		}
	}
	turn := failureTurn{session: receipt.SessionID, submission: receipt.Submission, path: recorded.path}
	for _, row := range rows[1:] {
		if row.Connection != "main" || row.Kind != "execution-failure" || row.Event == nil || !turn.observe(*row.Event) {
			return false
		}
	}
	return turn.idle && turn.startID == recorded.startID && turn.endID == recorded.endID &&
		turn.result == recorded.result &&
		turn.message == recorded.message && turn.binding == recorded.binding &&
		turn.call == recorded.call && turn.readID == recorded.readID && turn.readResult == recorded.readResult
}

func (f *failureTurn) native(frame claudeBehaviorFrame) bool {
	w := frame.Wire
	switch w.Type {
	case "system":
		if w.Subtype != "init" && w.Subtype != "session_state_changed" {
			return true
		}
	case "assistant", "user", "result":
		if f.startID == "" || f.result != "" {
			return false
		}
	default:
		return true
	}
	if w.SessionID != f.session || w.Parent != "" || w.AgentID != nil || (w.Origin != nil && w.Origin.Kind != "human") {
		return false
	}
	if w.Type == "system" && w.Subtype == "init" {
		if f.cwd != "" || f.readID != "" {
			return false
		}
		f.cwd = w.CWD
		return filepath.IsAbs(f.cwd)
	}
	if w.UUID == "" {
		return false
	}
	// Both the recording and the SDK's native frames must bracket the
	// same Read and result with one running -> idle transition.
	if w.Type == "system" {
		switch agent.SessionState(w.State) {
		case agent.StateRunning:
			if f.startID != "" {
				return false
			}
			f.startID = w.UUID
		case agent.StateIdle:
			if f.result == "" || f.endID != "" || w.UUID == f.startID {
				return false
			}
			f.endID = w.UUID
		default:
			return false
		}
		return true
	}
	if w.Type == "result" {
		if f.readResult == "" || w.Submission != f.submission || !slices.Equal(w.Submissions, []string{f.submission}) ||
			w.APIError != nil || w.Queued != 0 || w.IsError == nil || !*w.IsError || w.Subtype != "error_max_turns" || w.Terminal != "max_turns" {
			return false
		}
		f.result = w.UUID
		return true
	}
	// Claude may put the submission on a thinking frame and emit Read
	// on the next frame of the same assistant message.
	if w.Type == "assistant" {
		if w.Submission != "" && w.Submission != f.submission {
			return false
		}
		if f.binding != "" && w.Message.ID != f.message {
			return false
		}
		if w.Submission == f.submission && f.binding == "" {
			f.message, f.binding = w.Message.ID, w.UUID
		}
	}
	for _, block := range w.Message.Content.Blocks {
		if call := block.ToolUse; call != nil {
			var input claudeBehaviorInput
			f.inherited = w.Submission == ""
			if f.inherited && (f.message == "" || w.Message.ID != f.message || w.UUID == f.binding) {
				return false
			}
			if w.Type != "assistant" || f.readID != "" || call.ID == "" || call.Name != "Read" || f.cwd == "" ||
				json.Unmarshal(call.Input, &input) != nil || !f.validPath(input.FilePath) {
				return false
			}
			f.path = input.FilePath
			f.call, f.readID = w.UUID, call.ID
		}
		if result := block.ToolResult; result != nil {
			if w.Type != "user" || f.readID == "" || result.ToolUseID != f.readID || f.readResult != "" || result.IsError {
				return false
			}
			var content types.Content
			if json.Unmarshal(result.Content, &content) != nil || !strings.Contains(claudeContent(content), "turquoise") {
				return false
			}
			f.readResult = w.UUID
		}
	}
	return true
}

func (f *failureTurn) observe(event agent.Event) bool {
	if f.idle || event.SessionID != f.session || event.EventID == "" || event.Replay != nil {
		return false
	}
	meta, _ := event.Meta["claude"].(map[string]any)
	if meta["parentToolUseId"] != nil || meta["agentId"] != nil {
		return false
	}
	var frame claudeBehaviorFrame
	if n := event.Native; n != nil {
		if n.AgentType != "claude" || json.Unmarshal(n.Raw, &frame.Wire) != nil || !f.native(frame) {
			return false
		}
		if frame.Wire.Type == "result" && !f.completed {
			return false
		}
	}
	_, stateUpdate := event.Payload.(agent.StateUpdatePayload)
	if stateUpdate != (frame.Wire.Type == "system" && frame.Wire.Subtype == "session_state_changed") {
		return false
	}
	switch p := event.Payload.(type) {
	case agent.StateUpdatePayload:
		w := frame.Wire
		source, _ := meta["source"].(map[string]any)
		if w.State != string(p.State) || meta["uuid"] != w.UUID || meta["type"] != w.Type || meta["subtype"] != w.Subtype ||
			meta["nativeState"] != w.State || meta["parent"] != nil || source["sessionId"] != f.session ||
			source["agentId"] != nil || source["toolUseId"] != nil || source["taskId"] != nil ||
			source["associationId"] != nil || source["runId"] != nil {
			return false
		}
		if p.State == agent.StateRunning {
			if p.PreviousState != agent.StateUnknown || p.StopReason != "" || p.Error != nil {
				return false
			}
			return true
		}
		if p.StopReason != "" && p.StopReason != "failed" && p.StopReason != "error" {
			return false
		}
		f.idle = p.State == agent.StateIdle && p.PreviousState == agent.StateRunning && f.projected
		return f.idle
	case agent.ToolCallPayload:
		input, err := json.Marshal(p.RawInput)
		var args claudeBehaviorInput
		submission := meta["userMessageUuid"]
		if submission != f.submission && (!f.inherited || submission != nil) {
			return false
		}
		if f.called || f.readID == "" || meta["type"] != "assistant" || meta["uuid"] != f.call ||
			p.ToolName != "Read" || p.ToolCallID != f.readID || err != nil || json.Unmarshal(input, &args) != nil || args.FilePath != f.path {
			return false
		}
		f.called = true
	case agent.ToolResultPayload:
		if !f.called || f.completed || f.readResult == "" || meta["uuid"] != f.readResult || p.ToolCallID != f.readID || p.Status != "completed" {
			return false
		}
		f.completed = true
	case agent.SessionErrorPayload:
		if f.startID == "" && p.Reason == "native_relationship_gap" {
			return true
		}
		if f.projected || f.result == "" || p.Reason != "native_result_error" || meta["type"] != "result" || meta["uuid"] != f.result ||
			meta["userMessageUuid"] != f.submission || meta["resultSubtype"] != "error_max_turns" || meta["terminalReason"] != "max_turns" {
			return false
		}
		f.projected = true
	}
	return true
}

func (f *failureTurn) validPath(path string) bool {
	// Replay remaps init.cwd but retains the recorded Read argument.
	if f.path != "" {
		return path == f.path
	}
	return path == "sample.txt" || path == filepath.Join(f.cwd, "sample.txt")
}
