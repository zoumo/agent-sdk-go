package agentclaude

import (
	"context"
	"encoding/json"
	"errors"
	"io"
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
	"github.com/zoumo/agent-sdk-go/client/claude"
	claudetypes "github.com/zoumo/agent-sdk-go/client/claude/types"
	"github.com/zoumo/agent-sdk-go/internal/claudecontrol"
	"github.com/zoumo/agent-sdk-go/internal/queue"
)

var (
	_ agent.BackgroundCanceler       = (*session)(nil)
	_ agent.PendingInteractionReader = (*session)(nil)
	_ agent.Session                  = (*session)(nil)
	_ agent.Injector                 = (*session)(nil)
	_ agent.InjectReadinessReader    = (*session)(nil)
	_ agent.InjectMeasurer           = (*session)(nil)
	_ agent.ConfigController         = (*session)(nil)
	_ agent.LocalProcessOwner        = (*session)(nil)
)

type session struct {
	background      sessionstatus.Background // Guarded by mu.
	tasks           map[string]claudeTask
	retiredTaskRuns map[claudeTaskRun]bool
	stopTaskVersion string
	connection      *corelease.Connection
	provider        *Core
	native          *claude.Session
	id              string
	tools           agent.EffectiveTools
	stream          *eventstream.Stream
	nativeEvents    eventenvelope.NativeSource
	releaseErr      error

	mu                 sync.Mutex
	closed             bool
	submitting         bool
	submittingVersion  uint64
	injecting          bool
	workActive         bool
	activeSubmit       string
	interrupt          *interrupt.Attempt
	state              *agent.SessionState
	stateVersion       uint64
	interactions       interactionledger.Registry[*pendingInteraction]
	completedURLs      map[elicitationKey]struct{}
	resume             *resumeTarget
	injectSupported    bool
	injectReadiness    injectReadinessState
	contextSampling    contextSampling
	foreground         foregroundUsage
	configDir          string
	userArgs           claudeUserArgs
	replayUserMessages bool
	initSeen           bool
	initVersion        string
	initConflict       bool
	echoCounterexample bool
	localAttempts      map[string]struct{}
	coverage           *agent.HistoryCoverageReport

	lanes  map[string]*claudeLane
	blocks map[claudeBlockKey]*claudeBlock
	calls  map[string]claudeCall

	usageVersion string
	lastResultID string
	resultIndex  *int64
}

func newSession(
	ctx context.Context,
	provider *Core,
	native *claude.Session,
	sessionID string,
	tools agent.ToolOptions,
	buffered []claude.Received,
	resume *resumeTarget,
	history *replayAttachment,
	disableNativeEvents bool,
) (*session, error) {
	if sessionID == "" {
		return nil, adapterError(
			agent.ErrorUnavailable,
			ErrorReasonInitializeIdentityMissing,
			"Claude session has no native identity",
			nil,
		)
	}
	userArgs := inspectClaudeUserArgs(provider.config)
	created := &session{
		provider: provider,
		native:   native,
		id:       sessionID,
		nativeEvents: eventenvelope.NativeSource{
			Envelope:  eventenvelope.Envelope{SessionID: sessionID},
			AgentType: "claude", Disabled: disableNativeEvents, ReportGap: provider.telemetry.RecordMappingGap,
		},
		tools:              effectiveTools(tools),
		interactions:       interactionledger.NewRegistry[*pendingInteraction]("claude-"),
		resume:             resume,
		configDir:          configDirFromResume(resume),
		userArgs:           userArgs,
		replayUserMessages: userArgs.effectiveReplay(),
	}
	var invalidated []*pendingInteraction
	created.stream = eventstream.New(eventstream.Hooks{
		BeginClose: func(end eventstream.End) {
			if end.Explicit {
				native.BeginClose()
			} else {
				native.BeginCleanup()
			}
			invalidated = created.closeForOperations()
		},
		CloseNative: func() error {
			return nativeOperationError("close", native.Close())
		},
		FinalCause: func() error { return sessionTerminationError(native.Err()) },
		CloseEvents: func(eventstream.End) []agent.Event {
			events, _ := created.closeInteractionEvents(invalidated, time.Now().UTC())
			invalidated = nil
			return events
		},
		Release: func() {
			if process, ok := native.LocalProcess(); ok {
				created.releaseErr = errors.Join(
					process.WaitRelease(context.Background()),
					created.releaseErr,
					created.stream.ReplayDeliveryErr(),
				)
			}
			provider.sessionClosed(created)
		},
		PreparePublication: provider.telemetry.PreparePublication,
	})
	if history != nil {
		history.bind(created)
	}
	// Finish conversion before starting a queue the caller must drain.
	var staged []agent.Event
	for _, received := range buffered {
		events, err := created.projectReceived(ctx, received)
		if err != nil {
			return nil, err
		}
		staged = append(staged, events...)
	}
	if err := created.pushEvents(staged); err != nil {
		return nil, adapterError(
			agent.ErrorUnavailable,
			agent.ErrorReasonEventDeliveryFailed,
			"deliver staged Claude events",
			err,
		)
	}
	created.connection = provider.leases.NewConnection(created.stream.Done(), created.stream.Err)
	return created, nil
}

func (s *session) start() {
	s.startContextSampling()
	go s.observe()
}

func (s *session) ID() string { return s.id }

func (s *session) Capabilities() agent.Capabilities {
	capabilities := providerCapabilities()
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
) (agent.InputReceipt, error) {
	return s.startOrSteerWithID(ctx, input, "")
}

func (s *session) startOrSteerWithID(
	ctx context.Context,
	input agent.Input,
	attemptID string,
) (receipt agent.InputReceipt, err error) {
	ctx, observation := s.provider.telemetry.BeginSubmission(ctx)
	defer func() { observation.End(receipt, err) }()
	content, err := promptContent(input)
	if err != nil {
		return claudeInputNotApplied(), err
	}
	if ctx == nil {
		return claudeInputNotApplied(), nativeOperationError("start_or_steer", queue.ErrNilContext)
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return claudeInputNotApplied(), adapterError(
			agent.ErrorClosed,
			agent.ErrorReasonSessionClosed,
			"session is closed",
			nil,
		)
	}
	if s.inputBusyLocked() {
		s.mu.Unlock()
		return claudeInputNotApplied(), nil
	}
	stateVersion := s.stateVersion
	s.submittingVersion = stateVersion
	s.submitting = true
	s.mu.Unlock()

	observation.AfterAdmission(ctx)
	traceCarrier := observation.Carrier()

	submissionID := attemptID
	if submissionID == "" {
		submissionID, err = s.newSubmissionID(stateVersion)
		if err != nil {
			return claudeInputNotApplied(), err
		}
	}
	s.mu.Lock()
	s.foreground.add(submissionID)
	s.injectReadiness.inputAttempted = true
	s.mu.Unlock()

	priority := "next"
	shouldQuery := true
	var carrier claude.TraceContext
	if traceCarrier != nil {
		carrier = claude.TraceContext{
			Traceparent: traceCarrier.Traceparent,
			Tracestate:  traceCarrier.Tracestate,
		}
	}
	ctx = claude.WithTraceContext(ctx, carrier)
	nativeSubmission, submitErr := s.native.Submit(ctx, claude.Input{
		User: &claudetypes.UserInput{
			Message: claudetypes.InputMessage{
				Role:    "user",
				Content: content,
			},
			UUID:        &submissionID,
			Priority:    &priority,
			ShouldQuery: &shouldQuery,
		},
	})
	if submitErr != nil {
		mapped := nativeOperationError("start_or_steer", submitErr)
		s.rejectForegroundWrite(submissionID, agent.CodeOf(mapped) == agent.ErrorOutcomeUnknown)
		s.finishInputWrite(agent.CodeOf(mapped) == agent.ErrorOutcomeUnknown, stateVersion)
		if dispatch, ok := errors.AsType[*claude.DispatchError](submitErr); ok {
			if dispatch.State == claude.NotSent {
				return claudeInputNotApplied(), mapped
			}
			if failure, ok := errors.AsType[*claude.Error](dispatch.Err); ok && failure.Written {
				receipt.Submission = submissionID
				receipt.Acceptance.Sent = new(true)
			}
		}
		return receipt, mapped
	}
	if !nativeSubmission.Written {
		s.rejectForegroundWrite(submissionID, true)
		s.finishInputWrite(true, stateVersion)
		return agent.InputReceipt{}, adapterError(
			agent.ErrorOutcomeUnknown,
			ErrorReasonStartOrSteerAcceptanceMissing,
			"Claude start-or-steer returned without write evidence",
			nil,
		)
	}

	s.mu.Lock()
	s.submitting = false
	if s.inputWriteMayBeActiveLocked(stateVersion) {
		if s.activeSubmit == "" {
			s.activeSubmit = submissionID
		}
		s.workActive = true
	}
	s.mu.Unlock()

	sent := true
	return agent.InputReceipt{
		Submission: submissionID,
		Result:     agent.InputApplied,
		Acceptance: agent.Acceptance{Sent: &sent},
	}, nil
}

func claudeInputNotApplied() agent.InputReceipt {
	sent := false
	return agent.InputReceipt{
		Result:     agent.InputNotApplied,
		Acceptance: agent.Acceptance{Sent: &sent},
	}
}

func (s *session) newSubmissionID(stateVersion uint64) (string, error) {
	submissionID, err := s.provider.newSubmissionID()
	if err != nil {
		s.finishInputWrite(false, stateVersion)
		return "", adapterError(
			agent.ErrorUnavailable,
			ErrorReasonSubmissionIDFailed,
			"create unified submission identity",
			err,
		)
	}
	return submissionID, nil
}

func (s *session) inputBusyLocked() bool {
	return s.submitting || s.injecting
}

func (s *session) finishInputWrite(outcomeUnknown bool, stateVersion uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.submitting = false
	if outcomeUnknown && s.inputWriteMayBeActiveLocked(stateVersion) {
		s.workActive = true
	}
}

func (s *session) inputWriteMayBeActiveLocked(stateVersion uint64) bool {
	return s.stateVersion == stateVersion || s.state == nil || *s.state != agent.StateIdle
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
	target := s.activeSubmit
	if previous := s.interrupt; once && previous.Reusable() {
		s.mu.Unlock()
		return previous.Wait(ctx)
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
	if target == "" {
		s.mu.Unlock()
		receipt.Result = agent.InterruptNoActiveWork
		return receipt, nil
	}
	if once {
		attempt := interrupt.Begin()
		s.interrupt = attempt
		defer func() { attempt.Finish(receipt, err) }()
	}
	s.mu.Unlock()
	if ctx != nil {
		ctx = claudecontrol.WithInterruptWriteAdmission(ctx, func() error {
			s.mu.Lock()
			defer s.mu.Unlock()
			if options.OncePerTarget && (s.closed || s.activeSubmit != target) {
				return &agent.Error{Code: agent.ErrorFailedPrecondition, Message: "interrupt target retired"}
			}
			receipt.Acceptance.Sent = nil
			s.markInterruptWriteLocked(target)
			return nil
		})
	}
	if err := s.native.Interrupt(ctx, claude.InterruptOptions{}); err != nil {
		if receipt.Acceptance.Sent == nil {
			if failure, ok := errors.AsType[*claude.Error](err); ok && failure.Written {
				receipt.Acceptance.Sent = new(true)
			} else if _, rejected := errors.AsType[*claude.ControlError](err); rejected {
				receipt.Acceptance = agent.Acceptance{Sent: new(true), NativeAccepted: new(false)}
			}
		}
		return receipt, nativeOperationError("interrupt", err)
	}
	receipt.Result = agent.InterruptAcknowledged
	receipt.Acceptance = configAccepted()
	return receipt, nil
}

func (s *session) Status() agent.SessionStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.background.Snapshot(s.foregroundStateLocked())
}

func (s *session) foregroundStateLocked() agent.SessionState {
	if s.closed {
		return agent.StateUnknown
	}
	state := eventenvelope.PreviousState(s.state)
	if state == agent.StateUnknown && s.stateVersion != 0 {
		return state
	}
	if state == agent.StateRequiresAction {
		return state
	}
	// A valid Idle observed during the write already settled the foreground.
	if s.activeSubmit != "" || (s.submitting && s.inputWriteMayBeActiveLocked(s.submittingVersion)) {
		return agent.StateRunning
	}
	return state
}

func (s *session) Close(ctx context.Context) error {
	ctx, observation := s.provider.telemetry.Begin(ctx, telemetry.Close)
	reused, err := s.stream.Close(ctx)
	observation.EndLifecycle(reused, err)
	return err
}

func (s *session) Wait(ctx context.Context) error { return s.connection.Wait(ctx) }

func (s *session) closeForOperations() []*pendingInteraction {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.background.Invalidate()
	s.tasks = nil
	s.retiredTaskRuns = nil
	s.discardContextSampleLocked()
	if s.contextSampling.cancel != nil {
		s.contextSampling.cancel()
	}
	return s.interactions.Take(nil)
}

func (s *session) observe() {
	cause, deliveryErr := s.receiveUntilTerminal()
	s.releaseErr = deliveryErr
	if deliveryErr != nil {
		s.native.BeginCleanup()
		_ = s.native.Abort()
	}
	s.stream.ObservationEnded(sessionTerminationError(cause))
}

func (s *session) receiveUntilTerminal() (cause, deliveryErr error) {
	for {
		received, err := s.native.Receive(context.Background())
		if err != nil {
			if errors.Is(err, io.EOF) {
				return s.native.Err(), nil
			}
			if nativeErr := s.native.Err(); nativeErr != nil {
				if decodeErr := claudeDecodeError(nativeErr); decodeErr != nil {
					events, gapErr := s.assistantDecodeGap(decodeErr)
					if gapErr != nil {
						return gapErr, gapErr
					}
					var raw json.RawMessage
					if !s.nativeEvents.Disabled {
						// ParseEvent retains Raw only after validating the outer envelope.
						frame, _ := claude.ParseEvent(decodeErr.Raw)
						if s.ownsNativeFrame(&frame) {
							raw = frame.Raw
						}
					}
					events = append(events, eventenvelope.NativeGap(time.Time{}, nil))
					batch, err := s.nativeEvents.Batch(raw, events)
					if err != nil {
						return err, err
					}
					if pushErr := s.pushEvents(batch); pushErr != nil {
						failure := adapterError(
							agent.ErrorUnavailable,
							agent.ErrorReasonEventDeliveryFailed,
							"deliver Claude decode diagnostic",
							pushErr,
						)
						return failure, failure
					}
				}
				return nativeErr, nil
			}
			return err, nil
		}
		events, convertErr := s.projectReceived(context.Background(), received)
		if pushErr := s.pushEvents(events); pushErr != nil {
			failure := adapterError(
				agent.ErrorUnavailable,
				agent.ErrorReasonEventDeliveryFailed,
				"deliver unified Claude event",
				pushErr,
			)
			return failure, failure
		}
		if convertErr != nil {
			return convertErr, convertErr
		}
	}
}

func (s *session) projectReceived(ctx context.Context, received claude.Received) ([]agent.Event, error) {
	var raw json.RawMessage
	switch received.Kind {
	case claude.ReceivedNative, claudecontrol.LiveConsumed, claudecontrol.LiveUnmapped:
		if s.ownsNativeFrame(received.Event) {
			raw = received.Raw
		}
	case claudecontrol.ContextSummaryObserved, claudecontrol.ModelChangeAccepted:
		if s.ownsNativeFrame(received.Event) {
			raw = received.Event.Raw
		}
	case claude.ReceivedRequest:
		raw = s.ownedNativeObject(received.Raw)
	}

	var events []agent.Event
	var convertErr error
	if received.Kind == claude.ReceivedNative {
		convertErr = verifyResumeInit(s.resume, received.Event)
	}
	if convertErr == nil {
		events, convertErr = s.convertReceived(ctx, received)
	}
	if convertErr != nil {
		events = append(events, eventenvelope.NativeGap(time.Time{}, claudeEventMeta(received, nil)))
	}
	batch, err := s.nativeEvents.Batch(raw, events)
	if err != nil {
		return nil, errors.Join(convertErr, err)
	}
	return batch, convertErr
}

func (s *session) ownsNativeFrame(frame *claude.Event) bool {
	return frame != nil && (frame.SessionID == "" || frame.SessionID == s.ID())
}

// A request can have native answer authority independently of what its
// envelope asserts. Require session ownership before attaching its raw JSON.
func (s *session) ownedNativeObject(raw json.RawMessage) json.RawMessage {
	if s.nativeEvents.Disabled {
		return nil
	}
	var header map[string]json.RawMessage
	if json.Unmarshal(raw, &header) != nil {
		return nil
	}
	if value := header["session_id"]; value != nil {
		var sessionID string
		if json.Unmarshal(value, &sessionID) != nil || (sessionID != "" && sessionID != s.ID()) {
			return nil
		}
	}
	return raw
}

func (s *session) pushEvents(events []agent.Event) error {
	return s.stream.PublishInteractionBatch(events, &s.mu, s.interactions.Publish)
}

func (s *session) updateStateLocked(state agent.SessionState) (*agent.SessionState, string) {
	previous := s.state
	next := state
	s.state = &next
	s.workActive = next != agent.StateIdle
	var cleared string
	if next == agent.StateIdle {
		cleared = s.activeSubmit
		s.activeSubmit = ""
		s.interrupt = nil
		if s.foreground.ambiguous {
			s.foreground = foregroundUsage{}
		}
	}
	s.stateVersion++
	return previous, cleared
}

func (s *session) markUnknownState() *agent.SessionState {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.state
	s.state = nil
	s.workActive = true
	s.stateVersion++
	return previous
}

func effectiveTools(tools agent.ToolOptions) agent.EffectiveTools {
	return agent.EffectiveTools{
		Elicitation:   tools.ElicitationEnabled(),
		RestrictLocal: tools.RestrictLocal,
	}
}
