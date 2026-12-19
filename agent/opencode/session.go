package agentopencode

import (
	"context"
	"crypto/rand"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/corelease"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventenvelope"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventstream"
	"github.com/zoumo/agent-sdk-go/agent/internal/sessionstatus"
	"github.com/zoumo/agent-sdk-go/agent/internal/telemetry"
	"github.com/zoumo/agent-sdk-go/client/opencode"
)

type session struct {
	core       *Core
	conn       *connection
	id, dir    string
	tools      agent.EffectiveTools
	registered []string
	source     eventenvelope.NativeSource
	stream     *eventstream.Stream
	incoming   chan *opencode.Event
	pending    atomic.Int64
	lifetime   context.Context
	cancel     context.CancelCauseFunc
	mu         sync.Mutex
	state      agent.SessionState
}

func newSession(c *Core, conn *connection, id string, cfg *configuration) *session {
	lifetime, cancel := context.WithCancelCause(context.Background())
	s := &session{
		core:     c,
		conn:     conn,
		id:       id,
		dir:      cfg.request.Location.Directory,
		tools:    cfg.tools,
		lifetime: lifetime,
		cancel:   cancel,
		state:    agent.StateIdle,
		incoming: make(chan *opencode.Event, 256),
		source: eventenvelope.NativeSource{
			Envelope:  eventenvelope.Envelope{SessionID: id},
			AgentType: "opencode",
			Disabled:  cfg.disableNative,
			ReportGap: c.telemetry.RecordMappingGap,
		},
	}
	s.stream = eventstream.New(eventstream.Hooks{
		BeginClose: func(end eventstream.End) {
			s.cancel(end.Cause)
			conn.detach(id)
		},
		CloseNative:        s.closeNative,
		Release:            func() { c.leases.SessionClosed(s) },
		PreparePublication: c.telemetry.PreparePublication,
	})
	return s
}

func (s *session) ID() string                           { return s.id }
func (s *session) Capabilities() agent.Capabilities     { return capabilities() }
func (s *session) EffectiveTools() agent.EffectiveTools { return s.tools }

func (s *session) Status() agent.SessionStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.state
	if s.lifetime.Err() != nil {
		state = agent.StateUnknown
	}
	return agent.SessionStatus{State: state, Background: []agent.BackgroundWork{}}
}

func (s *session) Events() (agent.EventStream, error) {
	reader, err := s.stream.Claim()
	if err != nil {
		return nil, err
	}
	return &eventReader{reader, &s.pending}, nil
}

type eventReader struct {
	agent.EventStream
	pending *atomic.Int64
}

func (r *eventReader) Next(ctx context.Context) (agent.Event, error) {
	e, err := r.EventStream.Next(ctx)
	if err == nil {
		r.pending.Add(-1)
	}
	return e, err
}

func (s *session) Close(ctx context.Context) error {
	ctx, op := s.core.telemetry.Begin(ctx, telemetry.Close)
	reused, err := s.stream.Close(ctx)
	op.EndLifecycle(reused, err)
	return err
}

func (s *session) Wait(ctx context.Context) error {
	return corelease.Wait(ctx, s.stream.Done(), s.stream.Err)
}

func (s *session) StartOrSteer(ctx context.Context, input agent.Input) (receipt agent.InputReceipt, err error) {
	ctx, op := s.core.telemetry.BeginSubmission(ctx)
	defer func() { op.End(receipt, err) }()
	if err := input.Validate(); err != nil {
		return receipt, err
	}
	var text strings.Builder
	for _, block := range input.Content {
		if block.Text == nil {
			return receipt, unsupported(agent.ErrorReasonContentBlockUnsupported)
		}
		if block.Text.Annotations != nil {
			return receipt, unsupported(agent.ErrorReasonTextAnnotationsUnsupported)
		}
		text.WriteString(block.Text.Text)
	}
	if s.lifetime.Err() != nil {
		return receipt, &agent.Error{Code: agent.ErrorClosed, Reason: agent.ErrorReasonSessionClosed}
	}
	if err := ctx.Err(); err != nil {
		return receipt, err
	}
	op.AfterAdmission(ctx)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(s.lifetime, cancel) //nolint:contextcheck // Both Close and the caller cancel the request.
	defer stop()
	id := "msg_" + rand.Text()
	delivery := opencode.SessionInboxDeliverySteer
	item, err := s.conn.client.Prompt(ctx, s.id, &opencode.SessionPromptRequest{ID: &id, Text: text.String(), Delivery: &delivery})
	if err != nil {
		cause := nativeError("prompt_failed", err)
		if agent.CodeOf(cause) == agent.ErrorNativeRejected {
			receipt.Acceptance = agent.Acceptance{Sent: new(true), NativeAccepted: new(false)}
			return receipt, cause
		}
		receipt.Submission = id
		return receipt, &agent.Error{Code: agent.ErrorOutcomeUnknown, Reason: "prompt_outcome_unknown", Cause: err}
	}
	return agent.InputReceipt{Submission: item.ID, Result: agent.InputApplied, Acceptance: agent.Acceptance{Sent: new(true), NativeAccepted: new(true), NativeRecorded: new(true)}}, nil
}

func (s *session) CancelBackground(context.Context, *agent.BackgroundCancel) error {
	return sessionstatus.UnsupportedCancel()
}

func (s *session) Answer(context.Context, agent.InteractionRef, agent.Answer) (agent.InteractionReceipt, error) {
	return agent.InteractionReceipt{}, unsupported(agent.ErrorReasonUnsupportedAnswer)
}

func (s *session) Interrupt(context.Context, agent.InterruptOptions) (agent.InterruptReceipt, error) {
	if s.lifetime.Err() != nil {
		return agent.InterruptReceipt{Acceptance: agent.Acceptance{Sent: new(false)}}, &agent.Error{Code: agent.ErrorClosed, Reason: agent.ErrorReasonSessionClosed}
	}
	if s.Status().State == agent.StateIdle {
		return agent.InterruptReceipt{Result: agent.InterruptNoActiveWork, Acceptance: agent.Acceptance{Sent: new(false)}}, nil
	}
	return agent.InterruptReceipt{}, unsupported("interrupt_unsupported")
}

func (s *session) terminationCause() error { return context.Cause(s.lifetime) }
func (s *session) closeNative() error      { return s.cleanup(context.Background()) }
