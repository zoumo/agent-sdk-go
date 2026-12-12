package eventstream_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventstream"
)

func replayNote(item, text string) agent.Event {
	return agent.Event{
		EventID: "00000000-0000-4000-8000-000000000001", SessionID: "saved", ItemID: item, Time: time.Unix(1, 0).UTC(),
		Payload: agent.AgentMessage{MessageID: item, Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: text}}}},
	}
}

func replayMarker() agent.Event {
	return agent.Event{
		EventID: "00000000-0000-4000-8000-000000000002", SessionID: "saved", Time: time.Unix(1, 0).UTC(),
		Payload: agent.ReplayCompletedPayload{Verification: "test boundary"},
	}
}

func TestInteractionAdmissionKeepsRequestAheadOfAnswerClosure(t *testing.T) {
	for _, mode := range []string{"live", "replay"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := context.Background()
				request := interactionRequest()
				ref := request.Payload.(agent.InteractionRequestedPayload).Interaction
				closed := agent.Event{
					EventID:   "00000000-0000-4000-8000-000000000004",
					SessionID: request.SessionID,
					Time:      request.Time,
					Payload:   agent.InteractionClosedPayload{Interaction: ref, Outcome: agent.InteractionCancelled},
				}
				var registry sync.Mutex
				var admitted agent.InteractionRef
				readPending := func() agent.InteractionRef {
					registry.Lock()
					defer registry.Unlock()
					return admitted
				}
				before, admit := make(chan struct{}), make(chan struct{})
				after, release := make(chan struct{}), make(chan struct{})
				stream := eventstream.New(eventstream.Hooks{
					PreparePublication: func(events []agent.Event) func() {
						if events[0].Type() != agent.EventInteractionRequested {
							return nil
						}
						close(before)
						<-admit
						return func() {
							close(after)
							<-release
						}
					},
				})
				if mode == "replay" {
					stream.EnableReplay(agent.HistorySource{}, func(context.Context, func(agent.Event) error) (agent.Event, error) {
						return replayMarker(), nil
					})
				}
				reader, err := stream.Claim()
				require.NoError(t, err)
				published := make(chan error, 1)
				go func() {
					published <- stream.PublishInteractionBatch([]agent.Event{request}, &registry, func(ref agent.InteractionRef) {
						admitted = ref
					})
				}()
				<-before
				require.Empty(t, readPending())
				close(admit)
				<-after
				require.Equal(t, ref, readPending())
				// Simulate an answer publishing settlement while the observer
				// is still blocked in the request's telemetry callback.
				require.NoError(t, stream.Publish([]agent.Event{closed}))
				if mode == "replay" {
					event, err := reader.Next(ctx)
					require.NoError(t, err)
					require.Equal(t, replayMarker(), event)
				}
				for _, want := range []agent.Event{request, closed} {
					event, err := reader.Next(ctx)
					require.NoError(t, err)
					require.Equal(t, want, event)
				}
				close(release)
				require.NoError(t, <-published)
				stream.ObservationEnded(nil)
				<-stream.Done()
				assertTerminal(t, reader, nil)
			})
		})
	}
}

func TestInteractionAdmissionExcludesRejectedReplayBatch(t *testing.T) {
	ctx := context.Background()
	stream := eventstream.New(eventstream.Hooks{})
	stream.EnableReplay(agent.HistorySource{}, func(context.Context, func(agent.Event) error) (agent.Event, error) {
		return replayMarker(), nil
	})
	request := interactionRequest()
	request.Meta = map[string]any{"oversized": strings.Repeat("a", 16<<20)}
	accepted, err := stream.TryPublishInteractionBatch([]agent.Event{request}, new(sync.Mutex), func(agent.InteractionRef) {
		t.Fatal("rejected request became answerable")
	})
	require.NoError(t, err)
	require.False(t, accepted)
	reader, err := stream.Claim()
	require.NoError(t, err)
	_, err = reader.Next(ctx)
	assertAgentReason(t, err, agent.ErrorUnavailable, agent.ErrorReasonReplayBufferOverflow)
	stream.ObservationEnded(nil)
	<-stream.Done()
}

func interactionRequest() agent.Event {
	return agent.Event{
		EventID:   "00000000-0000-4000-8000-000000000003",
		SessionID: "saved",
		Time:      time.Unix(1, 0).UTC(),
		Payload: agent.InteractionRequestedPayload{
			Interaction: "request",
			Request: agent.InteractionRequest{
				Kind:       agent.InteractionPermission,
				ToolCallID: "tool",
				Options: []agent.PermissionOption{
					{OptionID: "allow", Name: "Allow", Kind: agent.PermissionAllow, Scope: agent.PermissionScopeOnce},
				},
			},
		},
	}
}

func TestReplayPreservesLiveOrderAndEventIdentity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		stream := eventstream.New(eventstream.Hooks{})
		readStarted, release := make(chan struct{}), make(chan struct{})
		history := replayNote("retained", "history")
		history.EventID = "00000000-0000-4000-8000-000000000003"
		history.Replay = &agent.ReplaySource{NativeRecordID: "record", Native: []byte(`{"id":"record"}`)}
		marker := replayMarker()
		source := agent.HistorySource{SessionID: "saved", Native: []byte(`{"id":"saved"}`)}
		stream.EnableReplay(source, func(_ context.Context, emit func(agent.Event) error) (agent.Event, error) {
			close(readStarted)
			<-release
			return marker, emit(history)
		})
		copyOfSource := stream.ReplaySource()
		copyOfSource.Native[0] = '!'
		require.Equal(t, source, stream.ReplaySource())
		early := replayNote("early", "published before claim")
		require.NoError(t, stream.Publish([]agent.Event{early}))
		reader, err := stream.Claim()
		require.NoError(t, err)
		var first agent.Event
		var nextErr error
		delivered := make(chan struct{})
		go func() {
			first, nextErr = reader.Next(ctx)
			close(delivered)
		}()
		<-readStarted
		during := replayNote("during", "published while waiting for history")
		during.EventID = "00000000-0000-4000-8000-000000000004"
		require.NoError(t, stream.Publish([]agent.Event{during}))
		synctest.Wait()
		assertNotDone(t, delivered)
		close(release)
		<-delivered
		require.NoError(t, nextErr)
		require.Equal(t, history, first)
		got, err := reader.Next(ctx)
		require.NoError(t, err)
		require.Equal(t, marker, got)
		late := replayNote("late", "published after completion")
		late.EventID = "00000000-0000-4000-8000-000000000005"
		require.NoError(t, stream.Publish([]agent.Event{late}))
		for _, want := range []agent.Event{early, during, late} {
			got, err := reader.Next(ctx)
			require.NoError(t, err)
			require.Equal(t, want, got)
		}
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		_, err = reader.Next(canceled)
		require.ErrorIs(t, err, context.Canceled)
		stream.ObservationEnded(nil)
		<-stream.Done()
		assertTerminal(t, reader, nil)
	})
}

func TestReplayFailureDiscardsEarlyLiveAndKeepsDeliveredPrefix(t *testing.T) {
	for _, mode := range []string{"read failure", "early EOF", "native failure", "count overflow", "byte overflow", "cancel", "close"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := context.Background()
				var stream *eventstream.Stream
				stream = eventstream.New(eventstream.Hooks{CloseNative: func() error {
					stream.ObservationEnded(nil)
					return nil
				}})
				defer func() { require.NoError(t, closeError(stream.Close(ctx))) }()
				stopped := make(chan struct{})
				cause := errors.New("failed read")
				history := replayNote("retained", "history")
				stream.EnableReplay(agent.HistorySource{}, func(ctx context.Context, emit func(agent.Event) error) (agent.Event, error) {
					defer close(stopped)
					if err := emit(history); err != nil {
						return agent.Event{}, err
					}
					switch mode {
					case "read failure":
						return agent.Event{}, cause
					default:
						<-ctx.Done()
						return agent.Event{}, ctx.Err()
					}
				})
				require.NoError(t, stream.Publish([]agent.Event{replayNote("early", "live")}))
				reader, err := stream.Claim()
				require.NoError(t, err)
				got, err := reader.Next(ctx)
				require.NoError(t, err)
				require.Equal(t, history, got)
				wait, cancel := context.WithCancel(ctx)
				defer cancel()
				switch mode {
				case "early EOF":
					stream.ObservationEnded(nil)
				case "native failure":
					stream.ObservationEnded(cause)
				case "count overflow":
					require.NoError(t, stream.Publish(make([]agent.Event, 1024)))
				case "byte overflow":
					large := replayNote("large", strings.Repeat("a", 16<<20))
					require.NoError(t, stream.Publish([]agent.Event{large}))
				case "cancel":
					cancel()
				case "close":
					require.NoError(t, closeError(stream.Close(ctx)))
				}
				got, err = reader.Next(wait)
				require.Error(t, err)
				require.Equal(t, agent.Event{}, got)
				require.NotErrorIs(t, err, io.EOF)
				if mode == "count overflow" || mode == "byte overflow" {
					require.ErrorIs(t, stream.ReplayDeliveryErr(), err)
				} else {
					require.NoError(t, stream.ReplayDeliveryErr())
				}
				switch mode {
				case "read failure", "native failure":
					require.ErrorIs(t, err, cause)
				case "early EOF":
					assertAgentReason(t, err, agent.ErrorUnavailable, agent.ErrorReasonReplayInterrupted)
				case "count overflow", "byte overflow":
					assertAgentReason(t, err, agent.ErrorUnavailable, agent.ErrorReasonReplayBufferOverflow)
				case "cancel":
					require.ErrorIs(t, err, context.Canceled)
				case "close":
					assertAgentReason(t, err, agent.ErrorClosed, agent.ErrorReasonSessionClosed)
				}
				<-stopped
				assertTerminal(t, reader, err)
			})
		})
	}
}

func TestReplayCancelsBlockedNextAndHistoryRead(t *testing.T) {
	for _, mode := range []string{"cancel waiting context", "close session"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var stream *eventstream.Stream
				stream = eventstream.New(eventstream.Hooks{CloseNative: func() error {
					stream.ObservationEnded(nil)
					return nil
				}})
				defer func() { require.NoError(t, closeError(stream.Close(context.Background()))) }()
				started, stopped := make(chan struct{}), make(chan struct{})
				stream.EnableReplay(agent.HistorySource{}, func(ctx context.Context, _ func(agent.Event) error) (agent.Event, error) {
					close(started)
					defer close(stopped)
					<-ctx.Done()
					return agent.Event{}, ctx.Err()
				})
				reader, err := stream.Claim()
				require.NoError(t, err)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				waiting := make(chan error, 1)
				go func() {
					_, err := reader.Next(ctx)
					waiting <- err
				}()
				<-started
				if mode == "close session" {
					require.NoError(t, closeError(stream.Close(ctx)))
					assertAgentReason(t, <-waiting, agent.ErrorClosed, agent.ErrorReasonSessionClosed)
				} else {
					cancel()
					require.ErrorIs(t, <-waiting, context.Canceled)
				}
				<-stopped
			})
		})
	}
}
