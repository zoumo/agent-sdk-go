package eventenvelope

import (
	"bytes"
	"encoding/json"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/internal/uuidv4"
)

// NativeSource projects one receive at a time. The adapter owns session routing
// and invokes Batch after business filtering, immediately before batch delivery.
type NativeSource struct {
	Envelope
	AgentType string
	Disabled  bool
	ReportGap func(sessionID string, meta map[string]any)
}

// NativeGap is a conversion marker. Batch consumes it before publishing any
// events, consolidating gaps from different parts of the same native input.
func NativeGap(occurred time.Time, meta map[string]any) agent.Event {
	return agent.Event{
		Time:    occurred,
		Meta:    meta,
		Payload: agent.NativeEventPayload{Reason: agent.NativeEventUnsupported},
	}
}

// Batch takes ownership of the event slice. It copies raw only if it will be
// delivered. A nil raw denotes work without a live receive, such as history.
func (s NativeSource) Batch(raw json.RawMessage, events []agent.Event) ([]agent.Event, error) {
	var gap agent.Event
	business := events[:0]
	for _, event := range events {
		if event.Type() == agent.EventSessionNativeEvent {
			if gap.Payload == nil {
				gap = event
			}
			continue
		}
		business = append(business, event)
	}
	clear(events[len(business):])
	if gap.Payload != nil && s.ReportGap != nil {
		s.ReportGap(s.SessionID, gap.Meta)
	}
	if s.Disabled || raw == nil {
		return business, nil
	}

	native := &agent.NativeEvent{AgentType: s.AgentType, Raw: bytes.Clone(raw)}
	if gap.Payload == nil && len(business) == 1 {
		if err := native.Validate(); err != nil {
			return nil, envelopeError(agent.ErrorReasonEventInvalid, "attach native event", err)
		}
		business[0].Native = native
		return business, nil
	}

	reason := agent.NativeEventExpanded
	occurred := gap.Time
	switch {
	case gap.Payload != nil:
		reason = agent.NativeEventUnsupported
	case len(business) == 0:
		reason = agent.NativeEventConsumed
	default:
		occurred = business[0].Time
	}
	event, err := s.build(uuidv4.New, "", agent.NativeEventPayload{Reason: reason}, occurred, gap.Meta, nil, native)
	if err != nil {
		return nil, err
	}
	return append([]agent.Event{event}, business...), nil
}
