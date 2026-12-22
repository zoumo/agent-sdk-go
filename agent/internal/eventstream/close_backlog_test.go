package eventstream

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/internal/queue"
)

func TestExplicitCloseDiscardsUnclaimedBacklog(t *testing.T) {
	for _, naturalFirst := range []bool{false, true} {
		name := "explicit"
		if naturalFirst {
			name = "natural_then_explicit"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var stream *Stream
				stream = New(Hooks{
					CloseNative: func() error {
						stream.ObservationEnded(nil)
						return nil
					},
					CloseEvents: func(End) []agent.Event {
						return []agent.Event{{EventID: "closure"}}
					},
				})
				defer func() { assert.NoError(t, stream.events.Abort(nil)) }()
				require.NoError(t, stream.Publish([]agent.Event{{EventID: "accepted"}}))
				if naturalFirst {
					stream.ObservationEnded(nil)
					<-stream.Done()
					assert.Equal(t, 2, stream.events.Stats().Items)
				}
				reused, err := stream.Close(context.Background())
				require.NoError(t, err)
				assert.Equal(t, naturalFirst, reused)
				_, err = stream.Claim()
				require.Error(t, err)
				assert.Equal(t, agent.ErrorClosed, agent.CodeOf(err))
				assert.Zero(t, stream.events.Stats().Items, "no consumer can drain these events")
			})
		})
	}
}

func TestClaimedDiscardReleasesBacklog(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var stream *Stream
		stream = New(Hooks{
			CloseNative: func() error {
				stream.ObservationEnded(nil)
				return nil
			},
		})
		reader, err := stream.Claim()
		require.NoError(t, err)
		discardable, ok := reader.(agent.DiscardableEventStream)
		require.True(t, ok)

		require.NoError(t, stream.Publish([]agent.Event{
			{EventID: "first"},
			{EventID: "second"},
			{EventID: "third"},
		}))
		event, err := reader.Next(context.Background())
		require.NoError(t, err)
		assert.Equal(t, "first", event.EventID)
		assert.Equal(t, 2, stream.events.Stats().Items)

		discardable.Discard()
		discardable.Discard()
		assert.Equal(t, queue.Stats{Closed: true}, stream.events.Stats())

		require.ErrorIs(t, stream.Publish([]agent.Event{{EventID: "late"}}), queue.ErrClosed)
		assert.Equal(t, queue.Stats{Closed: true}, stream.events.Stats())
		_, err = stream.Close(context.Background())
		require.NoError(t, err)
	})
}

func TestDiscardPendingReplayRejectsPublication(t *testing.T) {
	recorded := 0
	stream := New(Hooks{PreparePublication: func([]agent.Event) func() {
		return func() { recorded++ }
	}})
	stream.EnableReplay(agent.HistorySource{}, func(context.Context, func(agent.Event) error) (agent.Event, error) {
		t.Error("discarded replay must not start")
		return agent.Event{}, nil
	})
	reader, err := stream.Claim()
	require.NoError(t, err)
	request := agent.Event{
		EventID: "00000000-0000-4000-8000-000000000003", SessionID: "saved", Time: time.Unix(1, 0).UTC(),
		Payload: agent.InteractionRequestedPayload{
			Interaction: "request",
			Request: agent.InteractionRequest{
				Kind: agent.InteractionPermission, ToolCallID: "tool",
				Options: []agent.PermissionOption{{OptionID: "allow", Name: "Allow", Kind: agent.PermissionAllow, Scope: agent.PermissionScopeOnce}},
			},
		},
	}
	batch := []agent.Event{request}
	require.NoError(t, stream.Publish(batch))
	require.Len(t, stream.replay.live, 1)
	require.Equal(t, 1, recorded)

	reader.(agent.DiscardableEventStream).Discard()
	assert.Nil(t, stream.replay.live)
	assert.Equal(t, queue.Stats{Closed: true}, stream.events.Stats())
	assert.ErrorIs(t, stream.Publish(batch), queue.ErrClosed)
	accepted, err := stream.TryPublishInteractionBatch(batch, new(sync.Mutex), func(agent.InteractionRef) {
		t.Error("discarded stream must not admit interactions")
	})
	assert.False(t, accepted)
	assert.ErrorIs(t, err, queue.ErrClosed)
	assert.Equal(t, 1, recorded)
	_, first := reader.Next(t.Context())
	require.Error(t, first)
	assert.Equal(t, agent.ErrorClosed, agent.CodeOf(first))
	_, second := reader.Next(t.Context())
	assert.ErrorIs(t, second, first)
}
