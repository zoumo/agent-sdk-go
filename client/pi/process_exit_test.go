package pi_test

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/client/pi"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestPiProcessExitAfterHandshake(t *testing.T) {
	for _, code := range []int{0, 23} {
		t.Run(fmt.Sprintf("exit %d", code), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			gate := filepath.Join(t.TempDir(), "exit-gate")
			require.NoError(t, os.WriteFile(gate, nil, 0o600))
			session := openExitPeer(t, ctx, pi.Options{}, fmt.Sprintf("PI_TEST_EXIT_CODE=%d", code), "PI_TEST_EXIT_GATE="+gate)
			sibling := openExitPeer(t, ctx, pi.Options{})
			siblingProcess := nativePiProcess(t, sibling)

			require.NoError(t, os.Remove(gate))
			awaitPiDone(t, ctx, session)
			process := nativePiProcess(t, session)
			exit, err := process.WaitExit(ctx)
			require.NoError(t, err)
			assert.False(t, exit.Expected)
			if code == 0 {
				assert.ErrorIs(t, session.Err(), io.ErrUnexpectedEOF)
				assert.NoError(t, exit.WaitErr)
			} else {
				var exitErr *exec.ExitError
				require.ErrorAs(t, exit.WaitErr, &exitErr)
				assert.Equal(t, code, exitErr.ExitCode())
				assert.ErrorIs(t, session.Err(), exitErr)
			}
			require.NoError(t, process.WaitRelease(ctx))
			_ = session.Close()
			repeated, err := process.WaitExit(ctx)
			require.NoError(t, err)
			assert.Equal(t, exit, repeated)
			require.NoError(t, process.WaitRelease(ctx))

			assertPiProcessPending(t, ctx, siblingProcess)
			_, err = sibling.State(ctx)
			require.NoError(t, err)
		})
	}
}

func TestPiProcessExitFollowsStdoutEOF(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	dir := t.TempDir()
	marker := filepath.Join(dir, "stdin-eof")
	hold := filepath.Join(dir, "hold-exit")
	require.NoError(t, os.WriteFile(hold, nil, 0o600))
	session := openExitPeer(t, ctx, pi.Options{}, "PI_TEST_STDOUT_EOF=1", "PI_TEST_EOF_MARKER="+marker, "PI_TEST_EXIT_HOLD="+hold)

	require.Eventually(t, func() bool {
		_, err := os.Stat(marker)
		return err == nil
	}, time.Second, 5*time.Millisecond)
	process := nativePiProcess(t, session)
	assertPiProcessPending(t, ctx, process)
	require.NoError(t, os.Remove(hold))
	exit, err := process.WaitExit(ctx)
	require.NoError(t, err)
	assert.False(t, exit.Expected)
	assert.NoError(t, exit.WaitErr)
	require.NoError(t, process.WaitRelease(ctx))
	assert.ErrorIs(t, session.Err(), io.ErrUnexpectedEOF)
}

func TestPiProcessExitWithPromptCleanupFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	t.Setenv("TMP", dir)
	session := openExitPeer(t, ctx, pi.Options{AdditionalSystemPrompt: "synthetic"}, "PI_TEST_PROMPT=synthetic")
	paths, err := filepath.Glob(filepath.Join(dir, "pi-system-prompt-*"))
	require.NoError(t, err)
	require.Len(t, paths, 1)
	path := paths[0]
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.Mkdir(path, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(path, "hold"), nil, 0o600))

	var cleanupErr *os.PathError
	require.ErrorAs(t, session.Close(), &cleanupErr)
	assert.Equal(t, path, cleanupErr.Path)
	process := nativePiProcess(t, session)
	exit, err := process.WaitExit(ctx)
	require.NoError(t, err)
	assert.True(t, exit.Expected)
	assert.NoError(t, exit.WaitErr)
	released := process.WaitRelease(ctx)
	require.ErrorIs(t, released, cleanupErr)
	assert.Same(t, released, process.WaitRelease(ctx))
}

func TestPiProcessExitOnClose(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	dir := t.TempDir()
	marker := filepath.Join(dir, "stdin-eof")
	hold := filepath.Join(dir, "hold-exit")
	require.NoError(t, os.WriteFile(hold, nil, 0o600))
	session := openExitPeer(t, ctx, pi.Options{}, "PI_TEST_EOF_MARKER="+marker, "PI_TEST_EXIT_HOLD="+hold)
	results := make(chan error, 2)
	for range cap(results) {
		go func() { results <- session.Close() }()
	}

	require.Eventually(t, func() bool {
		_, err := os.Stat(marker)
		return err == nil
	}, time.Second, 5*time.Millisecond)
	process := nativePiProcess(t, session)
	assertPiProcessPending(t, ctx, process)
	require.NoError(t, os.Remove(hold))
	for range cap(results) {
		select {
		case err := <-results:
			require.NoError(t, err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	exit, err := process.WaitExit(ctx)
	require.NoError(t, err)
	assert.True(t, exit.Expected)
	assert.NoError(t, exit.WaitErr)
	require.NoError(t, process.WaitRelease(ctx))
}

func TestPiProcessEvidenceUnavailableForAttach(t *testing.T) {
	session, _ := runPeer(t, func(peer peer) error { return peer.expectEOF() })
	process, ok := session.LocalProcess()
	assert.False(t, ok)
	assert.Nil(t, process)
	require.NoError(t, session.Close())
	process, ok = session.LocalProcess()
	assert.False(t, ok)
	assert.Nil(t, process)
}

func TestPiProcessReleaseReportsDiscard(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	gate := filepath.Join(t.TempDir(), "exit-gate")
	require.NoError(t, os.WriteFile(gate, nil, 0o600))
	session := openExitPeer(t, ctx, pi.Options{}, "PI_TEST_EXIT_CODE=0", "PI_TEST_EXIT_EVENT=1", "PI_TEST_EXIT_GATE="+gate)
	process := nativePiProcess(t, session)
	require.NoError(t, os.Remove(gate))
	awaitPiDone(t, ctx, session)
	assert.ErrorIs(t, session.CloseAndDiscard(), io.ErrUnexpectedEOF)
	released := process.WaitRelease(ctx)
	require.ErrorIs(t, released, pi.ErrOutputAbandoned)
	assert.Same(t, released, process.WaitRelease(ctx))
}

func nativePiProcess(t *testing.T, session *pi.Session) *pi.LocalProcess {
	t.Helper()
	process, ok := session.LocalProcess()
	require.True(t, ok)
	return process
}

func assertPiProcessPending(t *testing.T, ctx context.Context, process *pi.LocalProcess) {
	t.Helper()
	wait, cancel := context.WithTimeout(ctx, 15*time.Millisecond)
	defer cancel()
	_, err := process.WaitExit(wait)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.ErrorIs(t, process.WaitRelease(wait), context.DeadlineExceeded)
}

func openExitPeer(t *testing.T, ctx context.Context, options pi.Options, entries ...string) *pi.Session {
	t.Helper()
	executable, err := os.Executable()
	require.NoError(t, err)
	options.Command = executable
	options.Args = []string{"-test.run=^TestPiProcessPeer$", "--"}
	options.Env = processenv.Declaration{}.WithOverrides(append(entries, "PI_TEST_PROCESS_PEER=1", "GORACE=atexit_sleep_ms=0")...)
	session, err := pi.Open(ctx, options)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.CloseAndDiscard() })
	return session
}

func awaitPiDone(t *testing.T, ctx context.Context, session *pi.Session) {
	t.Helper()
	select {
	case <-session.Done():
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}
