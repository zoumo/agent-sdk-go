package agentclaude

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"
)

type releaseGate struct {
	release <-chan struct{}
}

func (g releaseGate) WaitRelease(ctx context.Context) error {
	select {
	case <-g.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestWaitReleaseIgnoresParentCancellationAndDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		canceled, stop := context.WithCancel(t.Context())
		stop()
		checkWaitRelease(t, canceled)

		expired, cancel := context.WithTimeout(t.Context(), 0)
		t.Cleanup(cancel)
		require.ErrorIs(t, expired.Err(), context.DeadlineExceeded)
		checkWaitRelease(t, expired)
	})
}

func checkWaitRelease(t *testing.T, parent context.Context) {
	t.Helper()
	release := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		result <- waitRelease(parent, releaseGate{release: release})
	}()
	synctest.Wait()
	select {
	case err := <-result:
		t.Fatalf("waitRelease ended before cleanup settled: %v", err)
	default:
	}
	close(release)
	require.NoError(t, <-result)
}
