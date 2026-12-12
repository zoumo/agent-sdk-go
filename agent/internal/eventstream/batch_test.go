package eventstream_test

import (
	"context"
	"io"
	"slices"
	"strconv"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventstream"
)

func readyChunks(n int) []agent.Event {
	events := make([]agent.Event, n)
	for i := range events {
		id := strconv.Itoa(i)
		events[i] = agent.Event{SessionID: "saved", EventID: id, Payload: agent.MessageChunk{
			MessageID: "message", Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: id}}},
		}}
	}
	return events
}

func TestReadyBatches(t *testing.T) {
	for _, size := range []int{1, 8, 32} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				stream := eventstream.New(eventstream.Hooks{})
				reader, err := stream.Claim()
				require.NoError(t, err)
				ctx := t.Context()
				next := func(want agent.Event) {
					t.Helper()
					got, err := reader.Next(ctx)
					require.NoError(t, err)
					require.Equal(t, want, got)
				}

				// First after idle must be readable without a second publication.
				const burst = 16*32 + 1 // a partial final batch for both 8 and 32
				events := readyChunks(1 + 2*burst)
				before, after := events[1:1+burst], events[1+burst:]
				time.Sleep(time.Second)
				start := time.Now()
				require.NoError(t, stream.Publish(events[:1]))
				next(events[0])
				require.Equal(t, start, time.Now())

				// Stall the reader. Both the request and end must take effect
				// without waiting for drain, even at a partial batch boundary.
				for batch := range slices.Chunk(before, size) {
					require.NoError(t, stream.Publish(batch))
				}
				var registry sync.Mutex
				var admitted agent.InteractionRef
				request := interactionRequest()
				require.NoError(t, stream.PublishInteractionBatch([]agent.Event{request}, &registry, func(ref agent.InteractionRef) {
					admitted = ref
				}))
				require.Equal(t, agent.InteractionRef("request"), admitted)
				for batch := range slices.Chunk(after, size) {
					require.NoError(t, stream.Publish(batch))
				}
				stream.ObservationEnded(nil)
				<-stream.Done()
				require.Equal(t, start, time.Now())

				next(before[0])
				canceled, cancel := context.WithCancel(ctx)
				cancel()
				_, err = reader.Next(canceled)
				require.ErrorIs(t, err, context.Canceled)
				for _, event := range before[1:] {
					next(event)
				}
				next(request)
				for _, event := range after {
					next(event)
				}
				_, err = reader.Next(ctx)
				require.ErrorIs(t, err, io.EOF)
			})
		})
	}
}

// Each operation starts with the same 32 ready events. Consume each
// publication immediately so first-read cost excludes later publications.
func BenchmarkReadyBatches(b *testing.B) {
	events := readyChunks(32)
	for _, size := range []int{1, 8, 32} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			stream := eventstream.New(eventstream.Hooks{})
			reader, err := stream.Claim()
			require.NoError(b, err)
			ctx := b.Context()
			var first time.Duration
			b.ReportAllocs()
			for b.Loop() {
				start := time.Now()
				for batch := range slices.Chunk(events, size) {
					if err := stream.Publish(batch); err != nil {
						b.Fatal(err)
					}
					for _, want := range batch {
						got, err := reader.Next(ctx)
						if err != nil || got.EventID != want.EventID {
							b.Fatalf("read %q, want %q: %v", got.EventID, want.EventID, err)
						}
						if want.EventID == events[0].EventID {
							first += time.Since(start)
						}
					}
				}
			}
			b.ReportMetric(float64(first.Nanoseconds())/float64(b.N), "ns/first")
			stream.ObservationEnded(nil)
			<-stream.Done()
			_, err = reader.Next(ctx)
			require.ErrorIs(b, err, io.EOF)
		})
	}
}
