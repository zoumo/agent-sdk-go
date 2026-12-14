package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"time"
	"unicode/utf8"
)

// EventType identifies the single payload branch carried by an Event.
type EventType string

const (
	EventUserMessage               EventType = "user.message"
	EventAgentMessage              EventType = "agent.message"
	EventAgentThinking             EventType = "agent.thinking"
	EventAgentToolCall             EventType = "agent.tool_call"
	EventAgentToolResult           EventType = "agent.tool_result"
	EventAgentMessageChunk         EventType = "agent.message_chunk"
	EventAgentThinkingChunk        EventType = "agent.thinking_chunk"
	EventAgentToolCallChunk        EventType = "agent.tool_call_chunk"
	EventSessionStateUpdate        EventType = "session.state_update"
	EventSessionError              EventType = "session.error"
	EventSessionNativeEvent        EventType = "session.native_event"
	EventSessionInfoUpdate         EventType = "session.info_update"
	EventSessionConfigOptionUpdate EventType = "session.config_option_update"
	EventSessionCommandsUpdate     EventType = "session.available_commands_update"
	EventSessionUsageUpdate        EventType = "session.usage_update"
	EventInteractionRequested      EventType = "session.interaction_requested"
	EventInteractionClosed         EventType = "session.interaction_closed"
	EventReplayCompleted           EventType = "session.replay_completed"
)

// Payload is a closed event-payload union. Its unexported method prevents
// implementations outside this package.
type Payload interface {
	eventType() EventType
}

type WorkStatus string

const (
	WorkActive   WorkStatus = "active"
	WorkInactive WorkStatus = "inactive"
	WorkTerminal WorkStatus = "terminal"
)

type WorkEvidence struct {
	ID     string     `json:"id,omitempty"`
	Child  bool       `json:"child,omitempty"`
	Status WorkStatus `json:"status,omitempty"`
}

// Event is one adapter-neutral event. EventID identifies this event once;
// it is not an order or a persistent history cursor.
//
//nolint:recvcheck // JSON decoding mutates an event; reads and encoding accept values.
type Event struct {
	EventID   string
	SessionID string
	Time      time.Time
	ItemID    string
	Work      *WorkEvidence
	Payload   Payload
	Meta      map[string]any
	Replay    *ReplaySource
	Native    *NativeEvent
}

// NativeEvent carries the original JSON object received by the adapter.
type NativeEvent struct {
	AgentType string          `json:"agentType"`
	Raw       json.RawMessage `json:"raw"`
}

func (n NativeEvent) Validate() error {
	if n.AgentType == "" {
		return invalidArgument("missing_event_agent_type", "native event agent type is required")
	}
	raw := bytes.TrimLeft(n.Raw, " \t\r\n")
	if len(raw) == 0 || raw[0] != '{' || !utf8.Valid(raw) || !json.Valid(raw) {
		return invalidArgument("invalid_native_event", "native event raw must be a JSON object")
	}
	return nil
}

// Type returns the payload's fixed event type. It is empty when no payload is
// present.
func (e Event) Type() EventType {
	if e.Payload == nil || isNilPayload(e.Payload) {
		return ""
	}
	return e.Payload.eventType()
}

// Validate checks the event envelope, the closed payload branch, and JSON-safe
// extension metadata.
func (e Event) Validate() error {
	if !validUUID(e.EventID) {
		return invalidArgument("invalid_event_id", "event ID must be a UUID")
	}
	if e.SessionID == "" {
		return invalidArgument("missing_session_id", "event session ID is required")
	}
	if e.Time.IsZero() {
		return invalidArgument("missing_event_time", "event time is required")
	}
	if err := validateJSONValue(e.Time); err != nil {
		return invalidArgument("invalid_event_time", "event time is not JSON encodable")
	}
	payload, err := concretePayload(e.Payload)
	if err != nil {
		return err
	}
	if err := validatePayload(payload); err != nil {
		return err
	}
	if e.Type() == EventSessionNativeEvent {
		if e.Native == nil {
			return invalidArgument("missing_native_event", "standalone native event requires a native object")
		}
		if e.Work != nil {
			return invalidArgument("invalid_work_evidence", "standalone native event cannot carry work evidence")
		}
	}
	if e.Native != nil {
		if e.Replay != nil || e.Type() == EventReplayCompleted {
			return invalidArgument("invalid_native_replay", "replay events cannot carry live native evidence")
		}
		if err := e.Native.Validate(); err != nil {
			return err
		}
	}
	if work := e.Work; work != nil {
		switch work.Status {
		case "", WorkActive, WorkInactive, WorkTerminal:
		default:
			return invalidArgument("invalid_work_status", "unknown work status")
		}
		if e.Replay != nil || (work.Status != "" && (work.Child || e.Type() != EventSessionStateUpdate)) ||
			(work.ID == "" && work.Status != WorkInactive) {
			return invalidArgument("invalid_work_evidence", "work evidence does not match the event")
		}
	}
	requiresItem := payloadRequiresItem(payload)
	if requiresItem && e.ItemID == "" {
		return invalidArgument("missing_item_id", "event payload requires an item ID")
	}
	if e.Replay != nil {
		switch payload.(type) {
		case UserMessage, AgentMessage, AgentThinking, ToolCallPayload, ToolResultPayload:
		default:
			return invalidArgument("invalid_replay_content", "replay evidence requires a complete content payload")
		}
		if e.Replay.NativeRecordID == "" || !json.Valid(e.Replay.Native) {
			return invalidArgument("invalid_replay_source", "replay evidence requires native JSON and a record ID")
		}
	}
	if e.Type() == EventReplayCompleted && e.ItemID != "" {
		return invalidArgument("invalid_replay_completion", "replay completion cannot identify a content item")
	}
	if !requiresItem && e.ItemID != "" {
		return invalidArgument("unexpected_item_id", "session event cannot identify a content item")
	}
	if err := validateJSONValue(e.Meta); err != nil {
		return invalidArgument("invalid_meta", "event metadata is not JSON encodable")
	}
	return nil
}

// EventStream is the single-consumer stream for one session.
type EventStream interface {
	// Next returns the next accepted event. io.EOF means normal completion;
	// other errors are stable abnormal termination causes. One stream must not
	// be read concurrently. During replay, a canceled wait terminates replay.
	// After replay succeeds, cancellation only ends the current wait.
	Next(ctx context.Context) (Event, error)
}

func concretePayload(payload Payload) (Payload, error) {
	if payload == nil {
		return nil, invalidArgument("missing_payload", "event payload is required")
	}
	value := reflect.ValueOf(payload)
	if value.Kind() != reflect.Pointer {
		return payload, nil
	}
	if value.IsNil() {
		return nil, invalidArgument("missing_payload", "event payload is required")
	}
	concrete, ok := value.Elem().Interface().(Payload)
	if !ok {
		return nil, invalidArgument("unsupported_payload", "event payload is not supported")
	}
	return concrete, nil
}

func isNilPayload(payload Payload) bool {
	value := reflect.ValueOf(payload)
	return value.Kind() == reflect.Pointer && value.IsNil()
}

func payloadRequiresItem(payload Payload) bool {
	switch payload.(type) {
	case UserMessage,
		AgentMessage,
		AgentThinking,
		ToolCallPayload,
		ToolResultPayload,
		MessageChunk,
		ThinkingChunk,
		ToolChunkPayload:
		return true
	default:
		return false
	}
}

func validUUID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for index := range len(value) {
		switch index {
		case 8, 13, 18, 23:
			if value[index] != '-' {
				return false
			}
		default:
			if !isHex(value[index]) {
				return false
			}
		}
	}
	return true
}

func isHex(value byte) bool {
	return value >= '0' && value <= '9' ||
		value >= 'a' && value <= 'f' ||
		value >= 'A' && value <= 'F'
}
