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
	item := parseThreadItem(entry.Item)
	if item.id == "" {
		return errors.New("missing Codex history item identity")
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	timestamp, timeSource := historyItemTime(entry, item.itemHeader)
	meta := map[string]any{"atomic": false, "scope": agent.HistoryMainSession, "nativeHome": s.source.NativeHome, "timeSource": timeSource}
	emit := func(p agent.Payload) error {
		m := maps.Clone(meta)
		m["codex"] = map[string]any{"turnId": entry.TurnID, "itemId": item.id}
		m["pagination"] = maps.Clone(pagination)
		var t *time.Time
		if timestamp != nil {
			t = new(*timestamp)
		}
		return s.consume(ctx, historyreader.Record{
			NativeRecordID: item.id, NativeParentID: entry.TurnID, ItemID: codexItemID("", entry.TurnID, item.id),
			Native: bytes.Clone(raw), Time: t, Meta: m, Payload: p,
		})
	}
	switch item.nativeType {
	case "userMessage":
		if item.unsupportedInput != nil {
			return errors.New("unsupported retained Codex user content")
		}
		if len(item.textContent) == 0 {
			return errors.New("empty retained Codex user content")
		}
		return emit(item.textMessage())
	case "agentMessage":
		return emit(item.textMessage())
	case "reasoning":
		parts := item.reasoningContent.ValueOr(nil)
		meta["reasoningRepresentation"] = "content"
		if len(parts) == 0 && item.reasoningSummary.IsSet() {
			parts = item.reasoningSummary.ValueOr(nil)
			meta["reasoningRepresentation"] = "summary"
		}
		if len(parts) == 0 {
			parts = []string{""}
		}
		return emit(thinkingMessage(item.id, parts))
	case "contextCompaction":
		s.control = append(s.control, raw)
		return nil
	case "commandExecution", "mcpToolCall", "dynamicToolCall":
		return emitHistoryTool(item, emit)
	default:
		return errors.New("unsupported retained Codex item")
	}
}

func historyItemTime(entry ct.ThreadItemEntry, item itemHeader) (*time.Time, string) {
	if ms, ok := entry.CompletedAtMs.Get(); ok {
		return new(time.UnixMilli(ms).UTC()), "completedAtMs"
	}
	if ms, ok := entry.StartedAtMs.Get(); ok {
		return new(time.UnixMilli(ms).UTC()), "startedAtMs"
	}
	if ms, ok := item.completedAtMs.Get(); ok && !entry.CompletedAtMs.IsSet() {
		return new(time.UnixMilli(ms).UTC()), "completedAtMs"
	}
	if ms, ok := item.startedAtMs.Get(); ok && !entry.StartedAtMs.IsSet() {
		return new(time.UnixMilli(ms).UTC()), "startedAtMs"
	}
	return nil, "import_observation"
}

func emitHistoryTool(item parsedThreadItem, emit func(agent.Payload) error) error {
	tool := item.tool
	name := tool.name
	if name == "" {
		name = item.nativeType
	}
	input := tool.rawInput
	if raw, ok := input.(json.RawMessage); ok {
		var err error
		input, err = historyJSONValue(raw)
		if err != nil {
			return err
		}
	}
	status := nonemptyToolStatus(tool.resultStatus)
	rawOutput := tool.rawOutput
	if tool.mcpError != nil {
		rawOutput = anyValuePointer(*tool.mcpError)
		if status != "in_progress" {
			status = "failed"
		}
	}
	coverage := agent.ToolOutput{Availability: "unavailable", Completeness: "unknown"}
	if tool.truncated {
		coverage.Completeness = "truncated"
	}
	call := agent.ToolCallPayload{
		ToolCallID: item.id, Kind: tool.kind, ToolName: name, Provider: tool.provider,
		RawInput: input, RawOutput: rawOutput, Output: new(coverage),
		ExitCode: tool.exitCode, DurationMs: tool.durationMs, Status: status,
	}
	if rawOutput == nil || *rawOutput == nil {
		return emit(call)
	}
	coverage.Availability = "provided"
	*call.Output = coverage
	result := agent.ToolResultPayload{
		ToolCallID: item.id, Kind: tool.kind, ToolName: name, Provider: tool.provider,
		Content: tool.content, Output: &coverage, Status: status,
	}
	if tool.exitCode != nil {
		result.ExitCode = new(*tool.exitCode)
	}
	if tool.durationMs != nil {
		result.DurationMs = new(*tool.durationMs)
	}
	if output, ok := (*rawOutput).(string); ok {
		result.RawOutput = anyValuePointer(output)
	} else {
		encoded, err := json.Marshal(*rawOutput)
		if err != nil {
			return err
		}
		callValue, err := historyJSONValue(encoded)
		if err != nil {
			return err
		}
		resultValue, err := historyJSONValue(encoded)
		if err != nil {
			return err
		}
		call.RawOutput, result.RawOutput = &callValue, &resultValue
	}
	if err := emit(call); err != nil {
		return err
	}
	return emit(result)
}

func historyJSONValue(raw []byte) (any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	err := decoder.Decode(&value)
	return value, err
}
