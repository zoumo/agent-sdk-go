package agentclaude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strconv"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventenvelope"
	"github.com/zoumo/agent-sdk-go/agent/internal/historyreader"
	"github.com/zoumo/agent-sdk-go/client/claude"
)

type retainedTool struct {
	identity  claudeToolIdentity
	completed bool
}

type retainedTools map[string]retainedTool

func (tools retainedTools) deliver(ctx context.Context, m claude.SessionMessage, consume historyreader.Consume) error {
	emit := func(ctx context.Context, r historyreader.Record) error {
		r.Native = bytes.Clone(m.Raw)
		return consume(ctx, r)
	}
	if m.Type != "user" {
		return tools.deliverBlocks(ctx, m, emit)
	}

	// Stage just this record's validated blocks. Replay must still deliver the
	// accepted prefix before returning a later block's conversion error.
	var records []historyreader.Record
	var texts []string
	blockErr := tools.deliverBlocks(ctx, m, func(_ context.Context, r historyreader.Record) error {
		records = append(records, r)
		if msg, ok := r.Payload.(agent.UserMessage); ok {
			texts = append(texts, msg.Content[0].Text.Text)
		}
		return nil
	})
	meta := retainedUserMeta(m.Raw, texts)
	for _, r := range records {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, ok := r.Payload.(agent.UserMessage); ok {
			maps.Copy(r.Meta["claude"].(map[string]any), meta)
		}
		if err := emit(ctx, r); err != nil {
			return err
		}
	}
	return blockErr
}

func (tools retainedTools) deliverBlocks(ctx context.Context, m claude.SessionMessage, consume historyreader.Consume) error {
	var message map[string]json.RawMessage
	if json.Unmarshal(m.Message, &message) != nil || rawString(message, "role") != m.Type {
		return errors.New("claude: invalid retained message role")
	}
	var blocks []map[string]json.RawMessage
	content := message["content"]
	if _, ok := visibleString(content); ok {
		blocks = []map[string]json.RawMessage{{"type": json.RawMessage(`"text"`), "text": content}}
	} else if json.Unmarshal(content, &blocks) != nil || blocks == nil {
		return errors.New("claude: invalid retained message content")
	}

	var at *time.Time
	if m.Timestamp != nil {
		timestamp, err := time.Parse(time.RFC3339Nano, *m.Timestamp)
		if err != nil || timestamp.IsZero() {
			return errors.New("claude: invalid retained timestamp")
		}
		at = &timestamp
	}
	response := rawString(message, "id")
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(m.Raw, &envelope); err != nil {
		return err
	}
	if m.Type == "assistant" {
		aborted, err := retainedFlag(envelope, "aborted")
		if err != nil || aborted {
			return errors.New("claude: incomplete retained assistant record")
		}
	}
	frameIndex, coordinate := retainedCoordinate(envelope, "apiBlockIndex")
	parent := rawString(envelope, "parent_tool_use_id")
	agentID, err := retainedAgentID(envelope)
	if err != nil {
		return err
	}
	projectEvidence := "unavailable"
	if _, ok := envelope["cwd"]; ok {
		projectEvidence = "matched"
	}
	for ordinal, block := range blocks {
		if err := ctx.Err(); err != nil {
			return err
		}
		record := historyreader.Record{NativeRecordID: m.UUID, ItemID: blockItemID(m.UUID, ordinal)}
		record.Meta = map[string]any{"atomic": false, "nativeProjectEvidence": projectEvidence, "timeSource": "import_observation"}
		native := map[string]any{"uuid": m.UUID, "ordinal": ordinal}
		record.Meta["claude"] = native
		if parent != "" {
			native["parentToolUseId"] = parent
		}
		if agentID != "" {
			native["agentId"] = agentID
		}
		if response != "" {
			native["responseId"] = response
		}
		if m.ParentUUID != nil {
			record.NativeParentID = *m.ParentUUID
		}
		if at != nil {
			record.Time = new(*at)
			record.Meta["timeSource"] = "native_record"
			record.Meta["nativeTime"] = at.Format(time.RFC3339Nano)
		}
		kind := rawString(block, "type")
		switch kind {
		case "redacted_thinking":
			if m.Type != "assistant" {
				return errors.New("claude: invalid redacted thinking role")
			}
			continue
		case "text", "thinking":
			if kind == "thinking" && m.Type != "assistant" {
				return errors.New("claude: invalid retained thinking role")
			}
			if m.Type == "assistant" {
				index, known, err := retainedIndex(block, frameIndex, coordinate, ordinal)
				if err != nil {
					return err
				}
				if known {
					native["blockIndex"] = index
				}
				if known && response != "" {
					key := claudeBlockKey{parent: parent, response: response, index: index}
					record.ItemID = key.itemID()
				} else {
					record.ItemID = eventenvelope.Coordinate("retained", parent, m.UUID, strconv.Itoa(ordinal))
				}
			}
			payload, err := retainedText(m.Type, record.ItemID, block)
			if err != nil {
				return err
			}
			if payload == nil {
				continue
			}
			record.Payload = payload
		case "tool_use":
			p, err := tools.call(m.Type, parent, block)
			if err != nil {
				return err
			}
			native["toolUseId"] = p.ToolCallID
			record.ItemID, record.Payload = toolItemID(parent, p.ToolCallID), p
		case "tool_result":
			p, err := tools.result(m.Type, parent, block)
			if err != nil {
				return err
			}
			native["toolUseId"] = p.ToolCallID
			record.ItemID, record.Payload = toolItemID(parent, p.ToolCallID), p
		default:
			return errors.New("claude: unsupported retained content block")
		}
		if err := consume(ctx, record); err != nil {
			return err
		}
	}
	return nil
}

func retainedAgentID(envelope map[string]json.RawMessage) (string, error) {
	agentID := ""
	for _, name := range []string{"agentId", "agent_id"} {
		raw, present := envelope[name]
		if !present {
			continue
		}
		raw = bytes.TrimSpace(raw)
		if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
			continue
		}
		value, ok := visibleString(raw)
		if !ok {
			return "", errors.New("claude: invalid retained agent id")
		}
		if value == "" {
			continue
		}
		if agentID != "" && agentID != value {
			return "", errors.New("claude: conflicting retained agent id")
		}
		agentID = value
	}
	return agentID, nil
}

// A transcript record has one user identity but still emits one event per
// visible block. Only the count belongs in JSON metadata. Keep the ordered
// texts private and immutable so projections cannot mutate sibling events.
type retainedUserRecord struct {
	TextBlocks int `json:"textBlocks"`
	texts      []string
}

func (r retainedUserRecord) UserContent() []agent.ContentBlock {
	content := make([]agent.ContentBlock, len(r.texts))
	for i, text := range r.texts {
		content[i].Text = &agent.ContentBlockText{Text: text}
	}
	return content
}

func retainedUserMeta(raw json.RawMessage, texts []string) map[string]any {
	meta := make(map[string]any)
	var env struct {
		IsSynthetic bool `json:"isSynthetic"`
		Origin      struct {
			Kind string `json:"kind"`
		} `json:"origin"`
		UserMessageUUID string `json:"user_message_uuid"`
	}
	if json.Unmarshal(raw, &env) == nil {
		if env.IsSynthetic {
			meta["isSynthetic"] = true
		}
		if env.Origin.Kind != "" {
			meta["originKind"] = env.Origin.Kind
			if env.Origin.Kind == "local_command_run" || env.Origin.Kind == "command" {
				meta["isCommandReplay"] = true
			}
		}
		if env.UserMessageUUID != "" {
			meta["clientId"] = env.UserMessageUUID
			meta["userMessageUuid"] = env.UserMessageUUID
		}
	}
	for _, text := range texts {
		if agent.IsClaudeInterruptPlaceholder(text) {
			meta["isInterrupt"] = true
		}
		if isClaudeCommandText(text) {
			meta["isCommandReplay"] = true
		}
	}
	if len(texts) > 1 {
		meta["userRecord"] = retainedUserRecord{TextBlocks: len(texts), texts: texts}
	}
	return meta
}

func retainedText(role, id string, block map[string]json.RawMessage) (agent.Payload, error) {
	kind, text, ok := visibleBlockText(block)
	if !ok {
		_, signed := visibleString(block["signature"])
		if kind == "thinking" && signed && (block["thinking"] == nil || bytes.Equal(block["thinking"], []byte("null"))) {
			return nil, nil
		}
		return nil, errors.New("claude: invalid retained block text")
	}
	if text == "" {
		return nil, nil
	}
	p := agent.MessagePayload{
		MessageID: id,
		Content:   []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: text}}},
	}
	switch {
	case kind == "thinking":
		return agent.AgentThinking(p), nil
	case role == "user":
		return agent.UserMessage(p), nil
	default:
		return agent.AgentMessage(p), nil
	}
}

// JSONL records can carry the base index on the envelope, individual block
// indices, or neither in older histories. Reject contradictory coordinates.
func retainedCoordinate(fields map[string]json.RawMessage, name string) (int, claudeCoordinateState) {
	raw, present := fields[name]
	if !present {
		return 0, coordinateMissing
	}
	index, ok := nonNegativeIndex(json.Number(raw))
	if !ok {
		return 0, coordinateInvalid
	}
	return index, coordinateValid
}

func retainedIndex(block map[string]json.RawMessage, base int, frame claudeCoordinateState, ordinal int) (int, bool, error) {
	index, known := 0, false
	if frame == coordinateInvalid || (frame == coordinateValid && base+ordinal < base) {
		return 0, false, errors.New("claude: invalid retained frame coordinate")
	}
	if frame == coordinateValid {
		index, known = base+ordinal, true
	}
	for _, field := range []string{"apiBlockIndex", "index"} {
		n, state := retainedCoordinate(block, field)
		if state == coordinateInvalid || (state == coordinateValid && known && n != index) {
			return 0, false, errors.New("claude: invalid or conflicting retained block coordinate")
		}
		if state == coordinateValid {
			index, known = n, true
		}
	}
	return index, known, nil
}

func (tools retainedTools) call(role, parent string, block map[string]json.RawMessage) (agent.ToolCallPayload, error) {
	var p agent.ToolCallPayload
	id, name := rawString(block, "id"), rawString(block, "name")
	raw, present := block["input"]
	_, exists := tools[toolItemID(parent, id)]
	if role != "assistant" || id == "" || name == "" || !present || exists {
		return p, errors.New("claude: invalid or duplicate retained tool call")
	}
	input, err := decodeJSON(raw)
	if err != nil {
		return p, err
	}
	identity := identifyClaudeTool(name)
	tools[toolItemID(parent, id)] = retainedTool{identity: identity}
	return agent.ToolCallPayload{
		ToolCallID: id, ToolName: name, Kind: identity.kind, Provider: identity.provider,
		RawInput: input, Status: "unknown",
	}, nil
}

func (tools retainedTools) result(role, parent string, block map[string]json.RawMessage) (agent.ToolResultPayload, error) {
	var p agent.ToolResultPayload
	id := rawString(block, "tool_use_id")
	call, exists := tools[toolItemID(parent, id)]
	if role != "user" || !exists || call.completed {
		return p, errors.New("claude: missing call or duplicate retained tool result")
	}
	isError, err := retainedFlag(block, "is_error")
	if err != nil {
		return p, err
	}
	truncated, err := retainedFlag(block, "truncated")
	if err != nil {
		return p, err
	}
	raw, present := block["content"]
	content, provided, err := toolResultContent(raw)
	if err != nil {
		return p, err
	}
	output := &agent.ToolOutput{Availability: "unavailable", Completeness: "unknown"}
	p = agent.ToolResultPayload{
		ToolCallID: id, ToolName: call.identity.toolName, Kind: call.identity.kind, Provider: call.identity.provider,
		Content: content, Output: output, Status: "completed",
	}
	if isError {
		p.Status = "failed"
	}
	if present {
		value, err := decodeJSON(raw)
		if err != nil {
			return p, err
		}
		p.RawOutput = &value
	}
	if provided {
		output.Availability, output.Completeness = "provided", "retained"
	}
	if truncated {
		output.Completeness = "truncated"
		if text, ok := visibleString(raw); ok {
			output.Truncation = &agent.Truncation{RetainedBytes: int64(len(text))}
		}
	}
	call.completed = true
	tools[toolItemID(parent, id)] = call
	return p, nil
}

func retainedFlag(block map[string]json.RawMessage, key string) (bool, error) {
	switch string(block[key]) {
	case "", "false":
		return false, nil
	case "true":
		return true, nil
	default:
		return false, errors.New("claude: invalid retained flag " + key)
	}
}
