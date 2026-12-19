package agentopencode

import (
	"context"
	"crypto/rand"
	"net/http/httptrace"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/corelease"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventenvelope"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventstream"
	"github.com/zoumo/agent-sdk-go/agent/internal/interactionledger"
	"github.com/zoumo/agent-sdk-go/agent/internal/interrupt"
	"github.com/zoumo/agent-sdk-go/agent/internal/sessionstatus"
	"github.com/zoumo/agent-sdk-go/agent/internal/telemetry"
	"github.com/zoumo/agent-sdk-go/client/opencode"
)

type session struct {
	core        *Core
	conn        *connection
	id, dir     string
	tools       agent.EffectiveTools
	registered  []string
	parents     map[string]string // child to direct parent, protected by conn.mu
	childWork   map[string]string // active execution per child, owned by the event reader
	source      eventenvelope.NativeSource
	stream      *eventstream.Stream
	incoming    chan *opencode.Event
	pending     atomic.Int64
	lifetime    context.Context
	cancel      context.CancelCauseFunc
	mu          sync.Mutex
	state       agent.SessionState
	executionID string
	started     float64
	attempt     *interrupt.Attempt
	promptID    string
	recorded    bool
	answers     sync.WaitGroup
	ledger      *interactionledger.Ledger
	requests    map[agent.InteractionRef]*interaction
	closing     map[agent.InteractionRef]*interaction // settled, awaiting publication
}

func newSession(c *Core, conn *connection, id string, cfg *configuration) *session {
	lifetime, cancel := context.WithCancelCause(context.Background())
	s := &session{
		core:      c,
		conn:      conn,
		id:        id,
		parents:   make(map[string]string),
		childWork: make(map[string]string),
		dir:       cfg.request.Location.Directory,
		tools:     cfg.tools,
		lifetime:  lifetime,
		cancel:    cancel,
		state:     agent.StateIdle,
		ledger:    interactionledger.New("opencode-"),
		requests:  make(map[agent.InteractionRef]*interaction),
		closing:   make(map[agent.InteractionRef]*interaction),
		incoming:  make(chan *opencode.Event, 256),
		source: eventenvelope.NativeSource{
			Envelope:  eventenvelope.Envelope{SessionID: id},
			AgentType: "opencode",
			Disabled:  cfg.disableNative,
			ReportGap: c.telemetry.RecordMappingGap,
		},
	}
	s.stream = eventstream.New(eventstream.Hooks{
		BeginClose: func(end eventstream.End) {
			s.mu.Lock()
			s.cancel(end.Cause)
			s.mu.Unlock()
			conn.detach(id)
		},
		CloseEvents:        s.closeInteractionEvents,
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
	state := s.foregroundLocked()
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
	receipt.Result = agent.InputNotApplied
	receipt.Acceptance.Sent = new(false)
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
	id := "msg_" + rand.Text()
	s.mu.Lock()
	if s.promptID != "" {
		s.mu.Unlock()
		return receipt, nil
	}
	s.promptID = id
	s.recorded = false
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.promptID = ""
		s.mu.Unlock()
	}()
	op.AfterAdmission(ctx)
	ctx, cancel := s.operation(ctx)
	defer cancel()
	delivery := opencode.SessionInboxDeliverySteer
	writeCtx, written := trackWrite(ctx)
	_, err = s.conn.client.Prompt(writeCtx, s.id, &opencode.SessionPromptRequest{ID: &id, Text: text.String(), Delivery: &delivery})
	if err != nil && !s.promptRecorded() {
		receipt.Acceptance, err = writeFailure("prompt", err, written)
		if agent.CodeOf(err) != agent.ErrorOutcomeUnknown {
			return receipt, err
		}
		if !s.findSubmission(ctx, id) && !s.promptRecorded() {
			receipt.Result = ""
			receipt.Submission = id
			return receipt, err
		}
	}
	return agent.InputReceipt{Submission: id, Result: agent.InputApplied, Acceptance: agent.Acceptance{Sent: new(true), NativeAccepted: new(true), NativeRecorded: new(true)}}, nil
}

func (s *session) promptRecorded() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.recorded
}

// Only a matching user item can resolve a lost response. Absence proves nothing.
func (s *session) findSubmission(ctx context.Context, id string) bool {
	inbox, _ := s.conn.client.ListInbox(ctx, s.id)
	for _, item := range inbox {
		u, err := item.AsSessionInboxUser()
		if err == nil && u.Type == "user" && u.ID == id && u.SessionID == s.id {
			return true
		}
	}
	message, err := s.conn.client.GetMessage(ctx, s.id, id)
	if err != nil {
		return false
	}
	user, err := message.AsSessionMessageUser()
	return err == nil && user.Type == "user" && user.ID == id
}

func (s *session) operation(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.lifetime, cancel) //nolint:contextcheck // Close cancels the request independently of its caller.
	return ctx, func() { stop(); cancel() }
}

func trackWrite(ctx context.Context) (context.Context, *atomic.Bool) {
	written := new(atomic.Bool)
	trace := &httptrace.ClientTrace{WroteRequest: func(info httptrace.WroteRequestInfo) {
		if info.Err == nil {
			written.Store(true)
		}
	}}
	return httptrace.WithClientTrace(ctx, trace), written
}

func writeFailure(operation string, err error, written *atomic.Bool) (agent.Acceptance, error) {
	cause := nativeError(operation+"_failed", err)
	if agent.CodeOf(cause) == agent.ErrorNativeRejected {
		return agent.Acceptance{Sent: new(true), NativeAccepted: new(false)}, cause
	}
	var a agent.Acceptance
	if written.Load() {
		a.Sent = new(true)
	}
	return a, &agent.Error{Code: agent.ErrorOutcomeUnknown, Reason: operation + "_outcome_unknown", Cause: err}
}

func (s *session) CancelBackground(context.Context, *agent.BackgroundCancel) error {
	return sessionstatus.UnsupportedCancel()
}

func (s *session) Interrupt(ctx context.Context, opts agent.InterruptOptions) (receipt agent.InterruptReceipt, err error) {
	ctx, op := s.core.telemetry.Begin(ctx, telemetry.Interrupt)
	defer func() { op.End(string(receipt.Result), err) }()
	receipt.Acceptance.Sent = new(false)
	if s.lifetime.Err() != nil {
		return receipt, &agent.Error{Code: agent.ErrorClosed, Reason: agent.ErrorReasonSessionClosed}
	}
	if err := ctx.Err(); err != nil {
		return receipt, err
	}
	s.mu.Lock()
	id, started, state := s.executionID, s.started, s.state
	if state == agent.StateIdle {
		s.mu.Unlock()
		receipt.Result = agent.InterruptNoActiveWork
		return receipt, nil
	}
	if id == "" || started == 0 {
		s.mu.Unlock()
		return receipt, &agent.Error{Code: agent.ErrorFailedPrecondition, Reason: "execution_unknown"}
	}
	if opts.OncePerTarget {
		if previous := s.attempt; previous.Reusable() {
			s.mu.Unlock()
			return previous.Wait(ctx)
		}
		attempt := interrupt.Begin()
		s.attempt = attempt
		defer func() { attempt.Finish(receipt, err) }()
	}
	s.mu.Unlock()
	ctx, cancel := s.operation(ctx)
	defer cancel()
	info, err := s.conn.client.GetSession(ctx, s.id)
	if err != nil {
		return receipt, nativeError("interrupt_check_failed", err)
	}
	s.mu.Lock()
	same := id == s.executionID
	s.mu.Unlock()
	busy, idle := info.Time.Busy, info.Time.Idle
	if busy == nil || (idle != nil && *idle >= *busy) {
		receipt.Result = agent.InterruptNoActiveWork
		return receipt, nil
	}
	if !same || *busy != started {
		return receipt, &agent.Error{Code: agent.ErrorFailedPrecondition, Reason: "execution_changed"}
	}
	if err := ctx.Err(); err != nil {
		return receipt, err
	}
	writeCtx, written := trackWrite(ctx)
	ok, err := s.conn.client.Interrupt(writeCtx, s.id)
	if err != nil {
		receipt.Acceptance, err = writeFailure("interrupt", err, written)
		return receipt, err
	}
	receipt.Acceptance = agent.Acceptance{Sent: new(true), NativeAccepted: new(ok)}
	receipt.Result = agent.InterruptAcknowledged
	if !ok {
		receipt.Result = agent.InterruptNoActiveWork
	}
	return receipt, nil
}

func (s *session) terminationCause() error { return context.Cause(s.lifetime) }
func (s *session) closeNative() error      { return s.cleanup(context.Background()) }
