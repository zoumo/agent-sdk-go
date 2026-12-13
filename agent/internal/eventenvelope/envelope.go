// Package eventenvelope builds validated adapter-neutral event envelopes.
package eventenvelope

import (
	"crypto/rand"
	"net/url"
	"strings"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/internal/uuidv4"
)

// Envelope owns the fixed adapter-neutral session identity and creates event
// envelopes without interpreting adapter-specific metadata.
type Envelope struct {
	SessionID string
}

func Coordinate(parts ...string) string {
	for index, part := range parts {
		parts[index] = url.QueryEscape(part)
	}
	return strings.Join(parts, ":")
}

func PreviousState(state *agent.SessionState) agent.SessionState {
	if state == nil {
		return agent.StateUnknown
	}
	return *state
}

// Event builds and validates one unified event.
func (e Envelope) Event(
	itemID string,
	payload agent.Payload,
	occurred time.Time,
	meta map[string]any,
) (agent.Event, error) {
	return e.event(uuidv4.New, itemID, payload, occurred, meta)
}

// ReplayEvent builds and validates a retained content envelope.
func (e Envelope) ReplayEvent(itemID string, payload agent.Payload, occurred time.Time, meta map[string]any, source agent.ReplaySource) (agent.Event, error) {
	return e.build(uuidv4.New, itemID, payload, occurred, meta, &source, nil)
}

func (e Envelope) event(
	newID func() (string, error),
	itemID string,
	payload agent.Payload,
	occurred time.Time,
	meta map[string]any,
) (agent.Event, error) {
	return e.build(newID, itemID, payload, occurred, meta, nil, nil)
}

func (e Envelope) build(
	newID func() (string, error), itemID string, payload agent.Payload, occurred time.Time, meta map[string]any, replay *agent.ReplaySource, native *agent.NativeEvent,
) (agent.Event, error) {
	eventID, err := newID()
	if err != nil {
		return agent.Event{}, envelopeError(
			agent.ErrorReasonEventIDFailed,
			"create unified event identity",
			err,
		)
	}
	if occurred.IsZero() {
		occurred = time.Now().UTC()
	}

	switch payload.(type) {
	case agent.MessageChunk, agent.ThinkingChunk, agent.ToolChunkPayload:
		itemID = rand.Text()
	case agent.UserMessage, agent.AgentMessage, agent.AgentThinking, agent.ToolCallPayload, agent.ToolResultPayload:
	default:
		itemID = ""
	}
	event := agent.Event{
		EventID:   eventID,
		SessionID: e.SessionID,
		Time:      occurred,
		ItemID:    itemID,
		Payload:   payload,
		Meta:      meta,
		Replay:    replay,
		Native:    native,
	}
	if err := event.Validate(); err != nil {
		return agent.Event{}, envelopeError(
			agent.ErrorReasonEventInvalid,
			"build unified event",
			err,
		)
	}
	return event, nil
}

func envelopeError(reason, message string, cause error) error {
	return &agent.Error{
		Code:    agent.ErrorUnavailable,
		Reason:  reason,
		Message: message,
		Cause:   cause,
	}
}
