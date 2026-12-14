package agent

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

type eventJSON struct {
	Work      *WorkEvidence  `json:"work,omitempty"`
	EventID   string         `json:"eventId"`
	SessionID string         `json:"sessionId"`
	Time      time.Time      `json:"time"`
	ItemID    string         `json:"itemId,omitempty"`
	Type      EventType      `json:"type"`
	Payload   Payload        `json:"payload"`
	Meta      map[string]any `json:"_meta,omitempty"`
	Replay    *ReplaySource  `json:"replay,omitempty"`
	Native    *NativeEvent   `json:"native,omitempty"`
}

type eventJSONWire struct {
	Work      *WorkEvidence   `json:"work"`
	EventID   string          `json:"eventId"`
	SessionID string          `json:"sessionId"`
	Time      time.Time       `json:"time"`
	ItemID    string          `json:"itemId"`
	Type      EventType       `json:"type"`
	Payload   json.RawMessage `json:"payload"`
	Meta      map[string]any  `json:"_meta"`
	Replay    *ReplaySource   `json:"replay"`
	Native    json.RawMessage `json:"native"`
}

func (e Event) MarshalJSON() ([]byte, error) {
	if err := e.Validate(); err != nil {
		return nil, err
	}
	payload, err := concretePayload(e.Payload)
	if err != nil {
		return nil, err
	}
	return json.Marshal(eventJSON{
		Work:      e.Work,
		EventID:   e.EventID,
		SessionID: e.SessionID,
		Time:      e.Time,
		ItemID:    e.ItemID,
		Type:      e.Type(),
		Payload:   payload,
		Meta:      e.Meta,
		Replay:    e.Replay,
		Native:    e.Native,
	})
}

func (e *Event) UnmarshalJSON(data []byte) error {
	var wire eventJSONWire
	if err := decodeSingleJSON(data, &wire); err != nil {
		return invalidArgument("invalid_event_json", "decode event: "+err.Error())
	}
	if len(wire.Payload) == 0 || isJSONNull(wire.Payload) {
		return invalidArgument("missing_payload", "event payload is required")
	}
	payload, err := unmarshalPayload(wire.Type, wire.Payload)
	if err != nil {
		return invalidArgument("invalid_event_payload", err.Error())
	}
	var native *NativeEvent
	if wire.Native != nil {
		// The legacy decoder matches native case-insensitively, so this
		// also checks envelopes that carry only an alias.
		if err := checkJSONMemberNames(data, true, "native"); err != nil {
			return invalidArgument("invalid_native_event", "decode native event: "+err.Error())
		}
		if isJSONNull(wire.Native) {
			return invalidArgument("invalid_native_event", "native event must be an object")
		}
		native = new(NativeEvent)
		if err := decodeNativeJSON(wire.Native, native, "agentType", "raw"); err != nil {
			return invalidArgument("invalid_native_event", "decode native event: "+err.Error())
		}
	}
	decoded := Event{
		Work:      wire.Work,
		EventID:   wire.EventID,
		SessionID: wire.SessionID,
		Time:      wire.Time,
		ItemID:    wire.ItemID,
		Payload:   payload,
		Meta:      wire.Meta,
		Replay:    wire.Replay,
		Native:    native,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*e = decoded
	return nil
}

func unmarshalPayload(eventType EventType, data []byte) (Payload, error) {
	switch eventType {
	case EventUserMessage:
		payload, err := unmarshalMessagePayload(data)
		return UserMessage(payload), err
	case EventAgentMessage:
		payload, err := unmarshalMessagePayload(data)
		return AgentMessage(payload), err
	case EventAgentThinking:
		payload, err := unmarshalMessagePayload(data)
		return AgentThinking(payload), err
	case EventAgentMessageChunk:
		payload, err := unmarshalMessagePayload(data)
		return MessageChunk(payload), err
	case EventAgentThinkingChunk:
		payload, err := unmarshalMessagePayload(data)
		return ThinkingChunk(payload), err
	case EventAgentToolCall:
		var payload ToolCallPayload
		if err := decodeSingleJSON(data, &payload); err != nil {
			return nil, err
		}
		return payload, nil
	case EventAgentToolResult:
		var payload ToolResultPayload
		if err := decodeSingleJSON(data, &payload); err != nil {
			return nil, err
		}
		return payload, nil
	case EventAgentToolCallChunk:
		if err := rejectJSONMembers(data, "kind", "toolName", "provider", "title", "phase",
			"inputRepresentation", "rawInput", "rawOutput", "exitCode", "durationMs", "output", "status",
		); err != nil {
			return nil, err
		}
		var payload ToolChunkPayload
		if err := decodeSingleJSON(data, &payload); err != nil {
			return nil, err
		}
		return payload, nil
	case EventSessionStateUpdate:
		var payload StateUpdatePayload
		if err := payload.UnmarshalJSON(data); err != nil {
			return nil, err
		}
		return payload, nil
	case EventSessionError:
		var payload SessionErrorPayload
		if err := decodeSingleJSON(data, &payload); err != nil {
			return nil, err
		}
		return payload, nil
	case EventSessionNativeEvent:
		var payload NativeEventPayload
		if err := decodeNativeJSON(data, &payload, "reason"); err != nil {
			return nil, err
		}
		return payload, nil
	case EventSessionInfoUpdate:
		var payload InfoUpdatePayload
		if err := decodeSingleJSON(data, &payload); err != nil {
			return nil, err
		}
		return payload, nil
	case EventSessionConfigOptionUpdate:
		var payload ConfigOptionUpdatePayload
		if err := decodeSingleJSON(data, &payload); err != nil {
			return nil, err
		}
		return payload, nil
	case EventSessionCommandsUpdate:
		var payload AvailableCommandsUpdatePayload
		if err := decodeSingleJSON(data, &payload); err != nil {
			return nil, err
		}
		return payload, nil
	case EventSessionUsageUpdate:
		var payload UsageUpdatePayload
		if err := payload.UnmarshalJSON(data); err != nil {
			return nil, err
		}
		return payload, nil
	case EventInteractionRequested:
		var payload InteractionRequestedPayload
		if err := decodeSingleJSON(data, &payload); err != nil {
			return nil, err
		}
		return payload, nil
	case EventInteractionClosed:
		var payload InteractionClosedPayload
		if err := decodeSingleJSON(data, &payload); err != nil {
			return nil, err
		}
		return payload, nil
	case EventReplayCompleted:
		var payload ReplayCompletedPayload
		if err := decodeSingleJSON(data, &payload); err != nil {
			return nil, err
		}
		return payload, nil
	default:
		return nil, errors.New("unsupported event type")
	}
}

func decodeNativeJSON(data []byte, target any, names ...string) error {
	if err := checkJSONMemberNames(data, false, names...); err != nil {
		return err
	}
	return decodeSingleJSON(data, target)
}

// checkJSONMemberNames checks one object level of the already parsed event.
// Values such as native.raw and legacy payloads keep their own decoding rules.
func checkJSONMemberNames(data []byte, allowOtherMembers bool, names ...string) error {
	decoder := jsontext.NewDecoder(bytes.NewReader(data), jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true))
	start, err := decoder.ReadToken()
	if err != nil {
		return err
	}
	if start.Kind() != '{' {
		return errors.New("JSON object is required")
	}
	seen := make(map[string]bool, len(names))
	for decoder.PeekKind() != '}' {
		key, err := decoder.ReadToken()
		if err != nil {
			return err
		}
		name := key.String()
		if slices.Contains(names, name) {
			if seen[name] {
				return fmt.Errorf("duplicate JSON member %q", name)
			}
			seen[name] = true
		} else if !allowOtherMembers || slices.ContainsFunc(names, func(known string) bool {
			return strings.EqualFold(name, known)
		}) {
			return fmt.Errorf("unexpected JSON member %q", name)
		}
		if err := decoder.SkipValue(); err != nil {
			return err
		}
	}
	return nil
}

type stateUpdateJSON struct {
	PreviousState SessionState     `json:"previousState"`
	State         *SessionState    `json:"state"`
	Background    []BackgroundWork `json:"background"`
	StopReason    string           `json:"stopReason,omitempty"`
	Error         *ObservedError   `json:"error,omitempty"`
}

func (p StateUpdatePayload) MarshalJSON() ([]byte, error) {
	p.SessionStatus = p.SessionStatus.Clone()
	if p.PreviousState == "" {
		p.PreviousState = StateUnknown
	}
	if err := validatePayload(p); err != nil {
		return nil, err
	}
	return json.Marshal(stateUpdateJSON{
		PreviousState: p.PreviousState, State: &p.State, Background: p.Background,
		StopReason: p.StopReason, Error: p.Error,
	})
}

func (p *StateUpdatePayload) UnmarshalJSON(data []byte) error {
	if err := requireJSONMemberPresence(data, "state"); err != nil {
		return err
	}
	var wire stateUpdateJSON
	if err := decodeSingleJSON(data, &wire); err != nil {
		return err
	}
	if wire.PreviousState == "" {
		return invalidArgument("invalid_previous_session_state", "previousState requires a non-empty state")
	}
	decoded := StateUpdatePayload{
		PreviousState: wire.PreviousState, StopReason: wire.StopReason, Error: wire.Error,
		SessionStatus: SessionStatus{State: StateUnknown, Background: wire.Background},
	}
	if wire.State != nil {
		decoded.State = *wire.State
	}
	if decoded.Background == nil {
		decoded.Background = []BackgroundWork{}
	}
	if err := validatePayload(decoded); err != nil {
		return err
	}
	*p = decoded
	return nil
}

func unmarshalMessagePayload(data []byte) (MessagePayload, error) {
	var payload MessagePayload
	if err := decodeSingleJSON(data, &payload); err != nil {
		return MessagePayload{}, err
	}
	return payload, nil
}

func optionalDynamicJSONMember(data []byte, name string) (*any, error) {
	members, err := jsonMembers(data)
	if err != nil {
		return nil, err
	}
	raw, ok := members[name]
	if !ok {
		return nil, nil
	}
	var value any
	if err := decodeSingleJSON(raw, &value); err != nil {
		return nil, err
	}
	return &value, nil
}
