package agentcodex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/historyreader"
	ct "github.com/zoumo/agent-sdk-go/client/codex/types"
)

func (s *historyScan) deliver(ctx context.Context, entry ct.ThreadItemEntry, pagination map[string]any) error {
	if err := ctx.Err(); err != nil || s.consume == nil {
		return err
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var decoded struct {
		Item map[string]any `json:"item"`
	}
	if err := d.Decode(&decoded); err != nil {
		return err
	}
	id, _ := decoded.Item["id"].(string)
	if id == "" {
		return errors.New("missing Codex history item identity")
	}
	var timestamp *time.Time
	timeSource := "import_observation"
	if ms, ok := entry.CompletedAtMs.Get(); ok {
		timestamp, timeSource = new(time.UnixMilli(ms).UTC()), "completedAtMs"
	} else if ms, ok := entry.StartedAtMs.Get(); ok {
		timestamp, timeSource = new(time.UnixMilli(ms).UTC()), "startedAtMs"
	}
	meta := map[string]any{"atomic": false, "scope": agent.HistoryMainSession, "nativeHome": s.source.NativeHome, "timeSource": timeSource}
	emit := func(p agent.Payload) error {
		m := maps.Clone(meta)
		m["codex"] = map[string]any{"turnId": entry.TurnID, "itemId": id}
		m["pagination"] = maps.Clone(pagination)
		var t *time.Time
		if timestamp != nil {
			t = new(*timestamp)
		}
		return s.consume(ctx, historyreader.Record{
			NativeRecordID: id, NativeParentID: entry.TurnID, ItemID: codexItemID("", entry.TurnID, id),
			Native: bytes.Clone(raw), Time: t, Meta: m, Payload: p,
		})
	}
	item := entry.Item
	switch {
	case item.UserMessage != nil:
		var blocks []agent.ContentBlock
		for _, input := range item.UserMessage.Content {
			if input.Text == nil {
				return errors.New("unsupported retained Codex user content")
			}
			blocks = append(blocks, historyText(input.Text.Text))
		}
		if len(blocks) == 0 {
			return errors.New("empty retained Codex user content")
		}
		return emit(agent.UserMessage{MessageID: id, Content: blocks})
	case item.AgentMessage != nil:
		return emit(agent.AgentMessage{MessageID: id, Content: []agent.ContentBlock{historyText(item.AgentMessage.Text)}, Phase: string(item.AgentMessage.Phase.ValueOr(""))})
	case item.Reasoning != nil:
		parts := item.Reasoning.Content
		meta["reasoningRepresentation"] = "content"
		if len(parts.ValueOr(nil)) == 0 && item.Reasoning.Summary.IsSet() {
			parts = item.Reasoning.Summary
			meta["reasoningRepresentation"] = "summary"
		}
		blocks := []agent.ContentBlock{}
		for _, part := range parts.ValueOr(nil) {
			blocks = append(blocks, historyText(part))
		}
		if len(blocks) == 0 {
			// A retained reasoning item may disclose no text. Keep its identity and raw evidence.
			blocks = append(blocks, historyText(""))
		}
		return emit(agent.AgentThinking{MessageID: id, Content: blocks})
	case item.ContextCompaction != nil:
		s.control = append(s.control, raw)
		return nil
	case item.CommandExecution != nil, item.MCPToolCall != nil, item.DynamicToolCall != nil:
		return emitHistoryTool(item, decoded.Item, emit)
	default:
		return errors.New("unsupported retained Codex item")
	}
}

func historyText(text string) agent.ContentBlock {
	return agent.ContentBlock{Text: &agent.ContentBlockText{Text: text}}
}

// History preserves the stored output's three field states and only emits a
// result when the record contains an actual output. Calls use the stored
// status, including in-progress and declined.
func emitHistoryTool(item ct.ThreadItem, fields map[string]any, emit func(agent.Payload) error) error {
	tool, _ := unifiedCodexTool(item)
	name, _ := fields["tool"].(string)
	input := fields["arguments"]
	outputKey := "result"
	switch {
	case item.CommandExecution != nil:
		name = "commandExecution"
		input = tool.rawInput
		outputKey = "aggregatedOutput"
	case item.DynamicToolCall != nil:
		if name == "" {
			name = "dynamicToolCall"
		}
		outputKey = "contentItems"
	case item.MCPToolCall != nil:
		if name == "" {
			name = "mcpToolCall"
		}
		if fields["error"] != nil {
			outputKey = "error"
			tool.resultStatus = "failed"
		}
	}
	status := nonemptyToolStatus(tool.resultStatus)
	out, present := fields[outputKey]
	coverage := agent.ToolOutput{Availability: "unavailable", Completeness: "unknown"}
	if fields["truncated"] == true {
		coverage.Completeness = "truncated"
	}
	var output *any
	if present {
		output = &out
	}
	if out != nil {
		coverage.Availability = "provided"
	}
	call := agent.ToolCallPayload{
		ToolCallID: tool.id, Kind: tool.kind, ToolName: name, Provider: tool.provider,
		RawInput: input, RawOutput: output, Output: new(coverage),
		ExitCode: tool.exitCode, DurationMs: tool.durationMs, Status: status,
	}
	if out == nil {
		return emit(call)
	}
	// Make result values independent before handing the call to user code.
	result := agent.ToolResultPayload{ToolCallID: tool.id, Kind: tool.kind, ToolName: name, Provider: tool.provider, Output: &coverage, Status: status}
	if tool.exitCode != nil {
		result.ExitCode = new(*tool.exitCode)
	}
	if tool.durationMs != nil {
		result.DurationMs = new(*tool.durationMs)
	}
	if text, ok := out.(string); ok {
		result.Content = []agent.ContentBlock{historyText(text)}
		result.RawOutput = new(any(text))
	} else {
		b, err := json.Marshal(out)
		if err != nil {
			return err
		}
		d := json.NewDecoder(bytes.NewReader(b))
		d.UseNumber()
		var detached any
		if err := d.Decode(&detached); err != nil {
			return err
		}
		result.RawOutput = &detached
	}
	if err := emit(call); err != nil {
		return err
	}
	return emit(result)
}
