package agentcodex

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/corelease"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventenvelope"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventstream"
	"github.com/zoumo/agent-sdk-go/agent/internal/interactionledger"
	"github.com/zoumo/agent-sdk-go/agent/internal/interrupt"
	"github.com/zoumo/agent-sdk-go/agent/internal/sessionstatus"
	"github.com/zoumo/agent-sdk-go/agent/internal/telemetry"
	"github.com/zoumo/agent-sdk-go/client/codex"
	codextypes "github.com/zoumo/agent-sdk-go/client/codex/types"
)

var (
	_ agent.PendingInteractionReader = (*session)(nil)
	_ agent.Session                  = (*session)(nil)
	_ agent.Injector                 = (*session)(nil)
	_ agent.Archiver                 = (*session)(nil)
	_ agent.ConfigController         = (*session)(nil)
)

type session struct {
	background     sessionstatus.Background // Guarded by mu.
	terminalOrder  sync.Mutex
	terminals      []codextypes.ThreadBackgroundTerminal // Last confirmed list, guarded by terminalOrder.
	provider       *Core
	id             string
	native         *codex.Session
	client         *codex.Client
	recovery       *recoveryPlan
	checkpoint     turnCheckpoint
	overlap        recoveryOverlap
	cancelRecovery context.CancelFunc
	reconciling    bool
	tools          agent.EffectiveTools
	stream         *eventstream.Stream
	nativeEvents   eventenvelope.NativeSource

	mu       sync.Mutex
	closed   bool
	mainTurn mainTurnOwnership
	state    *agent.SessionState

	interactions      map[agent.InteractionRef]*pendingInteraction
	requestRefs       map[string]agent.InteractionRef
	interactionLedger *interactionledger.Ledger

	parentMu sync.RWMutex
	parents  map[string]string

	toolIdentities  map[toolIdentityKey]toolIdentity
	carriedCommands map[toolIdentityKey]bool // Commands known at disconnect. True after their result was delivered.
	dynamicTools    map[string]dynamicToolHandler
	dynamicCalls    map[codex.AnswerHandle]struct{} // Owned by the observer.
	executed        map[toolExecution]struct{}
	handoffErr      error // Published before ObservationEnded.
}

func newSession(
	provider *Core,
	native *codex.Session,
	tools agent.EffectiveTools,
	dynamicTools map[string]dynamicToolHandler,
	process *localProcess,
	disableNativeEvents bool,
) *session {
	created := &session{
		provider: provider,
		id:       native.ThreadID(),
		nativeEvents: eventenvelope.NativeSource{
			Envelope:  eventenvelope.Envelope{SessionID: native.ThreadID()},
			AgentType: "codex", Disabled: disableNativeEvents, ReportGap: provider.telemetry.RecordMappingGap,
		},
		native:            native,
		tools:             tools,
		interactions:      make(map[agent.InteractionRef]*pendingInteraction),
		requestRefs:       make(map[string]agent.InteractionRef),
		interactionLedger: interactionledger.New("codex-"),
		parents:           make(map[string]string),
		toolIdentities:    make(map[toolIdentityKey]toolIdentity),
		dynamicTools:      dynamicTools,
	}
	var invalidated []*pendingInteraction
	created.stream = eventstream.New(eventstream.Hooks{
		BeginClose: func(eventstream.End) {
			invalidated = created.closeForOperations()
		},
		CloseNative: func() error {
			if created.native == nil {
				return nil
			}
			return nativeOperationError("close", created.native.Close())
		},
		FinalCause: func() error {
			if created.recovery != nil {
				return nil
			}
			return sessionTerminationError(created.native.Err())
		},
		CloseEvents: func(end eventstream.End) []agent.Event {
			if created.handoffErr != nil && created.native != nil {
				// The observer cannot drain its native queue. Discard it
				// while preserving the prefix in the unified stream.
				_ = created.native.Abort()
			}
			created.toolIdentities = nil
			created.carriedCommands = nil
			reason := "session_ended"
			if end.Explicit {
				reason = agent.ErrorReasonSessionClosed
			} else if end.Cause != nil {
				reason = "session_failed"
			}
			events := created.closedInteractionEvents(
				invalidated,
				agent.InteractionCancelled,
				reason,
				time.Now().UTC(),
			)
			invalidated = nil
			return events
		},
		Release: func() {
			provider.sessionClosed(created)
			if process != nil {
				process.finishAttachment(errors.Join(created.handoffErr, created.stream.ReplayDeliveryErr()))
			}
		},
		PreparePublication: provider.telemetry.PreparePublication,
	})
	return created
}

func (s *session) start() {
	go s.observe()
}

func (s *session) ID() string { return s.id }

func (s *session) Capabilities() agent.Capabilities {
	capabilities := providerCapabilities(s.provider.experimentalAPI)
	capabilities.Tools.Elicitation = s.tools.Elicitation
	return capabilities
}

func (s *session) EffectiveTools() agent.EffectiveTools {
	return s.tools
}

func (s *session) Events() (agent.EventStream, error) {
	return s.stream.Claim()
}

func (s *session) StartOrSteer(
	ctx context.Context,
	input agent.Input,
) (receipt agent.InputReceipt, err error) {
	ctx, observation := s.provider.telemetry.BeginSubmission(ctx)
	defer func() { observation.End(receipt, err) }()
	nativeInput, err := encodeInput(input)
	if err != nil {
		return codexInputNotApplied(false), err
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return codexInputNotApplied(false), adapterError(
			agent.ErrorClosed,
			agent.ErrorReasonSessionClosed,
			"session is closed",
			nil,
		)
	}
	if s.recoveringLocked() {
		s.mu.Unlock()
		return codexInputNotApplied(false), recoveringError()
	}
	native := s.native
	before, admitted := s.mainTurn.beginSubmit()
	if !admitted {
		s.mu.Unlock()
		return codexInputNotApplied(false), nil
	}
	s.mu.Unlock()

	observation.AfterAdmission(ctx)

	if ctx != nil {
		carrier := codex.TraceContext{}
		if traceCarrier := observation.Carrier(); traceCarrier != nil {
			carrier.Traceparent = codextypes.Some(traceCarrier.Traceparent)
			if traceCarrier.Tracestate != "" {
				carrier.Tracestate = codextypes.Some(traceCarrier.Tracestate)
			}
		}
		ctx = codex.WithTraceContext(ctx, carrier)
	}
	submission, submitErr := native.Submit(ctx, nativeInput)

	s.mu.Lock()
	if submitErr != nil {
		if native == s.native {
			s.mainTurn.failSubmit(before, submitOutcomeUnknown(submitErr))
		}
		s.mu.Unlock()
		if codexTurnInputNotApplied(submitErr) {
			return codexInputNotApplied(true), nil
		}
		return failedInputReceipt(submitErr), nativeOperationError("start_or_steer", submitErr)
	}
	turnID := submission.Response.Turn.ID
	if turnID == "" {
		if native == s.native {
			s.mainTurn.failSubmit(before, true)
		}
		s.mu.Unlock()
		return agent.InputReceipt{Acceptance: agent.Acceptance{Sent: new(true)}}, adapterError(
			agent.ErrorOutcomeUnknown,
			ErrorReasonStartOrSteerIdentityMissing,
			"Codex accepted the input without returning a turn identity",
			nil,
		)
	}
	if native == s.native {
		s.mainTurn.acceptSubmit(turnID, submission.Response.Turn.Status == codextypes.TurnStatusInProgress)
	}
	s.mu.Unlock()

	sent, accepted := true, true
	return agent.InputReceipt{
		Submission: turnID,
		WorkID:     turnID,
		Result:     before.result(turnID),
		Acceptance: agent.Acceptance{
			Sent:           &sent,
			NativeAccepted: &accepted,
		},
	}, nil
}

func failedInputReceipt(err error) agent.InputReceipt {
	if failure, ok := errors.AsType[*codex.CallError](err); ok {
		switch failure.Dispatch {
		case codex.NotSent:
			return codexInputNotApplied(false)
		case codex.Responded:
			if _, rejected := errors.AsType[*codex.RPCError](err); rejected {
				return codexInputNotApplied(true)
			}
			return agent.InputReceipt{Acceptance: agent.Acceptance{Sent: new(true)}}
		case codex.OutcomeUnknown:
			if failure.Written {
				return agent.InputReceipt{Acceptance: agent.Acceptance{Sent: new(true)}}
			}
		}
	} else if errors.Is(err, codex.ErrInvalidInput) {
		return codexInputNotApplied(false)
	}
	return agent.InputReceipt{}
}

func codexInputNotApplied(sent bool) agent.InputReceipt {
	receipt := agent.InputReceipt{
		Result: agent.InputNotApplied,
		Acceptance: agent.Acceptance{
			Sent: &sent,
		},
	}
	if sent {
		accepted := false
		receipt.Acceptance.NativeAccepted = &accepted
	}
	return receipt
}

func codexTurnInputNotApplied(err error) bool {
	var callErr *codex.CallError
	if !errors.As(err, &callErr) || callErr.Dispatch != codex.Responded {
		return false
	}
	var rpcErr *codex.RPCError
	if !errors.As(err, &rpcErr) {
		return false
	}
	if len(rpcErr.Data) != 0 {
		var turnErr codextypes.TurnError
		if json.Unmarshal(rpcErr.Data, &turnErr) == nil {
			if info, ok := turnErr.CodexErrorInfo.Get(); ok &&
				info.ActiveTurnNotSteerable != nil {
				return true
			}
		}
	}
	for _, marker := range []string{
		"no active turn to steer",
		"expected active turn id ",
		"cannot steer a review turn",
		"cannot steer a compact turn",
		"active turn uses a different output schema",
		"failed to submit turn input: NoActiveTurn",
		"failed to submit turn input: NotIdle",
		"failed to submit turn input: ActiveTurnNotSteerable",
		"failed to submit turn input: ExpectedTurnMismatch",
		"failed to submit turn input: ActiveTurnOutputSchemaMismatch",
		"failed to submit turn input: PendingTriggerTurn",
		"failed to submit turn input: PlanMode",
		"failed to submit turn input: Superseded",
	} {
		if strings.Contains(rpcErr.Message, marker) {
			return true
		}
	}
	return false
}

func submitOutcomeUnknown(err error) bool {
	if err == nil || errors.Is(err, codex.ErrInvalidInput) {
		return false
	}
	var callErr *codex.CallError
	if errors.As(err, &callErr) {
		return callErr.Dispatch == codex.OutcomeUnknown
	}
	return true
}

func (s *session) Answer(
	ctx context.Context,
	interaction agent.InteractionRef,
	answer agent.Answer,
) (agent.InteractionReceipt, error) {
	ctx, observation := s.provider.telemetry.Begin(ctx, telemetry.Answer)
	receipt, err := s.answerInteraction(ctx, interaction, answer)
	observation.EndAcceptance(receipt.Acceptance, err)
	return receipt, err
}

func (s *session) Interrupt(
	ctx context.Context,
	options agent.InterruptOptions,
) (receipt agent.InterruptReceipt, err error) {
	ctx, observation := s.provider.telemetry.Begin(ctx, telemetry.Interrupt)
	defer func() { observation.End(string(receipt.Result), err) }()
	receipt.Acceptance.Sent = new(false)
	s.mu.Lock()
	once := options.OncePerTarget && ctx != nil
	if previous := s.mainTurn.interrupt; once && previous.Reusable() {
		target := s.mainTurn.activeTurnID()
		s.mu.Unlock()
		return previous.Wait(ctx, target)
	}
	if s.closed {
		s.mu.Unlock()
		return receipt, adapterError(
			agent.ErrorClosed,
			agent.ErrorReasonSessionClosed,
			"session is closed",
			nil,
		)
	}
	if s.recoveringLocked() {
		s.mu.Unlock()
		return receipt, recoveringError()
	}
	native := s.native
	receipt.Target = s.mainTurn.activeTurnID()
	if receipt.Target == "" {
		s.mu.Unlock()
		receipt.Result = agent.InterruptNoActiveWork
		return receipt, nil
	}
	if once {
		attempt := interrupt.Begin()
		s.mainTurn.interrupt = attempt
		defer func() { attempt.Finish(receipt, err) }()
	}
	s.mu.Unlock()
	if err := native.Interrupt(ctx, codex.InterruptOptions{TurnID: receipt.Target}); err != nil {
		if failure, ok := errors.AsType[*codex.CallError](err); ok {
			switch failure.Dispatch {
			case codex.Responded:
				receipt.Acceptance = configAcceptance(err)
			case codex.OutcomeUnknown:
				receipt.Acceptance.Sent = nil
				if failure.Written {
					receipt.Acceptance.Sent = new(true)
				}
			}
		}
		return receipt, nativeOperationError("interrupt", err)
	}
	receipt.Result = agent.InterruptAcknowledged
	receipt.Acceptance = configAccepted()
	return receipt, nil
}

func (s *session) Archive(ctx context.Context) (agent.ActionReceipt, error) {
	native, err := s.currentNative()
	if err != nil {
		return agent.ActionReceipt{Acceptance: configNotSent()}, err
	}
	if _, err := native.Archive(ctx); err != nil {
		return agent.ActionReceipt{}, nativeOperationError("archive", err)
	}
	sent, accepted := true, true
	return agent.ActionReceipt{Acceptance: agent.Acceptance{
		Sent:           &sent,
		NativeAccepted: &accepted,
	}}, nil
}

func (s *session) Unarchive(ctx context.Context) (agent.ActionReceipt, error) {
	native, err := s.currentNative()
	if err != nil {
		return agent.ActionReceipt{Acceptance: configNotSent()}, err
	}
	if _, err := native.Unarchive(ctx); err != nil {
		return agent.ActionReceipt{}, nativeOperationError("unarchive", err)
	}
	sent, accepted := true, true
	return agent.ActionReceipt{Acceptance: agent.Acceptance{
		Sent:           &sent,
		NativeAccepted: &accepted,
	}}, nil
}

func (s *session) Status() agent.SessionStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.background.Snapshot(s.foregroundStateLocked())
}

func (s *session) foregroundStateLocked() agent.SessionState {
	if s.closed || s.recoveringLocked() {
		return agent.StateUnknown
	}
	state := eventenvelope.PreviousState(s.state)
	if state == agent.StateRequiresAction {
		return state
	}
	if s.mainTurn.submitUnknown && state != agent.StateRunning {
		return agent.StateUnknown
	}
	if s.mainTurn.inputAwaitingEvidence() || s.mainTurn.activeTurnID() != "" {
		return agent.StateRunning
	}
	return state
}

func (*session) CancelBackground(context.Context, *agent.BackgroundCancel) error {
	// Codex can recycle a process ID between observation and dispatch. The
	// native terminate request cannot compare the observed item ID.
	return sessionstatus.UnsupportedCancel()
}

func (s *session) Close(ctx context.Context) error {
	ctx, observation := s.provider.telemetry.Begin(ctx, telemetry.Close)
	reused, err := s.stream.Close(ctx)
	observation.EndLifecycle(reused, err)
	return err
}

func (s *session) Wait(ctx context.Context) error {
	return corelease.Wait(ctx, s.stream.Done(), s.stream.Err)
}

func (s *session) currentNative() (*codex.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, adapterError(
			agent.ErrorClosed,
			agent.ErrorReasonSessionClosed,
			"session is closed",
			nil,
		)
	}
	if s.recoveringLocked() {
		return nil, recoveringError()
	}
	return s.native, nil
}

func (s *session) observe() {
	err, interrupted := s.receiveUntilTerminal(false)
	for !interrupted && s.client != nil && s.client.Err() != nil {
		err, interrupted = s.receiveUntilTerminal(true)
	}
	cause := sessionTerminationError(err)
	if interrupted {
		s.handoffErr = cause
	}
	s.dynamicCalls = nil
	s.executed = nil
	s.overlap = recoveryOverlap{}
	s.checkpoint = turnCheckpoint{}
	s.stream.ObservationEnded(cause)
}

func (s *session) receiveUntilTerminal(recovering bool) (error, bool) {
	ctx, stop := context.WithCancelCause(context.Background())
	defer stop(nil)
	var feed *terminalFeed
	deliver := func(received codex.Received) error {
		if feed != nil {
			s.terminalOrder.Lock()
			defer s.terminalOrder.Unlock()
		}
		return s.deliverReceived(received, stop, feed)
	}
	if recovering {
		feed = &terminalFeed{wake: make(chan struct{}, 1), settled: make(map[string]bool)}
		if err := s.recoverAttachment(deliver); err != nil {
			s.mu.Lock()
			if s.closed && errors.Is(err, context.Canceled) {
				err = nil
			}
			s.mu.Unlock()
			return err, true
		}
	}
	native := s.native
	if native.ShouldProbeBackgroundTerminals() {
		if feed == nil {
			feed = &terminalFeed{wake: make(chan struct{}, 1), settled: make(map[string]bool)}
		} else {
			events, err := s.removeSettledTerminals(feed.settled)
			if err != nil {
				return err, true
			}
			if err := s.pushEvents(events); err != nil {
				return err, true
			}
		}
		_, resumed := native.ResumeResponse()
		if resumed {
			feed.refresh()
		}
		pollerDone := make(chan struct{})
		go func() {
			defer close(pollerDone)
			if err := s.pollTerminals(ctx, native, feed, resumed); err != nil {
				stop(err)
			}
		}()
		defer func() {
			stop(nil)
			<-pollerDone
		}()
	} else if recovering {
		feed = nil
		if err := s.publishTerminals(nil); err != nil {
			return err, true
		}
	}
	for {
		received, err := native.Receive(ctx)
		if cause := context.Cause(ctx); cause != nil {
			if err == nil {
				// Cancellation raced a successful receive. Keep its evidence
				// without running business handlers after observation stopped.
				if publishErr := s.publishObserved(received, nil); publishErr != nil {
					cause = errors.Join(cause, publishErr)
				}
			}
			return cause, true
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return s.native.Err(), false
			}
			return err, false
		}
		if err := deliver(received); err != nil {
			return err, true
		}
	}
}

func (s *session) deliverReceived(received codex.Received, stop context.CancelCauseFunc, feed *terminalFeed) error {
	var events []agent.Event
	var conversionErr error
	if !s.superseded(received) && !s.dispatchDynamicTool(received, stop) {
		events, conversionErr = s.convertReceived(received)
	}
	var terminalEvents []agent.Event
	if conversionErr == nil {
		terminalEvents, conversionErr = s.observeTerminalEdge(feed, received)
	}
	if conversionErr != nil && received.Raw != nil {
		events = append(events, s.nativeGap(received, "", requestMethod(received), ""))
	}
	if err := s.publishObserved(received, events, terminalEvents...); err != nil {
		return errors.Join(conversionErr, adapterError(
			agent.ErrorUnavailable, agent.ErrorReasonEventDeliveryFailed, "deliver unified Codex event", err,
		))
	}
	return conversionErr
}

func (s *session) pushEvents(events []agent.Event) error {
	return s.stream.PublishInteractionBatch(events, &s.mu, s.markAdmitted)
}

func (s *session) markAdmitted(ref agent.InteractionRef) {
	if interaction := s.interactions[ref]; interaction != nil {
		interaction.admitted = true
	}
}

func (s *session) closeForOperations() []*pendingInteraction {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.background.Invalidate()
	if s.cancelRecovery != nil {
		s.cancelRecovery()
	}
	return s.clearInteractionsLocked()
}

func sessionTerminationError(cause error) error {
	if cause == nil {
		return nil
	}
	if agent.CodeOf(cause) != "" {
		return cause
	}
	return adapterError(
		agent.ErrorUnavailable,
		agent.ErrorReasonSessionTerminated,
		"Codex session terminated",
		cause,
	)
}

func nativeOperationError(operation string, err error) error {
	if err == nil {
		return nil
	}
	if agent.CodeOf(err) != "" {
		return err
	}

	var answerErr *codex.AnswerError
	if errors.As(err, &answerErr) {
		switch answerErr.Dispatch {
		case codex.OutcomeUnknown:
			return adapterError(
				agent.ErrorOutcomeUnknown,
				agent.ErrorReasonForCode(operation, agent.ErrorOutcomeUnknown),
				operation+" result is unknown; do not retry",
				err,
			)
		default:
			if code := nativeCauseCode(answerErr.Cause); code != "" {
				return adapterError(
					code,
					agent.ErrorReasonForCode(operation, code),
					operation+" failed",
					err,
				)
			}
		}
	}

	var callErr *codex.CallError
	if errors.As(err, &callErr) {
		if callErr.Dispatch == codex.OutcomeUnknown {
			return adapterError(
				agent.ErrorOutcomeUnknown,
				agent.ErrorReasonForCode(operation, agent.ErrorOutcomeUnknown),
				operation+" result is unknown; do not retry",
				err,
			)
		}
		if code := nativeCauseCode(callErr.Cause); code != "" {
			return adapterError(
				code,
				agent.ErrorReasonForCode(operation, code),
				operation+" failed",
				err,
			)
		}
	}

	var rpcErr *codex.RPCError
	if errors.As(err, &rpcErr) {
		return adapterError(
			agent.ErrorNativeRejected,
			agent.ErrorReasonForCode(operation, agent.ErrorNativeRejected),
			operation+" was rejected by Codex",
			err,
		)
	}
	if code := nativeCauseCode(err); code != "" {
		return adapterError(code, agent.ErrorReasonForCode(operation, code), operation+" failed", err)
	}
	return adapterError(
		agent.ErrorUnavailable,
		agent.ErrorReasonForOperation(operation, agent.ErrorReasonSuffixFailed),
		operation+" failed",
		err,
	)
}

func nativeCauseCode(err error) agent.ErrorCode {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, codex.ErrInvalidInput):
		return agent.ErrorInvalidArgument
	case errors.Is(err, codex.ErrUnsupportedConfiguration):
		return agent.ErrorUnsupported
	case errors.Is(err, codex.ErrRequestAnswered),
		errors.Is(err, codex.ErrRequestResolved),
		errors.Is(err, codex.ErrRequestCanceled),
		errors.Is(err, codex.ErrRequestExpired),
		errors.Is(err, codex.ErrInvalidAnswerHandle):
		return agent.ErrorFailedPrecondition
	case errors.Is(err, codex.ErrClosed):
		return agent.ErrorClosed
	default:
		return ""
	}
}
