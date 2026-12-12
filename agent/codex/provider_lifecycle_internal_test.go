package agentcodex

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/codex/internal/listener"
	"github.com/zoumo/agent-sdk-go/client/codex"
)

func TestCoreWaitIncludesListenerRelease(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		testCoreWaitIncludesListenerRelease(t, nil)
	})
	t.Run("daemon failure", func(t *testing.T) {
		testCoreWaitIncludesListenerRelease(t, errors.New("failed to remove daemon socket"))
	})
}

func testCoreWaitIncludesListenerRelease(t *testing.T, releaseErr error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	core := New(Config{Connect: Endpoint("ws://127.0.0.1")})
	core.dial = reconnectClient
	_, err := core.Start(ctx)
	require.NoError(t, err)
	cmd := exec.CommandContext(ctx, "/bin/sleep", "30")
	require.NoError(t, listener.PrepareGroup(cmd))
	require.NoError(t, cmd.Start())
	cleaning, finish := make(chan struct{}), make(chan struct{})
	child := &listenerProcess{
		cmd: cmd, exited: make(chan struct{}), released: make(chan struct{}),
		private: filepath.Join(t.TempDir(), "socket"),
		daemon: func() error {
			close(cleaning)
			<-finish
			return releaseErr
		},
	}
	go func() {
		_ = cmd.Wait()
		close(child.exited)
	}()
	process := &localProcess{listener: child}
	core.process.Store(process)
	stopped := make(chan error, 1)
	go func() { stopped <- core.Stop(ctx) }()
	select {
	case <-cleaning:
	case <-ctx.Done():
		close(finish)
		t.Fatal(ctx.Err())
	}
	probe, abandon := context.WithCancel(ctx)
	abandon()
	assert.ErrorIs(t, core.Wait(probe), context.Canceled)
	assert.ErrorIs(t, process.WaitRelease(probe), context.Canceled)
	close(finish)
	select {
	case err := <-stopped:
		require.ErrorIs(t, err, releaseErr)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	require.ErrorIs(t, core.Wait(probe), releaseErr)
	require.ErrorIs(t, process.WaitRelease(probe), releaseErr)
}

func TestProviderStartFailurePreservesPublicClassification(t *testing.T) {
	acquireFailure := errors.New("synthetic stream acquisition failure")
	provider := New(Config{})
	provider.dial = func(context.Context) (*codex.Client, error) {
		return nil, acquireFailure
	}

	_, err := provider.Start(context.Background())
	require.Error(t, err)
	assert.Equal(t, agent.ErrorUnavailable, agent.CodeOf(err))
	assert.ErrorIs(t, err, acquireFailure)
	var classified *agent.Error
	require.ErrorAs(t, err, &classified)
	assert.Equal(t, ErrorReasonCoreStartFailed, classified.Reason)

	client, err := provider.NativeClient()
	require.Error(t, err)
	assert.Nil(t, client)
	assert.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(err))

	require.NoError(t, provider.Stop(context.Background()))
	_, err = provider.Start(context.Background())
	require.Error(t, err)
	assert.Equal(t, agent.ErrorClosed, agent.CodeOf(err))
}
