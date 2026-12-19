package agentopencode

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventenvelope"
	"github.com/zoumo/agent-sdk-go/client/opencode"
)

func owner(e *opencode.Event) string {
	var data struct {
		SessionID string
		Form      struct{ SessionID string }
	}
	if json.Unmarshal(e.Data, &data) != nil {
		return ""
	}
	id := data.SessionID
	if strings.HasPrefix(e.Type, "form.") && data.Form.SessionID != "" {
		if id != "" && id != data.Form.SessionID {
			return ""
		}
		id = data.Form.SessionID
	}
	if e.Durable != nil && strings.HasPrefix(e.Type, "session.") {
		if id != "" && id != e.Durable.AggregateID {
			return ""
		}
		return e.Durable.AggregateID
	}
	return id
}

func backlogError() error {
	return &agent.Error{Code: agent.ErrorResourceExhausted, Reason: "session_event_backlog", Message: "session event delivery interrupted"}
}

func (s *session) observe() {
	s.stream.ObservationEnded(s.receive())
}

func (s *session) receive() error {
	for {
		select {
		case <-s.lifetime.Done():
			if cause := s.terminationCause(); !errors.Is(cause, context.Canceled) {
				return cause
			}
			return nil
		case <-s.conn.done:
			// The single SSE reader has stopped. Deliver frames already routed to us.
			for len(s.incoming) > 0 {
				if err := s.publish(s.lifetime, <-s.incoming); err != nil {
					return err
				}
			}
			return s.conn.cause
		case e := <-s.incoming:
			if err := s.publish(s.lifetime, e); err != nil {
				return err
			}
		}
	}
}

func (s *session) publish(ctx context.Context, e *opencode.Event) error {
	var events []agent.Event
	id := owner(e)
	item, payload, err := s.project(ctx, e, id)
	if err != nil {
		return err
	}
	if payload != nil {
		event, err := s.source.Event(item, payload, time.Time{}, nil)
		if err != nil {
			return err
		}
		events = append(events, event)
	}
	raw := e.Raw
	if !s.source.Disabled && e.Type == "session.instructions.updated" {
		// Instruction deltas include the rendered additional system prompt.
		var frame map[string]json.RawMessage
		if err := json.Unmarshal(raw, &frame); err != nil {
			return err
		}
		data, err := json.Marshal(map[string]string{"sessionID": id})
		if err != nil {
			return err
		}
		frame["data"] = data
		raw, err = json.Marshal(frame)
		if err != nil {
			return err
		}
	}
	return s.publishBatch(e, id, raw, events)
}

func nativeTime(e *opencode.Event) time.Time {
	if e.Created > 0 {
		return time.UnixMilli(int64(e.Created)).UTC()
	}
	return time.Time{}
}

func (s *session) publishBatch(e *opencode.Event, id string, raw json.RawMessage, events []agent.Event) error {
	events, err := s.source.Batch(raw, events)
	if err != nil {
		return err
	}
	for i := range events {
		if observed := nativeTime(e); !observed.IsZero() {
			events[i].Time = observed
		}
		if events[i].Meta == nil {
			events[i].Meta = s.childMeta(id)
		}
	}
	// Bound unread delivery independently of the SSE reader's per-session buffer.
	return s.deliver(events)
}

func (s *session) deliver(events []agent.Event) error {
	if s.pending.Add(int64(len(events))) > 4096 {
		return backlogError()
	}
	err := s.stream.PublishInteractionBatch(events, &s.mu, func(ref agent.InteractionRef) {
		s.requests[ref].admitted = true
	})
	if err != nil {
		return err
	}
	for _, event := range events {
		if closed, ok := event.Payload.(agent.InteractionClosedPayload); ok {
			s.mu.Lock()
			delete(s.closing, closed.Interaction)
			s.mu.Unlock()
		}
	}
	return nil
}

func (s *session) project(ctx context.Context, e *opencode.Event, id string) (string, agent.Payload, error) {
	switch e.Type {
	case "session.deleted", "session.execution.started", "session.execution.succeeded", "session.execution.failed", "session.execution.interrupted":
		if err := s.expireWork(ctx, e, id); err != nil {
			return "", nil, err
		}
		if id != s.id {
			if e.Type == "session.execution.started" {
				s.childWork[id] = e.ID
			} else {
				delete(s.childWork, id)
			}
			return "", nil, nil
		}
		if e.Type == "session.deleted" {
			return "", nil, nil
		}
		return "", s.execution(e), nil
	case "permission.asked", "form.created":
		return "", s.register(e), nil
	case "permission.replied", "form.replied", "form.cancelled":
		return "", s.settlement(e), nil
	case "session.text.delta", "session.text.ended", "session.reasoning.delta", "session.reasoning.ended", "session.inbox.enqueued":
		item, payload := message(e)
		if id != s.id {
			if item != "" {
				item = eventenvelope.Coordinate(id, item)
			}
			return item, payload, nil
		}
		if _, ok := payload.(agent.UserMessage); ok {
			s.mu.Lock()
			if s.promptID == item {
				s.recorded = true
			}
			s.mu.Unlock()
		}
		return item, payload, nil
	}
	return "", nil, nil
}

func (s *session) execution(e *opencode.Event) agent.Payload {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e.Type == "session.execution.started" && e.ID == s.executionID && e.ID != "" {
		return nil
	}
	p := agent.StateUpdatePayload{PreviousState: s.foregroundLocked()}
	s.executionID = ""
	s.started = 0
	s.attempt = nil
	s.state = agent.StateIdle
	switch e.Type {
	case "session.execution.started":
		s.state = agent.StateRunning
		s.executionID = e.ID
		s.started = e.Created
	case "session.execution.failed":
		p.StopReason = "failed"
		p.Error = &agent.ObservedError{Message: "OpenCode execution failed"}
	case "session.execution.interrupted":
		p.StopReason = "interrupted"
	case "session.execution.succeeded":
		p.StopReason = "succeeded"
	}
	p.SessionStatus = agent.SessionStatus{State: s.foregroundLocked(), Background: []agent.BackgroundWork{}}
	return p
}

func message(e *opencode.Event) (string, agent.Payload) {
	var data struct {
		AssistantMessageID string
		Ordinal            int
		Delta, Text        string
		InboxID            string
		Item               opencode.SessionInboxUser
	}
	if json.Unmarshal(e.Data, &data) != nil {
		return "", nil
	}
	if e.Type == "session.inbox.enqueued" {
		if data.Item.Type != "user" || data.InboxID == "" || data.Item.Payload.Text == "" {
			return "", nil
		}
		return data.InboxID, agent.UserMessage{MessageID: data.InboxID, Content: content(data.Item.Payload.Text)}
	}
	id := data.AssistantMessageID
	if id == "" {
		return "", nil
	}
	item := eventenvelope.Coordinate(id, strconv.Itoa(data.Ordinal))
	switch e.Type {
	case "session.text.delta":
		return "", agent.MessageChunk{MessageID: id, Content: content(data.Delta)}
	case "session.reasoning.delta":
		return "", agent.ThinkingChunk{MessageID: id, Content: content(data.Delta)}
	case "session.reasoning.ended":
		return item, agent.AgentThinking{MessageID: id, Content: content(data.Text)}
	default:
		return item, agent.AgentMessage{MessageID: id, Content: content(data.Text)}
	}
}

func content(text string) []agent.ContentBlock {
	return []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: text}}}
}
