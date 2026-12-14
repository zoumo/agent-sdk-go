package agentpi

import (
	"context"
	"errors"
	"io"
	"sync"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/corelease"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventenvelope"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventstream"
	"github.com/zoumo/agent-sdk-go/agent/internal/interactionledger"
	"github.com/zoumo/agent-sdk-go/agent/internal/sessionstatus"
	"github.com/zoumo/agent-sdk-go/agent/internal/telemetry"
	"github.com/zoumo/agent-sdk-go/client/pi"
	"github.com/zoumo/agent-sdk-go/internal/pirpc"
	"github.com/zoumo/agent-sdk-go/internal/uuidv4"
	"github.com/zoumo/agent-sdk-go/processenv"
)

var (
	_ agent.Session           = (*session)(nil)
	_ agent.ConfigController  = (*session)(nil)
	_ agent.LocalProcessOwner = (*session)(nil)
)

type session struct {
	background     sessionstatus.Background // Guarded by mu.
	connection     *corelease.Connection
	core           *Core
	native         *pi.Session
	stream         *eventstream.Stream
	nativeEvents   eventenvelope.NativeSource
	tools          agent.EffectiveTools
	shellEnv       bool
	toolApproval   bool
	interactionIDs *interactionledger.Ledger
	interactions   map[agent.InteractionRef]*piInteraction
	mu             sync.Mutex
	closed         bool
	submission     submissionState
	state          agent.SessionState
	usage          *usageSampler
	releaseErr     error
	messageID      string
	stopReason     string
	runError       *agent.ObservedError
}

func newSession(core *Core, native *pi.Session, tools agent.EffectiveTools, extension *sessionExtension, disableNativeEvents bool) *session {
	s := &session{
		core: core, native: native, tools: tools,
		nativeEvents: eventenvelope.NativeSource{
			Envelope:  eventenvelope.Envelope{SessionID: native.ID()},
			AgentType: "pi", Disabled: disableNativeEvents, ReportGap: core.telemetry.RecordMappingGap,
		},
		shellEnv:     extension != nil && extension.shellEnv,
		toolApproval: extension != nil && extension.toolApproval,
	}
	s.tools.Elicitation = extension != nil && extension.elicitation
	if s.toolApproval || s.tools.Elicitation {
		s.interactionIDs = interactionledger.New("pi-")
		s.interactions = make(map[agent.InteractionRef]*piInteraction)
	}
	var extensionErr error
	s.stream = eventstream.New(eventstream.Hooks{
		BeginClose: func(end eventstream.End) {
			if end.Explicit {
				native.BeginClose()
			} else {
				native.BeginCleanup()
			}
			s.closeUsageSampling()
			s.mu.Lock()
			s.closed = true
			s.background.Invalidate()
			s.mu.Unlock()
		},
		CloseEvents: s.closeInteractionEvents,
		CloseNative: func() error {
			err := native.Close()
			extensionErr = extension.remove()
			return operationError("close", errors.Join(err, extensionErr))
		},
		Release: func() {
			s.releaseErr = errors.Join(s.releaseErr, extensionErr, s.stream.ReplayDeliveryErr())
			core.release(s.ID())
			core.leases.SessionClosed(s)
		},
		PreparePublication: core.telemetry.PreparePublication,
	})
	s.connection = core.leases.NewConnection(s.stream.Done(), s.stream.Err)
	return s
}

func (s *session) ID() string { return s.native.ID() }
func (s *session) Capabilities() agent.Capabilities {
	capabilities := agent.Capabilities{
		Prompt: &agent.PromptCapabilities{
			Image: true,
		},
		Permissions: &agent.PermissionCapabilities{
			Presets: &agent.PermissionPresetCapabilities{
				FullAccess: true,
			},
		},
		Tools: &agent.ToolCapabilities{RestrictLocal: true},
		InjectEnv: &agent.InjectEnvCapabilities{
			Process: true,
		},
	}
	if s.toolApproval {
		capabilities.Permissions.ApprovalRequest = true
	}
	if s.tools.Elicitation {
		capabilities.Elicitation = &agent.ElicitationCapabilities{Form: true}
		capabilities.Tools.Elicitation = true
	}
	if s.shellEnv && !s.tools.RestrictLocal {
		capabilities.InjectEnv.Shell = true
	}
	return capabilities
}
func (s *session) EffectiveTools() agent.EffectiveTools { return s.tools }
func (s *session) Events() (agent.EventStream, error)   { return s.stream.Claim() }
func (s *session) Wait(ctx context.Context) error       { return s.connection.Wait(ctx) }

func (s *session) Status() agent.SessionStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.background.Snapshot(s.foregroundStateLocked())
}

func (s *session) foregroundStateLocked() agent.SessionState {
	if s.closed {
		return agent.StateUnknown
	}
	if s.state == agent.StateRequiresAction {
		return s.state
	}
	if s.submission.promptUnknown && s.state != agent.StateRunning {
		return agent.StateUnknown
	}
	if s.submission.active != "" || (s.submission.prompt.id != "" && !s.submission.prompt.settled) {
		return agent.StateRunning
	}
	return s.state
}

func (*session) CancelBackground(context.Context, *agent.BackgroundCancel) error {
	return sessionstatus.UnsupportedCancel()
}

func (s *session) Close(ctx context.Context) error {
	ctx, observation := s.core.telemetry.Begin(ctx, telemetry.Close)
	reused, err := s.stream.Close(ctx)
	s.waitUsageSampling()
	observation.EndLifecycle(reused, err)
	return err
}

func (s *session) observe() {
	var reader pirpc.Reader
	ctx := reader.Context(context.Background())
	for {
		event, err := s.native.Receive(ctx)
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = nil
			}
			s.finishObservation(operationError("receive", err), nil)
			return
		}
		events, projectionErr := s.project(event, reader.Fields)
		reader.Fields = nil // Do not retain the last body while waiting for the next frame.
		err = s.stream.Publish(events)
		if err == nil {
			err = projectionErr
		}
		if err != nil {
			deliveryErr := operationError("event_delivery", err)
			s.native.BeginCleanup()
			_ = s.native.CloseAndDiscard()
			s.finishObservation(deliveryErr, deliveryErr)
			return
		}
		s.afterNativeEvent(event.Type)
	}
}

func (s *session) finishObservation(cause, deliveryErr error) {
	s.releaseErr = deliveryErr
	if process, ok := s.native.LocalProcess(); ok {
		s.releaseErr = errors.Join(s.releaseErr, process.WaitRelease(context.Background()))
	}
	s.stream.ObservationEnded(cause)
}

func closedError() error {
	return &agent.Error{Code: agent.ErrorClosed, Reason: agent.ErrorReasonSessionClosed, Message: "Pi session is closed"}
}

func (s *session) StartOrSteer(ctx context.Context, input agent.Input) (receipt agent.InputReceipt, err error) {
	ctx, observation := s.core.telemetry.BeginSubmission(ctx)
	defer func() { observation.End(receipt, err) }()
	message, images, err := promptContent(input)
	if err != nil {
		return receipt, err
	}
	id, err := uuidv4.New()
	if err != nil {
		return receipt, operationError("submission_id", err)
	}
	admitted, err := s.admitPrompt(id)
	if err != nil {
		return receipt, err
	}
	if !admitted {
		return agent.InputReceipt{Result: agent.InputNotApplied, Acceptance: agent.Acceptance{Sent: new(false)}}, nil
	}

	observation.AfterAdmission(ctx)
	// Pi decides atomically whether to start or steer during prompt admission.
	// A separate get_state probe here could race Pi's own scheduler.
	result, sendErr := s.native.Prompt(ctx, message, images, "steer")
	return s.finishPrompt(result.Disposition, sendErr)
}

func (s *session) Interrupt(ctx context.Context, options agent.InterruptOptions) (receipt agent.InterruptReceipt, err error) {
	ctx, observation := s.core.telemetry.Begin(ctx, telemetry.Interrupt)
	defer func() { observation.End(string(receipt.Result), err) }()
	receipt.Acceptance.Sent = new(false)
	if options.OncePerTarget {
		return receipt, &agent.Error{Code: agent.ErrorUnsupported, Message: "Pi does not support once-per-target interrupts"}
	}
	receipt.Target, err = s.admitInterrupt()
	if err != nil {
		return receipt, err
	}
	if receipt.Target == "" {
		receipt.Result = agent.InterruptNoActiveWork
		return receipt, nil
	}
	defer s.finishInterrupt()
	if err := s.native.Abort(ctx); err != nil {
		receipt.Acceptance = commandAcceptance(err)
		return receipt, operationError("interrupt", err)
	}
	receipt.Result = agent.InterruptAcknowledged
	receipt.Acceptance = agent.Acceptance{Sent: new(true), NativeAccepted: new(true)}
	return receipt, nil
}

func (s *session) SetConfig(ctx context.Context, change agent.ConfigChange) (agent.ConfigReceipt, error) {
	receipt := agent.ConfigReceipt{Change: change, Acceptance: agent.Acceptance{Sent: new(false)}}
	if err := change.Validate(); err != nil {
		return receipt, err
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return receipt, closedError()
	}
	var err error
	switch change.ID {
	case agent.ConfigEffort:
		if err := validateThinkingLevel(change.Value); err != nil {
			return receipt, err
		}
		err = s.native.SetThinkingLevel(ctx, change.Value)
	case agent.ConfigModel:
		if s.core.config.Provider == "" {
			return receipt, unsupported("model_provider_required", "Pi model changes require a configured provider")
		}
		err = s.native.SetModel(ctx, s.core.config.Provider, change.Value)
	}
	if err != nil {
		receipt.Acceptance = commandAcceptance(err)
		return receipt, operationError("set_config", err)
	}
	receipt.Acceptance = agent.Acceptance{Sent: new(true), NativeAccepted: new(true)}
	if change.ID == agent.ConfigEffort {
		err = checkThinkingLevel(ctx, s.native, change.Value)
		return receipt, operationError("set_config", err)
	}
	s.invalidateUsageContext()
	return receipt, nil
}

func checkThinkingLevel(ctx context.Context, native *pi.Session, requested string) error {
	state, err := native.State(ctx)
	if err != nil {
		return err
	}
	if state.ThinkingLevel != requested {
		return unsupported("thinking_level_unsupported", "Pi selected thinking level "+state.ThinkingLevel+" instead of "+requested)
	}
	return nil
}

func validateThinkingLevel(level string) error {
	switch level {
	case "", "off", "minimal", "low", "medium", "high", "xhigh", "max":
		return nil
	default:
		return &agent.Error{Code: agent.ErrorInvalidArgument, Reason: "thinking_level_invalid", Message: "Unknown Pi thinking level"}
	}
}

func commandAcceptance(err error) agent.Acceptance {
	var rejected *pi.CommandError
	var dispatched *pi.DispatchError
	switch {
	case errors.As(err, &rejected):
		return agent.Acceptance{Sent: new(true), NativeAccepted: new(false)}
	case errors.As(err, &dispatched):
		if dispatched.Sent {
			return agent.Acceptance{Sent: new(true)}
		}
		return agent.Acceptance{}
	default:
		return agent.Acceptance{Sent: new(false)}
	}
}

func promptContent(input agent.Input) (string, []pi.Image, error) {
	if err := input.Validate(); err != nil {
		return "", nil, err
	}
	var text string
	var seenText bool
	var images []pi.Image
	for _, b := range input.Content {
		switch {
		case b.Text != nil:
			if seenText || b.Text.Annotations != nil || len(images) != 0 {
				return "", nil, unsupported(agent.ErrorReasonContentBlockUnsupported, "Pi supports one unannotated text block before images")
			}
			text = b.Text.Text
			seenText = true
		case b.Image != nil && b.Image.Annotations == nil && b.Image.URI == nil:
			images = append(images, pi.Image{Type: "image", Data: b.Image.Data, MIMEType: b.Image.MIMEType})
		default:
			return "", nil, unsupported(agent.ErrorReasonContentBlockUnsupported, "Pi accepts text followed by image blocks")
		}
	}
	return text, images, nil
}

func operationError(op string, err error) error {
	if err == nil || agent.CodeOf(err) != "" {
		return err
	}
	if validation, ok := errors.AsType[*processenv.ValidationError](err); ok {
		return &agent.Error{Code: agent.ErrorInvalidArgument, Reason: agent.ErrorReasonEnvironmentInvalid, Message: validation.Error(), Cause: err}
	}
	code := agent.ErrorUnavailable
	var rejection *pi.CommandError
	var dispatched *pi.DispatchError
	switch {
	case errors.As(err, &rejection):
		code = agent.ErrorNativeRejected
	case errors.As(err, &dispatched):
		code = agent.ErrorOutcomeUnknown
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	}
	return &agent.Error{Code: code, Reason: agent.ErrorReasonForCode(op, code), Message: "Pi " + op + " failed", Cause: err}
}
