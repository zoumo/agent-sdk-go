package agentcodex_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

func TestEventStreamFailureIsStableAndTerminatesSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	const invalid = `<{"method":"item/agentMessage/delta","params":{"threadId":"root-a","turnId":"turn-a","itemId":"item-a"}}`
	frames := append([]string(nil), mockCodexInit...)
	frames = append(frames,
		`>{"id":92,"method":"thread/start","params":{"cwd":"/synthetic"}}`,
		`<{"id":92,"result":`+codexThreadStartResult("root-a")+`}`,
		invalid,
		`>{"id":93,"method":"thread/unsubscribe","params":{"threadId":"root-a"}}`,
		`<{"id":93,"result":{"status":"unsubscribed"}}`,
	)
	peerSession := prepareCodexPeer(t, frames...)
	provider := newTestProvider(t, peerSession)
	t.Cleanup(func() { assert.NoError(t, provider.Stop(context.Background())) })

	_, err := provider.Start(ctx)
	require.NoError(t, err)
	session, err := provider.Open(ctx, agent.OpenOptions{Cwd: "/synthetic"})
	require.NoError(t, err)
	closeSessionOnCleanup(t, session)
	_ = session.Wait(ctx)
	require.NoError(t, ctx.Err())
	stream, err := session.Events()
	require.NoError(t, err)

	source := nextEvent(t, ctx, stream)
	require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventUnsupported}, source.Payload)
	requireCodexRaw(t, source, invalid)

	_, firstErr := stream.Next(ctx)
	require.Error(t, firstErr)
	assert.Equal(t, agent.ErrorUnavailable, agent.CodeOf(firstErr))
	assert.Equal(t, agent.ErrorUnavailable, agent.CodeOf(session.Wait(ctx)))
	assert.Equal(t, session.Wait(ctx).Error(), firstErr.Error())
	probe, cancelProbe := context.WithCancel(t.Context())
	cancelProbe()
	require.NotErrorIs(t, session.Wait(probe), context.Canceled)

	_, secondErr := stream.Next(ctx)
	require.Error(t, secondErr)
	assert.Equal(t, firstErr.Error(), secondErr.Error())

	_, err = stream.Next(ctx)
	require.Error(t, err)
	assert.Equal(t, firstErr.Error(), err.Error())
	assert.NotErrorIs(t, err, context.Canceled)
	require.NoError(t, session.Close(ctx))
}
