package antigravity

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"sync"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventenvelope"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventstream"
	"github.com/zoumo/agent-sdk-go/agent/internal/interactionledger"
	native "github.com/zoumo/agent-sdk-go/client/antigravity"
)

type session struct {
	client   *native.Client
	envelope eventenvelope.Envelope
	stream   *eventstream.Stream
	caps     agent.Capabilities
	redact   redactor
	ledger   *interactionledger.Ledger

	mu            sync.Mutex
	closed        bool
	writing       string
	interrupting  bool
	workID        string
	cancelledWork string
	prompts       map[string]bool
	interactions  map[agent.InteractionRef]*interaction

	// Only the observation goroutine projects message and tool identity.
	messageKind string
	messageID   string
	tools       map[string]toolIdentity
}

var (
	_ agent.Session          = (*session)(nil)
	_ agent.ConfigController = (*session)(nil)
)

func newSession(core *Core, client *native.Client, id string, caps agent.Capabilities, redact redactor) *session {
	s := &session{
		client: client, envelope: eventenvelope.Envelope{SessionID: id}, caps: caps, redact: redact,
		ledger: interactionledger.New("antigravity-"), prompts: make(map[string]bool),
		interactions: make(map[agent.InteractionRef]*interaction), tools: make(map[string]toolIdentity),
	}
	var closeErr error
	s.stream = eventstream.New(eventstream.Hooks{
		BeginClose: func(eventstream.End) {
			s.mu.Lock()
			s.closed = true
			s.mu.Unlock()
		},
		CloseNative: func() error {
			closeErr = operationError("close", false, client.Close(), s.redact)
			return closeErr
		},
		FinalCause:  func() error { return closeErr },
		CloseEvents: s.closeInteractionEvents,
		Release:     func() { core.leases.SessionClosed(s) },
	})
	return s
}

func (s *session) ID() string                       { return s.envelope.SessionID }
func (s *session) Capabilities() agent.Capabilities { return s.caps.Clone() }
func (*session) EffectiveTools() agent.EffectiveTools {
	return agent.EffectiveTools{Elicitation: true}
}
func (s *session) Events() (agent.EventStream, error) { return s.stream.Claim() }
func (s *session) Done() <-chan struct{}              { return s.stream.Done() }
func (s *session) Err() error                         { return s.stream.Err() }

func (s *session) Close(ctx context.Context) error {
	_, err := s.stream.Close(ctx)
	return err
}

func (s *session) observe() {
	for {
		event, err := s.client.Receive(context.Background())
		if err != nil {
			if errors.Is(err, native.ErrClosed) {
				err = nil
			}
			s.stream.ObservationEnded(operationError("receive", false, err, s.redact))
			return
		}
		if err := s.project(event); err != nil {
			s.stream.ObservationEnded(operationError("event_delivery", false, err, s.redact))
			return
		}
	}
}

func (s *session) StartOrSteer(ctx context.Context, input agent.Input) (agent.InputReceipt, error) {
	notApplied := agent.InputReceipt{Result: agent.InputNotApplied, Acceptance: agent.Acceptance{Sent: new(false)}}
	blocks, err := promptContent(input)
	if err != nil {
		return notApplied, err
	}
	if err := ctx.Err(); err != nil {
		return notApplied, err
	}
	id := rand.Text()
	s.mu.Lock()
	switch {
	case s.closed:
		s.mu.Unlock()
		return notApplied, closedError()
	case s.writing != "" || s.interrupting:
		s.mu.Unlock()
		return notApplied, nil
	}
	previouslyCancelled := s.cancelledWork
	s.writing = id
	s.cancelledWork = ""
	s.prompts[id] = false
	s.mu.Unlock()

	// The native client transfers admitted prompts to its lifetime. The call
	// returns on confirmed write, even if native work is still in progress.
	written := make(chan error, 1)
	go s.prompt(ctx, id, previouslyCancelled, blocks, written)
	if err := <-written; err != nil {
		return notApplied, err
	}
	return agent.InputReceipt{
		Submission: id, Result: agent.InputAppliedBestEffort,
		Acceptance: agent.Acceptance{Sent: new(true)},
	}, nil
}

func (s *session) prompt(ctx context.Context, id, previouslyCancelled string, blocks []native.ContentBlock, written chan<- error) {
	response, err := s.client.Prompt(ctx, s.ID(), blocks, native.PromptOptions{
		ObservationID: id,
		OnSent: func() {
			s.mu.Lock()
			if s.writing == id {
				s.writing = ""
			}
			if _, pending := s.prompts[id]; pending {
				s.prompts[id] = true
				if s.workID == "" {
					s.workID = id
				}
			}
			s.mu.Unlock()
			written <- nil
		},
	})
	if response.Sent {
		return // The ordered native observation settles the response.
	}
	s.mu.Lock()
	if s.writing == id {
		s.writing = ""
	}
	if s.cancelledWork == "" && s.workID == previouslyCancelled {
		s.cancelledWork = previouslyCancelled
	}
	delete(s.prompts, id)
	s.mu.Unlock()
	written <- operationError("prompt", false, err, s.redact)
}

func promptContent(input agent.Input) ([]native.ContentBlock, error) {
	if err := input.Validate(); err != nil {
		return nil, err
	}
	blocks := make([]native.ContentBlock, 0, len(input.Content))
	for _, block := range input.Content {
		switch {
		case block.Audio != nil:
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

func (s *session) Interrupt(ctx context.Context, _ agent.InterruptOptions) (agent.InterruptReceipt, error) {
	s.mu.Lock()
	target := s.workID
	switch {
	case s.closed:
		s.mu.Unlock()
		return agent.InterruptReceipt{}, closedError()
	case target == "":
		s.mu.Unlock()
		return agent.InterruptReceipt{Result: agent.InterruptNoActiveWork}, nil
	case s.cancelledWork == target:
		s.mu.Unlock()
		return agent.InterruptReceipt{Target: target, Result: agent.InterruptAcknowledged}, nil
	case s.interrupting:
		s.mu.Unlock()
		return agent.InterruptReceipt{Target: target}, &agent.Error{
			Code: agent.ErrorFailedPrecondition, Reason: "session_write_in_progress",
			Message: "an Antigravity prompt or interrupt write is in progress",
		}
	}
	s.interrupting = true
	s.mu.Unlock()

	completed, err := s.client.CancelSessionWithCompletion(ctx, s.ID())
	if completed != nil {
		go func() { _ = s.finishInterrupt(<-completed) }()
		return agent.InterruptReceipt{Target: target}, operationError("interrupt", true, err, s.redact)
	}
	if err := s.finishInterrupt(err); err != nil {
		return agent.InterruptReceipt{Target: target}, operationError("interrupt", false, err, s.redact)
	}
	return agent.InterruptReceipt{Target: target, Result: agent.InterruptAcknowledged}, nil
}

func (s *session) finishInterrupt(err error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.interrupting = false
	if err != nil || s.closed {
		return err
	}
	s.cancelledWork = s.workID
	return s.expireInteractionsLocked("work_interrupted")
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
	return receipt, operationError("set_config", response.Sent, err, s.redact)
}
