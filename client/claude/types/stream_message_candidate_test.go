// SPDX-License-Identifier: Apache-2.0

package types

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
)

// Keep this experiment out of production. It reduced parse allocations and
// multi-session delivery latency, but single-session input p99 regressed.
func parseCandidate(frame []byte) (Event, error) {
	if event, ok := parseStreamingOrMessage(frame); ok {
		return event, nil
	}
	return ParseEvent(frame)
}

// Record the original bounds while decoding nested views. The previous token
// may end before a colon or comma. Each public Raw needs its own writable copy.
type located[T any] struct {
	value      T
	start, end int64
}

func (v *located[T]) UnmarshalJSONFrom(d *jsontext.Decoder) error {
	v.start = d.InputOffset()
	if err := jsonv2.UnmarshalDecode(d, &v.value); err != nil {
		return err
	}
	v.end = d.InputOffset()
	return nil
}

func (v *located[T]) raw(frame []byte) json.RawMessage {
	return bytes.Clone(bytes.TrimLeft(frame[v.start:v.end], " \t\r\n:,"))
}

// Suppress the recursive UnmarshalJSON methods. The shallower content field
// selects the block-array form. Strings and uncommon blocks use the general codec.
type (
	eventFields   Event
	messageFields Message
	blockMessage  struct {
		messageFields
		Blocks located[[]located[blockFields]] `json:"content"`
	}
)

type blockFields struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

// v2 checks exact names, duplicate members and Unicode throughout the frame,
// including unknown fields. On any error use the general decoder to preserve
// its diagnostics and partial Event, even for malformed nested values.
func parseStreamingOrMessage(frame []byte) (Event, bool) {
	var wire struct {
		eventFields
		Delta   *located[StreamDelta]  `json:"event"`
		Message *located[blockMessage] `json:"message"`
	}
	if err := jsonv2.Unmarshal(frame, &wire); err != nil {
		return Event{}, false
	}
	e := Event(wire.eventFields)
	switch e.Type {
	case "stream_event":
		if wire.Delta == nil {
			return Event{}, false
		}
		e.Stream = &StreamEvent{Event: wire.Delta.raw(frame), Delta: &wire.Delta.value}
		if e.ParentToolUseID != nil {
			parent := *e.ParentToolUseID
			e.Stream.ParentToolUseID = &parent
		}
		e.Raw = bytes.Clone(frame)
		e.Stream.Raw = e.Raw
	case "assistant", "user":
		if wire.Message == nil || wire.Message.value.Blocks.value == nil {
			return Event{}, false
		}
		m := Message(wire.Message.value.messageFields)
		content := &wire.Message.value.Blocks
		m.Content.Blocks = make([]ContentBlock, len(content.value))
		for i := range content.value {
			block := &content.value[i]
			if !block.value.decodeBlock(block.raw(frame), &m.Content.Blocks[i]) {
				return Event{}, false
			}
		}
		m.Content.Raw = content.raw(frame)
		m.Raw = wire.Message.raw(frame)
		if e.Type == "assistant" {
			e.Assistant = &m
		} else {
			e.User = &m
		}
		e.Raw = bytes.Clone(frame)
	default:
		return Event{}, false
	}
	return e, true
}

// The decoder has already validated each RawMessage. Restrict tool payloads
// to the simple shapes here. Nested tool result arrays need validateBlock.
func (f *blockFields) decodeBlock(raw json.RawMessage, b *ContentBlock) bool {
	b.Type, b.Raw = f.Type, raw
	switch f.Type {
	case "text":
		b.Text = &TextBlock{Text: f.Text, Raw: bytes.Clone(raw)}
	case "tool_use":
		if len(f.Input) > 0 && f.Input[0] != '{' {
			return false
		}
		b.ToolUse = &ToolUseBlock{ID: f.ID, Name: f.Name, Input: f.Input, Raw: bytes.Clone(raw)}
	case "tool_result":
		if len(f.Content) > 0 && f.Content[0] != '"' && !bytes.Equal(f.Content, []byte("null")) {
			return false
		}
		b.ToolResult = &ToolResultBlock{ToolUseID: f.ToolUseID, Content: f.Content, IsError: f.IsError, Raw: bytes.Clone(raw)}
	default:
		return false
	}
	return true
}
