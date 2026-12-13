// Package offline provides synthetic sessions for the unified Agent examples.
package offline

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventenvelope"
)

type exampleProvider struct {
	name     string
	mu       sync.Mutex
	started  bool
	stopped  bool
	done     chan struct{}
	sessions map[string]*exampleSession
}

// NewCore creates an in-memory provider that emits a scripted turn.
func NewCore(name string) agent.Core {
	return &exampleProvider{name: name, done: make(chan struct{}), sessions: make(map[string]*exampleSession)}
}

func (p *exampleProvider) Start(context.Context) (agent.Capabilities, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return agent.Capabilities{}, errors.New("provider stopped")
	}
	p.started = true
	return exampleCapabilities(), nil
}

func (p *exampleProvider) Open(
	_ context.Context,
	options agent.OpenOptions,
) (agent.Session, error) {
	if err := options.Validate(); err != nil {
		return nil, err
	}
	return p.newSession(p.name + "-session")
}

func (p *exampleProvider) Resume(
	_ context.Context,
	options agent.ResumeOptions,
) (agent.Session, error) {
	if err := options.Validate(); err != nil {
		return nil, err
	}
	return p.newSession(options.SessionID)
}

func (p *exampleProvider) Stop(context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.stopped {
		p.stopped = true
		close(p.done)
	}
	return nil
}

func (p *exampleProvider) newSession(
	id string,
) (agent.Session, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.started || p.stopped {
		return nil, errors.New("provider is not active")
	}
	created := newExampleSession(p.name, id)
	p.sessions[id] = created
	return created, nil
}

type exampleSession struct {
	provider string
	id       string
	events   []agent.Event
	next     int
	claimed  bool
	answered bool
	mu       sync.Mutex
	closed   bool
	done     chan struct{}
	close    sync.Once
}

func newExampleSession(
	provider, id string,
) *exampleSession {
	interaction := agent.InteractionRef(provider + "/interaction-1")
	idle := agent.StateIdle
	request := agent.InteractionRequest{
		Kind:       agent.InteractionPermission,
		ToolCallID: provider + "-tool",
		Title:      "Approve synthetic tool",
		Options: []agent.PermissionOption{{
			OptionID: "allow-once",
			Name:     "Allow once",
			Kind:     agent.PermissionAllow,
			Scope:    agent.PermissionScopeOnce,
		}},
	}
	return &exampleSession{
		provider: provider,
		id:       id,
		done:     make(chan struct{}),
		events: []agent.Event{
			exampleEvent(id, 1, "user-1", agent.UserMessage{
				MessageID: "user-1",
				Content:   []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "Explain the change"}}},
			}),
			exampleEvent(id, 2, "", agent.InteractionRequestedPayload{
				Interaction: interaction,
				Request:     request,
				Blocking:    true,
			}),
			exampleEvent(id, 3, "", agent.InteractionClosedPayload{
				Interaction: interaction,
				Outcome:     agent.InteractionAnswered,
				Reason:      "synthetic_answer",
			}),
			exampleEvent(id, 4, "agent-1", agent.AgentMessage{
				MessageID: "agent-1",
				Content: []agent.ContentBlock{
					{Text: &agent.ContentBlockText{Text: "Offline reply for " + provider}},
				},
			}),
			exampleEvent(id, 5, "", agent.StateUpdatePayload{PreviousState: agent.StateUnknown, SessionStatus: agent.SessionStatus{State: idle, Background: []agent.BackgroundWork{}}}),
		},
	}
}

func (s *exampleSession) ID() string { return s.id }

func (s *exampleSession) Capabilities() agent.Capabilities {
	return exampleCapabilities()
}

func exampleCapabilities() agent.Capabilities {
	return agent.Capabilities{
		Prompt: &agent.PromptCapabilities{
			Image: true,
		},
		Permissions: &agent.PermissionCapabilities{
			ApprovalRequest: true,
		},
	}
}

func (s *exampleSession) EffectiveTools() agent.EffectiveTools {
	return agent.EffectiveTools{}
}

func (s *exampleSession) SetConfig(
	ctx context.Context,
	change agent.ConfigChange,
) (agent.ConfigReceipt, error) {
	receipt := exampleConfigNotSent(change)
	if err := change.Validate(); err != nil {
		return receipt, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return receipt, &agent.Error{
			Code:    agent.ErrorClosed,
			Reason:  "session_closed",
			Message: "session is closed",
		}
	}
	if err := ctx.Err(); err != nil {
		return receipt, &agent.Error{
			Code:    agent.ErrorUnavailable,
			Reason:  "set_config_not_sent",
			Message: "session configuration was not sent",
			Cause:   err,
		}
	}
	sent, accepted := true, true
	return agent.ConfigReceipt{
		Change: change,
		Acceptance: agent.Acceptance{
			Sent:           &sent,
			NativeAccepted: &accepted,
		},
	}, nil
}

func exampleConfigNotSent(change agent.ConfigChange) agent.ConfigReceipt {
	sent := false
	return agent.ConfigReceipt{
		Change:     change,
		Acceptance: agent.Acceptance{Sent: &sent},
	}
}

func (s *exampleSession) Events() (agent.EventStream, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errors.New("session closed")
	}
	if s.claimed {
		return nil, errors.New("event stream already claimed")
	}
	s.claimed = true
	return exampleStream{session: s}, nil
}

func (s *exampleSession) StartOrSteer(
	ctx context.Context,
	input agent.Input,
) (agent.InputReceipt, error) {
	receipt, err := s.acceptInput(ctx, input)
	if err != nil {
		return agent.InputReceipt{}, err
	}
	receipt.Result = agent.InputAppliedBestEffort
	return receipt, nil
}

func (s *exampleSession) acceptInput(
	ctx context.Context,
	input agent.Input,
) (agent.InputReceipt, error) {
	if err := input.Validate(); err != nil {
		return agent.InputReceipt{}, err
	}
	if err := ctx.Err(); err != nil {
		return agent.InputReceipt{}, err
	}
	sent := true
	return agent.InputReceipt{
		Submission: s.provider + "-submission",
		Acceptance: agent.Acceptance{Sent: &sent},
	}, nil
}

func (s *exampleSession) Answer(
	ctx context.Context,
	interaction agent.InteractionRef,
	answer agent.Answer,
) (agent.InteractionReceipt, error) {
	if err := ctx.Err(); err != nil {
		return agent.InteractionReceipt{}, err
	}
	if err := agent.ValidateAnswer(agent.InteractionPermission, answer); err != nil {
		return agent.InteractionReceipt{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return agent.InteractionReceipt{}, errors.New("session closed")
	}
	if s.answered {
		return agent.InteractionReceipt{}, errors.New("interaction already answered")
	}
	if interaction != agent.InteractionRef(s.provider+"/interaction-1") {
		return agent.InteractionReceipt{}, errors.New("interaction is not owned by session")
	}
	s.answered = true
	sent := true
	return agent.InteractionReceipt{
		Interaction: interaction,
		Acceptance:  agent.Acceptance{Sent: &sent},
	}, nil
}

func (*exampleSession) Status() agent.SessionStatus {
	return agent.SessionStatus{State: agent.StateIdle, Background: []agent.BackgroundWork{}}
}

func (*exampleSession) CancelBackground(context.Context, *agent.BackgroundCancel) error {
	return &agent.Error{Code: agent.ErrorUnsupported, Message: "background cancellation is unavailable"}
}

func (s *exampleSession) Interrupt(
	context.Context,
	agent.InterruptOptions,
) (agent.InterruptReceipt, error) {
	return agent.InterruptReceipt{Result: agent.InterruptNoActiveWork, Acceptance: agent.Acceptance{Sent: new(false)}}, nil
}

func (s *exampleSession) Close(context.Context) error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.close.Do(func() { close(s.done) })
	return nil
}

func (s *exampleSession) Wait(ctx context.Context) error { return wait(ctx, s.done) }

func (p *exampleProvider) Wait(ctx context.Context) error { return wait(ctx, p.done) }

func wait(ctx context.Context, done <-chan struct{}) error {
	select {
	case <-done:
		return nil
	default:
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type exampleStream struct {
	session *exampleSession
}

func (s exampleStream) Next(context.Context) (agent.Event, error) {
	s.session.mu.Lock()
	defer s.session.mu.Unlock()
	if s.session.next == len(s.session.events) {
		return agent.Event{}, io.EOF
	}
	event := s.session.events[s.session.next]
	s.session.next++
	return event, nil
}

func exampleEvent(
	sessionID string,
	sequence int,
	itemID string,
	payload agent.Payload,
) agent.Event {
	event, err := (eventenvelope.Envelope{SessionID: sessionID}).Event(itemID, payload, time.Date(2026, 11, 8, 0, 0, sequence, 0, time.UTC), nil)
	if err != nil {
		panic(err)
	}
	return event
}
