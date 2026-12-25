package antigravity

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"sync"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/corelease"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventenvelope"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventstream"
	"github.com/zoumo/agent-sdk-go/agent/internal/interactionledger"
	"github.com/zoumo/agent-sdk-go/agent/internal/sessionstatus"
	native "github.com/zoumo/agent-sdk-go/client/antigravity"
	"github.com/zoumo/agent-sdk-go/internal/antigravitycontrol"
)

type session struct {
	background   sessionstatus.Background // Guarded by mu.
	connection   *corelease.Connection
	client       *native.Client
	envelope     eventenvelope.Envelope
	stream       *eventstream.Stream
	nativeEvents eventenvelope.NativeSource
	caps         agent.Capabilities
	ledger       *interactionledger.Ledger
	process      *native.LocalProcess
	done         chan struct{}

	deliveryErr  error
	mu           sync.Mutex
	closed       bool
	state        agent.SessionState
	writing      *pendingPrompt
	interrupting bool
	workID       string
	prompts      map[string]*antigravitycontrol.PromptWriteState
	interactions map[agent.InteractionRef]*interaction

	// The startup and lifetime observers project message and tool identity in sequence.
	preview       messagePreview
	startedPrompt *antigravitycontrol.PromptWriteState
	resumeChunks  map[resumeChunkKey]string
	// agy emits a zero context while initializing a prompt. Zero becomes a real
	// observation only after this attachment has seen a positive reading.
	contextSeen bool
	tools       map[string]toolIdentity
}

type pendingPrompt struct {
	id      string
	write   native.PromptWrite
	state   antigravitycontrol.PromptWriteState
	written chan error
}

var (
	_ agent.Session           = (*session)(nil)
	_ agent.ConfigController  = (*session)(nil)
	_ agent.LocalProcessOwner = (*session)(nil)
)

func newSession(core *Core, client *native.Client, id string, caps agent.Capabilities, disableNativeEvents bool) *session {
	s := &session{
		client: client, envelope: eventenvelope.Envelope{SessionID: id}, caps: caps,
		ledger: interactionledger.New("antigravity-"), prompts: make(map[string]*antigravitycontrol.PromptWriteState),
		interactions: make(map[agent.InteractionRef]*interaction), tools: make(map[string]toolIdentity),
	}
	s.nativeEvents = eventenvelope.NativeSource{
		Envelope: s.envelope, AgentType: "antigravity", Disabled: disableNativeEvents,
		ReportGap: core.telemetry.RecordMappingGap,
	}
	if process, ok := client.LocalProcess(); ok {
		s.process = process
		s.done = make(chan struct{})
	}
	var (
		closeErr     error
		closeProcess bool
	)
	s.stream = eventstream.New(eventstream.Hooks{
		BeginClose: func(end eventstream.End) {
			s.mu.Lock()
			s.closed = true
			s.background.Invalidate()
			s.mu.Unlock()
			if end.Explicit && s.process != nil {
				closeProcess = true
				client.BeginClose()
			}
		},
		CloseNative: func() error {
			if s.process != nil && !closeProcess {
				return nil
			}
			closeErr = operationError("close", false, client.Close())
			return closeErr
		},
		FinalCause:         func() error { return closeErr },
		PreparePublication: core.telemetry.PreparePublication,
		CloseEvents:        s.closeInteractionEvents,
		Release: func() {
			if s.process == nil {
				core.leases.SessionClosed(s)
				return
			}
			go func() {
				<-s.stream.Done()
				<-client.Done()
				// Cleanup can finish with the child still alive or its exit unconfirmed.
				if _, err := s.process.WaitExit(context.Background()); err != nil {
					return
				}
				core.leases.SessionClosed(s)
				close(s.done)
			}()
		},
	})
	done := s.stream.Done()
	if s.process != nil {
		done = s.done
	}
	s.connection = core.leases.NewConnection(done, s.stream.Err)
	return s
}

func (s *session) ID() string                       { return s.envelope.SessionID }
func (s *session) Capabilities() agent.Capabilities { return s.caps.Clone() }
func (*session) EffectiveTools() agent.EffectiveTools {
	return agent.EffectiveTools{Elicitation: true}
}
func (s *session) Events() (agent.EventStream, error) { return s.stream.Claim() }
func (s *session) Wait(ctx context.Context) error     { return s.connection.Wait(ctx) }

func (s *session) Status() agent.SessionStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.background.Snapshot(s.foregroundStateLocked())
}

func (s *session) foregroundStateLocked() agent.SessionState {
	if s.closed {
		return agent.StateUnknown
	}
	for _, entry := range s.interactions {
		if entry.workID == s.workID && s.workID != "" {
			return agent.StateRequiresAction
		}
	}
	if s.workID != "" || len(s.prompts) != 0 && (s.writing == nil || len(s.prompts) > 1 || s.writing.state.Attempted()) {
		return agent.StateRunning
	}
	if s.state == "" {
		return agent.StateUnknown
	}
	return s.state
}

func (s *session) Close(ctx context.Context) error {
	_, err := s.stream.Close(ctx)
	if s.process != nil {
		if err == nil {
			// Shut down the child if observation ended first at stdout EOF.
			err = operationError("close", false, s.client.Close())
		}
		if err != nil {
			// Read any retained exit without waiting past a cleanup failure.
			probe, cancel := context.WithCancel(context.Background())
			cancel()
			if _, waitErr := s.process.WaitExit(probe); waitErr != nil { //nolint:contextcheck // Cancellation makes this a retained-result check.
				return err
			}
		}
		<-s.done
	}
	return err
}

func (s *session) observe() {
	for {
		event, err := s.client.Receive(context.Background())
		if err != nil {
			if errors.Is(err, native.ErrClosed) {
				err = nil
			}
			s.stream.ObservationEnded(operationError("receive", false, err))
			return
		}
		if err := s.project(event); err != nil {
			s.deliveryErr = operationError("event_delivery", false, err)
			s.client.BeginClose()
			drainNativeEvents(context.Background(), s.client)
			s.stream.ObservationEnded(s.deliveryErr)
			return
		}
	}
}

func drainNativeEvents(ctx context.Context, client *native.Client) {
	for {
		if _, err := client.Receive(ctx); err != nil {
			return
		}
	}
}

// observeStartupReply projects the ready prefix through the matched reply
// before issuing another startup RPC.
// The lifetime observer takes over only after the lease is registered.
func (s *session) observeStartupReply(ctx context.Context, raw json.RawMessage, resuming bool) error {
	for {
		event, err := s.client.Receive(ctx)
		if err != nil {
			return operationError("receive", false, err)
		}
		if err := s.project(event); err != nil {
			return operationError("event_delivery", false, err)
		}
		if resuming {
			s.rememberResumeChunk(event.Update, event.Raw)
		}
		if bytes.Equal(event.Raw, raw) {
			return ctx.Err()
		}
	}
}

func (s *session) StartOrSteer(ctx context.Context, input agent.Input) (agent.InputReceipt, error) {
	notApplied := agent.InputReceipt{Result: agent.InputNotApplied, Acceptance: agent.Acceptance{Sent: new(false)}}
	blocks, err := promptContent(input, s.caps.Supports(agent.CapabilityPromptAudio))
	if err != nil {
		return notApplied, err
	}
	if err := ctx.Err(); err != nil {
		return notApplied, err
	}
	pending := &pendingPrompt{id: rand.Text(), written: make(chan error, 1)}
	s.mu.Lock()
	switch {
	case s.closed:
		s.mu.Unlock()
		return notApplied, closedError()
	case s.writing != nil || s.interrupting:
		s.mu.Unlock()
		return notApplied, nil
	}
	s.writing = pending
	s.prompts[pending.id] = &pending.state
	s.mu.Unlock()

	// The native client transfers admitted prompts to its lifetime. The call
	// returns on confirmed write, even if native work is still in progress.
	go s.prompt(ctx, pending, blocks)
	select {
	case err = <-pending.written:
	case <-ctx.Done():
		select {
		case err = <-pending.written:
		default:
			s.mu.Lock()
			if s.writing == pending {
				if pending.write.Withdraw() || !pending.write.Started() {
					s.writing = nil
					delete(s.prompts, pending.id)
					s.mu.Unlock()
					return notApplied, ctx.Err()
				}
				s.mu.Unlock()
				return agent.InputReceipt{}, operationError("prompt", true, ctx.Err())
			}
			s.mu.Unlock()
			err = <-pending.written
		}
	}
	if errors.Is(err, native.ErrPromptWithdrawn) {
		return notApplied, nil
	} else if err != nil {
		return notApplied, err
	}
	return agent.InputReceipt{
		Submission: pending.id, Result: agent.InputApplied,
		Acceptance: agent.Acceptance{Sent: new(true)},
	}, nil
}

func (s *session) prompt(ctx context.Context, pending *pendingPrompt, blocks []native.ContentBlock) {
	ctx = antigravitycontrol.WithPromptWriteState(ctx, &pending.state)
	response, err := s.client.Prompt(ctx, s.ID(), blocks, native.PromptOptions{
		Write:         &pending.write,
		ObservationID: pending.id,
		OnSent: func() {
			s.mu.Lock()
			s.writing = nil
			if s.prompts[pending.id] != nil && s.workID == "" {
				s.workID = pending.id
			}
			s.mu.Unlock()
			pending.written <- nil
		},
	})
	if response.Sent {
		return // The ordered native observation settles the response.
	}
	s.mu.Lock()
	if s.writing == pending {
		if len(response.Raw) == 0 {
			delete(s.prompts, pending.id)
		}
		s.writing = nil
		pending.written <- operationError("prompt", false, err)
	}
	s.mu.Unlock()
}

func promptContent(input agent.Input, audio bool) ([]native.ContentBlock, error) {
	if err := input.Validate(); err != nil {
		return nil, err
	}
	blocks := make([]native.ContentBlock, 0, len(input.Content))
	for _, block := range input.Content {
		switch {
		case block.Audio != nil && !audio:
			return nil, unsupported(agent.ErrorReasonContentBlockUnsupported, "Antigravity does not support audio input")
		case block.ResourceLink != nil && len(block.ResourceLink.Icons) != 0:
			return nil, unsupported(agent.ErrorReasonContentBlockUnsupported, "Antigravity ACP resource links do not support icons")
		}
		// Both layers use ACP content shapes. Encoding also snapshots all the
		// caller-owned content before the prompt outlives the admission call.
		wire, err := json.Marshal(block)
		if err != nil {
			return nil, err
		}
		var converted native.ContentBlock
		if err := json.Unmarshal(wire, &converted); err != nil {
			return nil, err
		}
		blocks = append(blocks, converted)
	}
	return blocks, nil
}

func (s *session) Interrupt(ctx context.Context, options agent.InterruptOptions) (agent.InterruptReceipt, error) {
	if options.OncePerTarget {
		return agent.InterruptReceipt{Acceptance: agent.Acceptance{Sent: new(false)}},
			&agent.Error{Code: agent.ErrorUnsupported, Message: "Antigravity does not support once-per-target interrupts"}
	}
	s.mu.Lock()
	receipt := agent.InterruptReceipt{Acceptance: agent.Acceptance{Sent: new(false)}}
	target := s.workID
	if target == "" && s.writing != nil {
		target = s.writing.id
	}
	switch {
	case s.closed:
		s.mu.Unlock()
		return receipt, closedError()
	case target == "" && !s.interrupting:
		s.mu.Unlock()
		receipt.Result = agent.InterruptNoActiveWork
		return receipt, nil
	case s.interrupting:
		s.mu.Unlock()
		return receipt, &agent.Error{
			Code: agent.ErrorFailedPrecondition, Reason: "session_write_in_progress",
			Message: "an Antigravity prompt or interrupt write is in progress",
		}
	}
	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		return receipt, err
	}
	if pending := s.writing; pending != nil && pending.write.Withdraw() {
		s.writing = nil
		delete(s.prompts, pending.id)
		pending.written <- native.ErrPromptWithdrawn
	}
	s.interrupting = true
	eventErr := s.publishNative(nil, s.expireInteractionEventsLocked(nil, "work_interrupted"))
	s.mu.Unlock()

	completed, err := s.client.CancelSessionWithCompletion(ctx, s.ID())
	if completed != nil {
		go func() {
			for range completed {
				s.finishInterrupt()
			}
		}()
		receipt.Acceptance.Sent = nil
		return receipt, operationError("interrupt", true, err)
	}
	s.finishInterrupt()
	if err != nil {
		unknown := errors.Is(err, native.ErrCancelOutcomeUnknown)
		if unknown {
			receipt.Acceptance.Sent = nil
		}
		return receipt, operationError("interrupt", unknown, err)
	}
	receipt.Result = agent.InterruptAcknowledged
	receipt.Acceptance.Sent = new(true)
	return receipt, eventErr
}

func (s *session) finishInterrupt() {
	s.mu.Lock()
	s.interrupting = false
	s.mu.Unlock()
}

func (s *session) SetConfig(ctx context.Context, change agent.ConfigChange) (agent.ConfigReceipt, error) {
	receipt, _, err := s.setConfig(ctx, change)
	return receipt, err
}

func (s *session) setConfig(ctx context.Context, change agent.ConfigChange) (agent.ConfigReceipt, json.RawMessage, error) {
	receipt := agent.ConfigReceipt{Change: change, Acceptance: agent.Acceptance{Sent: new(false)}}
	if err := change.Validate(); err != nil {
		return receipt, nil, err
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return receipt, nil, closedError()
	}

	id := string(change.ID)
	if change.ID == agent.ConfigEffort {
		id = "thought_level"
	}
	response, err := s.client.SetSessionConfigOption(ctx, s.ID(), id, change.Value)
	receipt.Acceptance.Sent = new(response.Sent)
	var rejection *native.RPCError
	switch {
	case err == nil:
		receipt.Acceptance.NativeAccepted = new(true)
	case errors.As(err, &rejection):
		receipt.Acceptance.NativeAccepted = new(false)
	}
	return receipt, response.Raw, operationError("set_config", response.Sent, err)
}
