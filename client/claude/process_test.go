package claude

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func runProcessEvidenceFixture(mode string, reader *bufio.Reader) {
	if _, err := reader.ReadBytes('\n'); err != nil {
		return
	}
	if mode == "process_evidence_pipe_eof" {
		_ = os.Stdout.Close()
		_ = os.Stderr.Close()
		time.Sleep(time.Hour)
		return
	}
	fixtureEmit(map[string]any{"type": "system", "subtype": "init", "session_id": "process-evidence"})
	if mode == "process_evidence_nonzero" {
		os.Exit(29)
	}
}

func openProcessEvidenceSession(t *testing.T, suffix string) *Session {
	t.Helper()
	opts := fixtureOptions(t, "process_evidence_"+suffix)
	opts.ShutdownTimeout = 15 * time.Second
	session, err := Open(t.Context(), SessionOptions(opts))
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Abort() })
	return session
}

func TestLocalProcessRetainsExitAndWaitsForAcceptedOutput(t *testing.T) {
	for _, mode := range []string{"explicit", "zero", "nonzero"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			session := openProcessEvidenceSession(t, mode)
			if mode == "explicit" {
				require.NoError(t, session.Close())
			} else {
				submitFrame(t, session, "exit now")
				select {
				case <-session.client.cleaned:
				case <-ctx.Done():
					require.NoError(t, ctx.Err())
				}
			}
			process, ok := session.LocalProcess()
			require.True(t, ok)
			exit, err := process.WaitExit(ctx)
			require.NoError(t, err)
			if mode == "explicit" {
				require.True(t, exit.Expected)
			} else {
				require.False(t, exit.Expected)
			}
			if mode == "nonzero" {
				var waitErr *exec.ExitError
				require.ErrorAs(t, exit.WaitErr, &waitErr)
				require.Equal(t, 29, waitErr.ExitCode())
			} else {
				require.NoError(t, exit.WaitErr)
			}
			canceled, stop := context.WithCancel(ctx)
			stop()
			if mode != "explicit" {
				require.ErrorIs(t, process.WaitRelease(canceled), context.Canceled)
				received := sessionNative(t, session)
				require.Equal(t, "process-evidence", received.Event.SessionID)
			}
			for {
				if _, err := session.Receive(ctx); err != nil {
					require.NoError(t, ctx.Err())
					break
				}
			}
			require.NoError(t, process.WaitRelease(canceled))
			if mode != "explicit" {
				require.Error(t, session.Close())
			}
			repeated, ok := session.LocalProcess()
			require.True(t, ok)
			again, err := repeated.WaitExit(canceled)
			require.NoError(t, err)
			require.Equal(t, exit, again)
			require.NoError(t, repeated.WaitRelease(ctx))
		})
	}
}

func TestLocalProcessPipeEOFDoesNotProveExit(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	session := openProcessEvidenceSession(t, "pipe_eof")
	t.Cleanup(func() { _ = session.client.cmd.Process.Kill() })
	process, ok := session.LocalProcess()
	require.True(t, ok)
	submitFrame(t, session, "close pipes")
	select {
	case <-session.Done():
	case <-ctx.Done():
		require.NoError(t, ctx.Err())
	}
	canceled, stop := context.WithCancel(ctx)
	stop()
	_, err := process.WaitExit(canceled)
	require.ErrorIs(t, err, context.Canceled)
	require.NoError(t, session.client.cmd.Process.Kill())
	exit, err := process.WaitExit(ctx)
	require.NoError(t, err)
	require.False(t, exit.Expected)
	require.Error(t, exit.WaitErr)
}

func TestLocalProcessConcurrentCloseAndExitKeepOneResult(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	session := openProcessEvidenceSession(t, "nonzero")
	process, ok := session.LocalProcess()
	require.True(t, ok)
	type observation struct {
		exit ProcessExit
		err  error
	}
	const observerCount = 4
	observed := make(chan observation, observerCount)
	for range observerCount {
		go func() {
			exit, err := process.WaitExit(ctx)
			observed <- observation{exit: exit, err: err}
		}()
	}
	submitFrame(t, session, "race close")
	var closing sync.WaitGroup
	for range 4 {
		closing.Go(func() { _ = session.Close() })
	}
	exit, err := process.WaitExit(ctx)
	require.NoError(t, err)
	var waitErr *exec.ExitError
	require.ErrorAs(t, exit.WaitErr, &waitErr)
	require.Equal(t, 29, waitErr.ExitCode())
	closing.Wait()
	for range observerCount {
		observation := <-observed
		require.NoError(t, observation.err)
		require.Equal(t, exit, observation.exit)
	}
	again, err := process.WaitExit(ctx)
	require.NoError(t, err)
	require.Equal(t, exit, again)
	for {
		if _, err := session.Receive(ctx); err != nil {
			require.NoError(t, ctx.Err())
			break
		}
	}
	require.NoError(t, process.WaitRelease(ctx))
}

func TestLocalProcessAbandonedOutputDoesNotProveRelease(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	session := openProcessEvidenceSession(t, "zero")
	submitFrame(t, session, "exit now")
	process, ok := session.LocalProcess()
	require.True(t, ok)
	_, err := process.WaitExit(ctx)
	require.NoError(t, err)
	require.Error(t, session.Abort())
	require.ErrorIs(t, process.WaitRelease(ctx), ErrOutputAbandoned)
	require.ErrorIs(t, process.WaitRelease(ctx), ErrOutputAbandoned)
}

func TestLocalProcessUnavailableForOpenStreams(t *testing.T) {
	session, _ := openPromptTracePeer(t, nil, nil, false)
	process, ok := session.LocalProcess()
	require.False(t, ok)
	require.Nil(t, process)
}
