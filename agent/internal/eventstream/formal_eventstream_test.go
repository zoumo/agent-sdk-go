package eventstream_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventenvelope"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventstream"
	"github.com/zoumo/agent-sdk-go/agent/internal/historyreader"
)

func formalLive(index int) agent.Event {
	event := replayNote("live-"+strconv.Itoa(index), "message")
	event.EventID = fmt.Sprintf("10000000-0000-4000-8000-%012d", index)
	return event
}

func formalHistory(index int) agent.Event {
	id := "history-" + strconv.Itoa(index)
	event := replayNote(id, "retained")
	event.EventID = fmt.Sprintf("20000000-0000-4000-8000-%012d", index)
	event.Replay = &agent.ReplaySource{NativeRecordID: id, Native: []byte(`{"record":true}`)}
	return event
}

func formalEmpty(context.Context, func(agent.Event) error) (agent.Event, error) {
	return replayMarker(), nil
}

type formalStream struct {
	*eventstream.Stream
	reader agent.EventStream
	ctx    context.Context
}

func openFormalStream(t *testing.T, read eventstream.ReplayRead, hooks eventstream.Hooks) formalStream {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 10*time.Second)
	var stream *eventstream.Stream
	hooks.BeginClose = func(end eventstream.End) {
		if end.Explicit {
			stream.ObservationEnded(nil)
		}
	}
	stream = eventstream.New(hooks)
	stream.EnableReplay(agent.HistorySource{SessionID: "saved"}, read)
	reader, err := stream.Claim()
	require.NoError(t, err)
	t.Cleanup(func() {
		defer cancel()
		stream.ObservationEnded(nil)
		select {
		case <-stream.Done():
		case <-ctx.Done():
			t.Fatal("stream cleanup deadline")
		}
		reader.(agent.DiscardableEventStream).Discard()
	})
	return formalStream{Stream: stream, reader: reader, ctx: ctx}
}

func (stream formalStream) expect(t *testing.T, want agent.Event) {
	t.Helper()
	got, err := stream.reader.Next(stream.ctx)
	require.NoError(t, err)
	require.Equalf(t, want.EventID, got.EventID, "expected %s got %s/%s", want.Type(), got.Type(), got.ItemID)
	require.Equal(t, want, got)
}

func (stream formalStream) terminal(t *testing.T, want error) {
	t.Helper()
	for range 2 {
		got, err := stream.reader.Next(stream.ctx)
		require.Empty(t, got)
		require.Samef(t, want, err, "first=%v repeated=%v", want, err)
	}
}

func (stream formalStream) closeSession(t *testing.T) {
	t.Helper()
	closed := make(chan error, 1)
	go func() {
		_, err := stream.Close(stream.ctx)
		closed <- err
	}()
	require.NoError(t, formalWait(t, stream.ctx, closed))
}

type formalResult struct {
	event agent.Event
	err   error
}

func (stream formalStream) pending(t *testing.T, ctx context.Context) <-chan formalResult {
	t.Helper()
	result := make(chan formalResult, 1)
	go func() {
		event, err := stream.reader.Next(ctx)
		result <- formalResult{event, err}
	}()
	synctest.Wait()
	require.Empty(t, result)
	return result
}

func formalWait[Value any](t *testing.T, ctx context.Context, result <-chan Value) Value {
	t.Helper()
	select {
	case value := <-result:
		return value
	case <-ctx.Done():
		t.Fatal("barrier deadline")
		var zero Value
		return zero
	}
}

func TestFormalEventStreamEmpty(t *testing.T) {
	early, late := formalLive(1), formalLive(2)
	var stream formalStream
	stream = openFormalStream(t, formalEmpty, eventstream.Hooks{
		PreparePublication: func(events []agent.Event) func() {
			if events[0].Type() == agent.EventReplayCompleted {
				return func() { require.NoError(t, stream.Publish([]agent.Event{late})) }
			}
			return nil
		},
	})
	require.NoError(t, stream.Publish([]agent.Event{early}))
	first, err := stream.reader.Next(stream.ctx)
	require.NoError(t, err)
	second, err := stream.reader.Next(stream.ctx)
	require.NoError(t, err)
	require.Equalf(t, []agent.Event{replayMarker(), early}, []agent.Event{first, second},
		"first=%s second=%s/%s", first.Type(), second.Type(), second.ItemID)
	stream.expect(t, late)
	stream.ObservationEnded(nil)
	stream.terminal(t, io.EOF)
}

func TestFormalEventStreamBatch(t *testing.T) {
	stream := openFormalStream(t, formalEmpty, eventstream.Hooks{})
	require.NoError(t, stream.Publish([]agent.Event{formalLive(1), formalLive(2)}))
	stream.expect(t, replayMarker())
	stream.expect(t, formalLive(1))
	stream.expect(t, formalLive(2))
	stream.ObservationEnded(nil)
	stream.terminal(t, io.EOF)
}

func TestFormalEventStreamNativeHandoff(t *testing.T) {
	source := eventenvelope.NativeSource{
		Envelope: eventenvelope.Envelope{SessionID: "saved"}, AgentType: "codex",
	}
	business := formalLive(1)
	history := formalHistory(1)
	stream := openFormalStream(t, func(_ context.Context, emit func(agent.Event) error) (agent.Event, error) {
		return replayMarker(), emit(history)
	}, eventstream.Hooks{})

	raw := json.RawMessage(`{"method":"partial"}`)
	batch, err := source.Batch(raw, []agent.Event{eventenvelope.NativeGap(business.Time, nil), business})
	require.NoError(t, err)
	require.Len(t, batch, 2)
	require.NoError(t, stream.Publish(batch))

	stream.expect(t, history)
	stream.expect(t, replayMarker())
	late := formalLive(2)
	lateRaw := json.RawMessage(`{"method":"complete"}`)
	liveBatch, err := source.Batch(lateRaw, []agent.Event{late})
	require.NoError(t, err)
	require.NoError(t, stream.Publish(liveBatch))
	stream.ObservationEnded(nil)

	standalone, err := stream.reader.Next(stream.ctx)
	require.NoError(t, err)
	require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventUnsupported}, standalone.Payload)
	require.Equal(t, &agent.NativeEvent{AgentType: "codex", Raw: raw}, standalone.Native)
	require.Nil(t, standalone.Replay)
	stream.expect(t, business)
	late.Native = &agent.NativeEvent{AgentType: "codex", Raw: lateRaw}
	stream.expect(t, late)
	stream.terminal(t, io.EOF)
}

func TestFormalEventStreamEmptyDrain(t *testing.T) {
	var stream formalStream
	stream = openFormalStream(t, formalEmpty, eventstream.Hooks{
		PreparePublication: func(events []agent.Event) func() {
			if events[0].Type() == agent.EventReplayCompleted {
				return func() { stream.ObservationEnded(nil) }
			}
			return nil
		},
	})
	stream.expect(t, replayMarker())
	stream.terminal(t, io.EOF)
}

func TestFormalEventStreamHandoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		releaseRead := make(chan struct{})
		atMarker, releaseMarker := make(chan struct{}), make(chan struct{})
		stream := openFormalStream(t, func(ctx context.Context, emit func(agent.Event) error) (agent.Event, error) {
			for index := 1; index <= 2; index++ {
				if err := emit(formalHistory(index)); err != nil {
					return agent.Event{}, err
				}
			}
			select {
			case <-ctx.Done():
				return agent.Event{}, ctx.Err()
			case <-releaseRead:
				return replayMarker(), nil
			}
		}, eventstream.Hooks{PreparePublication: func(events []agent.Event) func() {
			if events[0].Type() == agent.EventReplayCompleted {
				close(atMarker)
				select {
				case <-releaseMarker:
				case <-time.After(5 * time.Second):
				}
			}
			return nil
		}})
		stream.expect(t, formalHistory(1))
		require.NoError(t, stream.Publish([]agent.Event{formalLive(1)}))
		stream.expect(t, formalHistory(2))
		marker := stream.pending(t, stream.ctx)
		require.NoError(t, stream.Publish([]agent.Event{formalLive(2)}))
		close(releaseRead)
		select {
		case <-atMarker:
			require.NoError(t, stream.Publish([]agent.Event{formalLive(3)}))
			close(releaseMarker)
			require.Equal(t, formalResult{event: replayMarker()}, formalWait(t, stream.ctx, marker))
		case result := <-marker:
			t.Fatalf("expected marker callback before Next returned %s (%v)", result.event.Type(), result.err)
		case <-stream.ctx.Done():
			t.Fatal("marker deadline")
		}
		for index := 1; index <= 3; index++ {
			stream.expect(t, formalLive(index))
		}
		wait, cancel := context.WithCancel(stream.ctx)
		defer cancel()
		pending := stream.pending(t, wait)
		cancel()
		require.Equal(t, formalResult{err: context.Canceled}, formalWait(t, stream.ctx, pending))
		require.NoError(t, stream.Publish([]agent.Event{formalLive(4)}))
		stream.ObservationEnded(nil)
		stream.expect(t, formalLive(4))
		stream.terminal(t, io.EOF)
	})
}

func TestFormalEventStreamFirstError(t *testing.T) {
	stream := openFormalStream(t, formalEmpty, eventstream.Hooks{})
	first := errors.New("observer stopped")
	stream.ObservationEnded(first)
	stream.closeSession(t)
	stream.terminal(t, first)
}

func TestFormalEventStreamFailure(t *testing.T) {
	for _, mode := range []string{"read", "convert", "cancel", "close", "observer", "encode"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				cause := errors.New("history unavailable")
				stopped := make(chan struct{})
				release := make(chan struct{})
				stream := openFormalStream(t, func(ctx context.Context, emit func(agent.Event) error) (agent.Event, error) {
					defer close(stopped)
					if err := emit(formalHistory(1)); err != nil {
						return agent.Event{}, err
					}
					select {
					case <-ctx.Done():
						return agent.Event{}, ctx.Err()
					case <-release:
						if mode == "convert" {
							convert := historyreader.Events("saved", func(ctx context.Context, consume historyreader.Consume) (agent.ReplayCompletedPayload, error) {
								return agent.ReplayCompletedPayload{}, consume(ctx, historyreader.Record{Payload: formalHistory(2).Payload, ItemID: "broken"})
							})
							return convert(ctx, emit)
						}
						return agent.Event{}, cause
					}
				}, eventstream.Hooks{})
				require.NoError(t, stream.Publish([]agent.Event{formalLive(1)}))
				stream.expect(t, formalHistory(1))
				wait, cancel := context.WithCancel(stream.ctx)
				defer cancel()
				pending := stream.pending(t, wait)
				switch mode {
				case "read", "convert":
					close(release)
				case "cancel":
					cancel()
				case "close":
					stream.closeSession(t)
				case "observer":
					stream.ObservationEnded(nil)
				case "encode":
					malformed := formalLive(3)
					malformed.Native = &agent.NativeEvent{AgentType: "codex", Raw: json.RawMessage("{")}
					require.NoError(t, stream.Publish([]agent.Event{formalLive(2), malformed}))
				}
				result := formalWait(t, stream.ctx, pending)
				formalWait(t, stream.ctx, stopped)
				require.Empty(t, result.event)
				switch mode {
				case "read":
					require.Same(t, cause, result.err)
				case "convert":
					assertAgentReason(t, result.err, agent.ErrorUnavailable, agent.ErrorReasonEventInvalid)
				case "cancel":
					require.ErrorIs(t, result.err, context.Canceled)
				case "close":
					assertAgentReason(t, result.err, agent.ErrorClosed, agent.ErrorReasonSessionClosed)
				case "observer":
					assertAgentReason(t, result.err, agent.ErrorUnavailable, agent.ErrorReasonReplayInterrupted)
				case "encode":
					require.ErrorAs(t, result.err, new(*json.MarshalerError))
					require.Same(t, stream.ReplayDeliveryErr(), result.err)
				}
				stream.ObservationEnded(errors.New("second failure"))
				stream.terminal(t, result.err)
			})
		})
	}
}

func formalBatch(count int) []agent.Event {
	events := make([]agent.Event, count)
	for index := range events {
		events[index] = formalLive(index + 2)
	}
	return events
}

func formalBytes(t *testing.T, events []agent.Event) int {
	t.Helper()
	total := 0
	for _, event := range events {
		encoded, err := json.Marshal(event)
		require.NoError(t, err)
		total += len(encoded)
	}
	return total
}

func TestFormalEventStreamUnboundedAdmission(t *testing.T) {
	const formerBytes = 16 << 20
	for _, test := range []struct {
		name  string
		count int
		bytes int
		split bool
	}{
		{"CountSingleBatch", 1025, 0, false},
		{"CountCumulative", 1025, 0, true},
		{"BytesSingleBatch", 2, formerBytes + 1, false},
		{"BytesCumulative", 3, formerBytes + 1, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				history := formalHistory(1)
				stream := openFormalStream(t, func(_ context.Context, emit func(agent.Event) error) (agent.Event, error) {
					return replayMarker(), emit(history)
				}, eventstream.Hooks{})
				stream.expect(t, history)
				events := append([]agent.Event{formalLive(1)}, formalBatch(test.count-1)...)
				if test.bytes != 0 {
					events[1].Native = &agent.NativeEvent{AgentType: "codex", Raw: json.RawMessage(`{"padding":""}`)}
					padding := strings.Repeat("a", test.bytes-formalBytes(t, events))
					target := events[1].Native
					if test.split {
						events[0].Native = &agent.NativeEvent{AgentType: "codex", Raw: target.Raw}
						padding = strings.Repeat("a", test.bytes-formalBytes(t, events))
						events[0].Native.Raw = json.RawMessage(`{"padding":"` + padding[:len(padding)/2] + `"}`)
						padding = padding[len(padding)/2:]
					}
					target.Raw = json.RawMessage(`{"padding":"` + padding + `"}`)
					require.Equal(t, test.bytes, formalBytes(t, events))
					require.Less(t, len(events), 1024)
				} else {
					require.Less(t, formalBytes(t, events), formerBytes)
				}
				batch := events
				if test.split {
					require.NoError(t, stream.Publish(events[:1]))
					require.NoError(t, stream.ReplayDeliveryErr())
					batch = events[1:]
				}
				accepted, publishErr := stream.TryPublishInteractionBatch(batch, nil, nil)
				require.NoError(t, publishErr)
				require.NoErrorf(t, stream.ReplayDeliveryErr(), "rejected valid live batch %s", test.name)
				require.True(t, accepted)
				stream.expect(t, replayMarker())
				stream.ObservationEnded(nil)
				for _, event := range events {
					stream.expect(t, event)
				}
				stream.terminal(t, io.EOF)
			})
		})
	}
}
