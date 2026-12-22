package eventstream

import (
	"context"
	"sync"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/internal/queue"
)

type End struct {
	Explicit bool
	Cause    error
}

type Hooks struct {
	BeginClose  func(End)
	CloseEvents func(End) []agent.Event
	CloseNative func() error
	FinalCause  func() error
	Release     func()
	// PreparePublication snapshots data before delivery and returns a callback
	// that runs only after the queue accepts the batch.
	PreparePublication func([]agent.Event) func()
}

type Stream struct {
	hooks  Hooks
	events queue.Queue[agent.Event]
	replay *replay

	mu              sync.Mutex
	claimed         bool
	discarded       bool
	closing         bool
	explicitClose   bool
	observed        bool
	end             End
	closeErr        error
	observationDone chan struct{}
	done            chan struct{}
}

func New(hooks Hooks) *Stream {
	return &Stream{
		hooks:           hooks,
		observationDone: make(chan struct{}),
		done:            make(chan struct{}),
	}
}

func (s *Stream) Claim() (agent.EventStream, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.explicitClose {
		return nil, &agent.Error{
			Code:    agent.ErrorClosed,
			Reason:  agent.ErrorReasonSessionClosed,
			Message: "session is closed",
		}
	}
	if s.claimed {
		return nil, &agent.Error{
			Code:    agent.ErrorFailedPrecondition,
			Reason:  agent.ErrorReasonEventsAlreadyClaimed,
			Message: "the session event stream has already been claimed",
		}
	}
	s.claimed = true
	return &reader{stream: s}, nil
}

func (s *Stream) Publish(events []agent.Event) error {
	_, err := s.publish(events, nil, nil)
	return err
}

// PublishInteractionBatch synchronizes request admission with an adapter's
// interaction registry. markAdmitted runs with mu held after the batch is
// accepted. Telemetry runs outside that critical section.
func (s *Stream) PublishInteractionBatch(
	events []agent.Event,
	mu *sync.Mutex,
	markAdmitted func(agent.InteractionRef),
) error {
	_, err := s.TryPublishInteractionBatch(events, mu, markAdmitted)
	return err
}

func (s *Stream) TryPublishInteractionBatch(
	events []agent.Event,
	mu *sync.Mutex,
	markAdmitted func(agent.InteractionRef),
) (bool, error) {
	var refs []agent.InteractionRef
	for _, event := range events {
		if request, ok := event.Payload.(agent.InteractionRequestedPayload); ok {
			refs = append(refs, request.Interaction)
		}
	}
	if len(refs) == 0 {
		return s.publish(events, nil, nil)
	}
	return s.publish(events, mu, func() {
		for _, ref := range refs {
			markAdmitted(ref)
		}
	})
}

func (s *Stream) publish(events []agent.Event, mu *sync.Mutex, markAdmitted func()) (bool, error) {
	if len(events) == 0 {
		return true, nil
	}
	var recordPublication func()
	if s.hooks.PreparePublication != nil {
		recordPublication = s.hooks.PreparePublication(events)
	}
	if mu != nil {
		mu.Lock()
	}
	staged, accepted := s.stageReplayLive(events)
	var err error
	if !staged {
		err = s.push(events)
		accepted = err == nil
	}
	if mu != nil {
		if accepted {
			markAdmitted()
		}
		mu.Unlock()
	}
	if accepted && recordPublication != nil {
		recordPublication()
	}
	return accepted, err
}

func (s *Stream) push(events []agent.Event) error {
	items := make([]queue.Item[agent.Event], len(events))
	for i, event := range events {
		items[i] = queue.Item[agent.Event]{Value: event, Bytes: 1}
	}
	return s.events.PushBatch(items)
}

// Close waits for cleanup and reports whether cleanup had already begun.
func (s *Stream) Close(context.Context) (bool, error) {
	began := s.begin(End{Explicit: true}, false)
	<-s.done
	s.mu.Lock()
	claimed, discarded := s.claimed, s.discarded
	s.mu.Unlock()
	if !claimed || discarded {
		// Explicit close forbids a future Claim, including after natural
		// termination. A discarded reader has also opted out of draining.
		_ = s.events.Abort(nil)
	}
	return !began, s.closeErr
}

func (s *Stream) discard() {
	s.mu.Lock()
	s.discarded = true
	// Close the queue before replay publishers can observe discarded.
	_ = s.events.Abort(nil)
	if s.replay != nil && !s.replay.completed {
		s.replay.fail(&agent.Error{
			Code:    agent.ErrorClosed,
			Reason:  agent.ErrorReasonSessionClosed,
			Message: "event stream discarded",
		})
	}
	s.mu.Unlock()
}

func (s *Stream) ObservationEnded(cause error) {
	s.begin(End{Cause: cause}, true)
}

func (s *Stream) Done() <-chan struct{} { return s.done }

func (s *Stream) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.end.Cause
}

func (s *Stream) begin(end End, observed bool) bool {
	s.mu.Lock()
	if end.Explicit {
		s.explicitClose = true
	}
	if observed && !s.observed {
		s.observed = true
		s.end.Cause = end.Cause
		close(s.observationDone)
	}
	if s.replay != nil && !s.replay.completed {
		cause := end.Cause
		switch {
		case end.Explicit:
			cause = &agent.Error{Code: agent.ErrorClosed, Reason: agent.ErrorReasonSessionClosed, Message: "session closed during replay"}
		case cause == nil:
			cause = replayInterrupted("live observation ended before replay completed")
		}
		s.replay.fail(cause)
	}
	if s.closing {
		s.mu.Unlock()
		return false
	}
	s.closing = true
	s.end.Explicit = end.Explicit
	begin := s.end
	s.mu.Unlock()

	if s.hooks.BeginClose != nil {
		s.hooks.BeginClose(begin)
	}
	go s.finish()
	return true
}

func (s *Stream) finish() {
	if s.hooks.CloseNative != nil {
		s.closeErr = s.hooks.CloseNative()
	}
	<-s.observationDone
	s.mu.Lock()
	end := s.end
	s.mu.Unlock()
	if end.Cause == nil && s.hooks.FinalCause != nil {
		end.Cause = s.hooks.FinalCause()
		s.mu.Lock()
		s.end.Cause = end.Cause
		s.mu.Unlock()
	}
	if s.hooks.CloseEvents != nil {
		_ = s.Publish(s.hooks.CloseEvents(end))
	}
	_ = s.events.Close(end.Cause)
	if s.hooks.Release != nil {
		s.hooks.Release()
	}
	close(s.done)
}

type reader struct {
	stream *Stream
}

func (r *reader) Next(ctx context.Context) (agent.Event, error) {
	if r.stream.replay != nil {
		return r.stream.nextReplay(ctx)
	}
	return r.stream.events.Pop(ctx)
}

func (r *reader) Discard() {
	r.stream.discard()
}
