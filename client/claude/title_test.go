package claude

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestTitleQueuedAtCloseFenceIsNotSent(t *testing.T) {
	session := openSessionFixture(t, func(opts *SessionOptions) { opts.SessionID = "main" })
	client := session.client
	client.writeGate <- struct{}{}
	result := make(chan error, 1)
	go func() { result <- session.SetTitle(t.Context(), "not dispatched") }()
	require.Eventually(t, func() bool {
		client.mu.Lock()
		defer client.mu.Unlock()
		return len(client.pending) == 1
	}, time.Second, time.Millisecond)
	session.BeginClose()
	<-client.writeGate
	err := <-result
	require.ErrorIs(t, err, ErrClosed)
	var dispatch *DispatchError
	require.ErrorAs(t, err, &dispatch)
	require.Equal(t, NotSent, dispatch.State)
	require.NoError(t, session.Close())
}
