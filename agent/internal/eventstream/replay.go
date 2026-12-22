package eventstream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/internal/queue"
)

const (
	replayLiveLimit = 1024
	replayLiveBytes = 16 << 20
)

// ReplayRead emits retained events before returning the completion event.
type ReplayRead func(context.Context, func(agent.Event) error) (agent.Event, error)

// replay holds early live events and the history handoff. All mutable fields
// belong to Stream.mu. The history worker has no independent event backlog.
type replay struct {
	source          agent.HistorySource
	read            ReplayRead
	ctx             context.Context
	cancel          context.CancelFunc
	history         chan agent.Event
	advance         chan struct{}
	awaitingAdvance bool
	live            []agent.Event
	liveBytes       int
	deliveryErr     error
	completed       bool
	err             error
}

// EnableReplay must run before any publication, claim, or observation.
func (s *Stream) EnableReplay(source agent.HistorySource, read ReplayRead) {
	ctx, cancel := context.WithCancel(context.Background())
	s.replay = &replay{source: source, read: read, ctx: ctx, cancel: cancel, history: make(chan agent.Event), advance: make(chan struct{})}
}

// ReplaySource returns a detached copy of confirmed attachment evidence.
func (s *Stream) ReplaySource() agent.HistorySource {
	source := s.replay.source
	source.Native = bytes.Clone(source.Native)
	return source
}

func (s *Stream) ReplayDeliveryErr() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.replay == nil {
		return nil
	}
	return s.replay.deliveryErr
}

func (s *Stream) stageReplayLive(events []agent.Event) (staged, accepted bool) {
	r := s.replay
	if r == nil {
		return false, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.discarded || r.completed {
		return false, false
	}
	if r.err != nil {
		return true, false
	}
	if len(events) > replayLiveLimit-len(r.live) {
		r.overflow()
		return true, false
	}
	for _, event := range events {
		encoded, err := json.Marshal(event)
		if err != nil {
			r.failDelivery(err)
			return true, false
		}
		if len(encoded) > replayLiveBytes-r.liveBytes {
			r.overflow()
			return true, false
		}
		r.liveBytes += len(encoded)
	}
	r.live = append(r.live, events...)
	return true, true
}

func (r *replay) overflow() {
	r.failDelivery(&agent.Error{
		Code: agent.ErrorUnavailable, Reason: agent.ErrorReasonReplayBufferOverflow,
		Message: "early live events exceeded the replay buffer limit",
	})
}

func (r *replay) failDelivery(err error) {
	r.deliveryErr = err
	r.fail(err)
}

func replayInterrupted(message string) error {
	return &agent.Error{Code: agent.ErrorUnavailable, Reason: agent.ErrorReasonReplayInterrupted, Message: message}
}

func (r *replay) fail(err error) {
	if r.err != nil {
		return
	}
	if errors.Is(err, io.EOF) {
		err = replayInterrupted("unexpected EOF during replay")
	}
	r.err = err
	r.read = nil
	r.live = nil
	r.cancel()
}

func (s *Stream) nextReplay(ctx context.Context) (agent.Event, error) {
	if ctx == nil {
		return agent.Event{}, queue.ErrNilContext
	}
	r := s.replay
	s.mu.Lock()
	if r.completed {
		s.mu.Unlock()
		return s.events.Pop(ctx)
	}
	if err := ctx.Err(); err != nil {
		r.fail(err)
	}
	if read := r.read; read != nil {
		r.read = nil
		go s.readReplay(r, read)
	}
	awaitingAdvance := r.awaitingAdvance
	s.mu.Unlock()
	if awaitingAdvance {
		select {
		case r.advance <- struct{}{}:
		case <-ctx.Done():
			s.mu.Lock()
			r.fail(ctx.Err())
			s.mu.Unlock()
		case <-r.ctx.Done():
		}
	}

	var event agent.Event
	select {
	case <-ctx.Done():
	case <-r.ctx.Done():
	case event = <-r.history:
	}

	s.mu.Lock()
	if err := ctx.Err(); err != nil {
		r.fail(err)
	}
	// Advance the enumerator only when the caller asks for the following event.
	if r.err == nil {
		if event.Type() != agent.EventReplayCompleted {
			r.awaitingAdvance = true
		} else if err := s.push(r.live); err != nil {
			r.failDelivery(err)
		} else {
			r.live = nil
			r.completed = true
			r.cancel()
		}
	}
	err := r.err
	s.mu.Unlock()
	if err != nil {
		return agent.Event{}, err
	}
	if s.hooks.PreparePublication != nil {
		if record := s.hooks.PreparePublication([]agent.Event{event}); record != nil {
			record()
		}
	}
	return event, nil
}

func (s *Stream) readReplay(r *replay, read ReplayRead) {
	emit := func(event agent.Event) error {
		select {
		case <-r.ctx.Done():
			return r.ctx.Err()
		case r.history <- event:
		}
		select {
		case <-r.ctx.Done():
			return r.ctx.Err()
		case <-r.advance:
			return nil
		}
	}
	marker, err := read(r.ctx, emit)
	if err == nil {
		select {
		case <-r.ctx.Done():
		case r.history <- marker:
		}
		return
	}
	s.mu.Lock()
	r.fail(err)
	s.mu.Unlock()
}
