package agentpi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/historyreader"
	"github.com/zoumo/agent-sdk-go/client/pi"
)

type historyMessage struct {
	Role       string
	Content    json.RawMessage
	Timestamp  *int64
	ToolCallID string
	ToolName   string
	IsError    *bool
	DurationMs *float64
}

type historyBlock struct {
	Type      string
	Text      *string
	Thinking  *string
	Data      *string
	MIMEType  string
	ID        string
	Name      string
	Arguments json.RawMessage
}

// Only calls on this parent chain can identify a result. A completed call ID
// stays in the map with an empty name to reject duplicate calls and results.
type historyCalls map[string]string

func (m *historyMessage) deliver(ctx context.Context, e *pi.Entry, calls historyCalls, consume historyreader.Consume) error {
	var occurred *time.Time
	if m.Timestamp != nil {
		occurred = new(time.UnixMilli(*m.Timestamp).UTC())
	} else if e.Timestamp != "" {
		t, err := time.Parse(time.RFC3339Nano, e.Timestamp)
		if err != nil {
			return fmt.Errorf("pi: invalid timestamp at %q: %w", e.ID, err)
		}
		occurred = &t
	}
	emit := func(index int, payload agent.Payload) error {
		item := e.ID
		native := map[string]any{"entryId": e.ID}
		if index >= 0 {
			item = blockID(e.ID, index)
			native["blockIndex"] = index
		}
		switch tool := payload.(type) {
		case agent.ToolCallPayload:
			native["toolCallId"] = tool.ToolCallID
		case agent.ToolResultPayload:
			native["toolCallId"] = tool.ToolCallID
		}
		r := historyreader.Record{NativeRecordID: e.ID, ItemID: item, Payload: payload, Native: bytes.Clone(e.Raw)}
		r.Meta = map[string]any{"pi": native}
		if e.ParentID != nil {
			r.NativeParentID = *e.ParentID
		}
		if occurred != nil {
			r.Time = new(*occurred)
		}
		return consume(ctx, r)
	}
	switch m.Role {
	case "user":
		if len(m.Content) > 0 && m.Content[0] == '"' {
			var text string
			if err := json.Unmarshal(m.Content, &text); err != nil {
				return err
			}
			return emit(-1, agent.UserMessage{MessageID: e.ID, Content: textContent(text)})
		}
		blocks, err := retainedContent(m.Content)
		if err != nil || len(blocks) == 0 {
			return fmt.Errorf("pi: invalid retained user content at %q", e.ID)
		}
		return emit(-1, agent.UserMessage{MessageID: e.ID, Content: blocks})
	case "assistant":
		var blocks []historyBlock
		if err := json.Unmarshal(m.Content, &blocks); err != nil || len(blocks) == 0 {
			return fmt.Errorf("pi: invalid retained assistant content at %q", e.ID)
		}
		for i, b := range blocks {
			id := blockID(e.ID, i)
			var payload agent.Payload
			switch {
			case b.Type == "text" && b.Text != nil:
				payload = agent.AgentMessage{MessageID: id, Content: textContent(*b.Text)}
			case b.Type == "thinking" && b.Thinking != nil:
				payload = agent.AgentThinking{MessageID: id, Content: textContent(*b.Thinking)}
			case b.Type == "toolCall":
				call, err := calls.record(b)
				if err != nil {
					return err
				}
				payload = call
			default:
				return fmt.Errorf("pi: unsupported retained assistant block %q at %q", b.Type, id)
			}
			if err := emit(i, payload); err != nil {
				return err
			}
		}
		return nil
	case "toolResult":
		result, err := calls.result(m)
		if err != nil {
			return err
		}
		return emit(-1, result)
	default:
		return fmt.Errorf("pi: unsupported retained message role %q at %q", m.Role, e.ID)
	}
}

func retainedContent(raw json.RawMessage) ([]agent.ContentBlock, error) {
	var blocks []historyBlock
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return nil, err
	}
	content := make([]agent.ContentBlock, 0, len(blocks))
	for _, b := range blocks {
		switch {
		case b.Type == "text" && b.Text != nil:
			content = append(content, textContent(*b.Text)...)
		case b.Type == "image" && b.Data != nil:
			content = append(content, agent.ContentBlock{Image: &agent.ContentBlockImage{Data: *b.Data, MIMEType: b.MIMEType}})
		default:
			return nil, fmt.Errorf("pi: unsupported retained content block %q", b.Type)
		}
	}
	return content, nil
}

func (calls historyCalls) record(b historyBlock) (agent.ToolCallPayload, error) {
	kind, provider, known := piToolIdentity(b.Name)
	_, duplicate := calls[b.ID]
	if !known || b.ID == "" || duplicate || len(b.Arguments) == 0 || b.Arguments[0] != '{' {
		return agent.ToolCallPayload{}, fmt.Errorf("pi: invalid retained tool call %q (%q)", b.ID, b.Name)
	}
	calls[b.ID] = b.Name
	return agent.ToolCallPayload{ToolCallID: b.ID, ToolName: b.Name, Kind: kind, Provider: provider, RawInput: b.Arguments, Status: "unknown"}, nil
}

func (calls historyCalls) result(m *historyMessage) (agent.ToolResultPayload, error) {
	if m.ToolName == "" || calls[m.ToolCallID] != m.ToolName || m.IsError == nil {
		return agent.ToolResultPayload{}, errors.New("pi: retained tool result lacks a matching call or outcome")
	}
	calls[m.ToolCallID] = ""
	kind, provider, _ := piToolIdentity(m.ToolName)
	result := agent.ToolResultPayload{
		ToolCallID: m.ToolCallID, ToolName: m.ToolName, Kind: kind, Provider: provider, DurationMs: m.DurationMs, Status: "completed",
	}
	if *m.IsError {
		result.Status = "failed"
	}
	if m.Content != nil {
		result.RawOutput = new(any)
		if string(m.Content) != "null" {
			*result.RawOutput = m.Content
			blocks, err := retainedContent(m.Content)
			if err != nil {
				return agent.ToolResultPayload{}, err
			}
			result.Content = blocks
		}
	}
	return result, nil
}
