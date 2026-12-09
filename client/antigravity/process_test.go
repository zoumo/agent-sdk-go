//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package antigravity

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestSubprocessShutdown(t *testing.T) {
	for _, tc := range []struct {
		name     string
		onEOF    string
		exitCode int
	}{
		{name: "graceful", onEOF: `printf '%s' closed > "$TEST_CLOSED"`},
		{name: "graceful nonzero", onEOF: `exit 7`, exitCode: 7},
		{name: "forced", onEOF: `while :; do :; done`, exitCode: -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			cmd := filepath.Join(dir, "fake-agy")
			argsFile, envFile, closedFile := filepath.Join(dir, "args"), filepath.Join(dir, "env"), filepath.Join(dir, "closed")
			script := `#!/bin/sh
printf '%s\n' "$@" > "$TEST_ARGS"
printf '%s' "$TEST_INHERITED" > "$TEST_ENV"
IFS= read -r line || exit 2
printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}'
while IFS= read -r line; do :; done
` + tc.onEOF + "\n"
			require.NoError(t, os.WriteFile(cmd, []byte(script), 0o700))
			t.Setenv("TEST_INHERITED", "host")
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			client, err := Start(ctx, ProcessOptions{
				Command: cmd, Cwd: dir, Sandbox: true, DangerouslySkipPermissions: true,
				AddDirs:   []string{filepath.Join(dir, "one"), filepath.Join(dir, "two")},
				GeminiDir: filepath.Join(dir, "gemini"), DisableTelemetry: true, LogFile: filepath.Join(dir, "log"),
				Env:             processenv.Declaration{}.WithOverrides("TEST_ARGS="+argsFile, "TEST_ENV="+envFile, "TEST_CLOSED="+closedFile, "TEST_INHERITED=child"),
				ShutdownTimeout: 100 * time.Millisecond,
			})
			require.NoError(t, err)
			t.Cleanup(func() { _ = client.Close() })
			_, err = client.Initialize(ctx, nil)
			require.NoError(t, err)
			cancel()
			select {
			case <-client.Done():
				t.Fatal("startup context closed the subprocess")
			default:
			}

			closeErr := client.Close()
			if tc.exitCode > 0 {
				var result *exec.ExitError
				require.ErrorAs(t, closeErr, &result)
				assert.Equal(t, tc.exitCode, result.ExitCode())
			} else {
				require.NoError(t, closeErr)
			}
			assert.Equal(t, closeErr, client.Close())
			process, ok := client.LocalProcess()
			require.True(t, ok)
			exit, err := process.WaitExit(context.Background())
			require.NoError(t, err)
			assert.True(t, exit.Expected)
			require.NoError(t, process.WaitRelease(context.Background()))
			require.NotNil(t, client.process.cmd.ProcessState)
			args, err := os.ReadFile(argsFile)
			require.NoError(t, err)
			assert.Equal(t, []string{
				"acp", "--sandbox", "--dangerously-skip-permissions", "--disable-telemetry",
				"--add-dir", filepath.Join(dir, "one"), "--add-dir", filepath.Join(dir, "two"),
				"--gemini-dir", filepath.Join(dir, "gemini"), "--log-file", filepath.Join(dir, "log"),
			}, strings.Split(strings.TrimSuffix(string(args), "\n"), "\n"))
			env, err := os.ReadFile(envFile)
			require.NoError(t, err)
			assert.Equal(t, "child", string(env))
			assert.Equal(t, "host", os.Getenv("TEST_INHERITED"))
			if tc.exitCode == 0 {
				data, err := os.ReadFile(closedFile)
				require.NoError(t, err)
				assert.Equal(t, "closed", string(data))
				assert.True(t, client.process.cmd.ProcessState.Success())
				assert.NoError(t, exit.WaitErr)
			} else {
				assert.False(t, client.process.cmd.ProcessState.Success())
				assert.ErrorIs(t, exit.WaitErr, ErrProcess)
				assert.Equal(t, tc.exitCode, client.process.cmd.ProcessState.ExitCode())
			}
		})
	}
}

func TestSubprocessEOFDoesNotProveExit(t *testing.T) {
	command := filepath.Join(t.TempDir(), "fake-agy")
	require.NoError(t, os.WriteFile(command, []byte(`#!/bin/sh
exec 1>&-
while IFS= read -r line; do :; done
`), 0o700))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client, err := Start(ctx, ProcessOptions{Command: command})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, client.Close()) })
	_, err = client.Receive(ctx)
	require.ErrorIs(t, err, ErrDisconnected)

	beforeClose, stop := context.WithTimeout(ctx, 50*time.Millisecond)
	defer stop()
	process, ok := client.LocalProcess()
	require.True(t, ok)
	_, err = process.WaitExit(beforeClose)
	require.ErrorIs(t, err, context.DeadlineExceeded, "stdout EOF must not close stdin")
	require.ErrorIs(t, process.WaitRelease(beforeClose), context.DeadlineExceeded)
	require.NoError(t, client.Close())
	exit, err := process.WaitExit(ctx)
	require.NoError(t, err)
	assert.True(t, exit.Expected)
	require.NoError(t, process.WaitRelease(ctx))
}

func TestSubprocessRetainsExitAndDrainsAcceptedOutput(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status string
		code   int
	}{
		{name: "zero", status: "0"},
		{name: "nonzero", status: "7", code: 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			client := startProcessPeer(t, ctx, `printf '%s\n' \
  '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"test","update":{"sessionUpdate":"first"}}}' \
  '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"test","update":{"sessionUpdate":"second"}}}'
exit `+tc.status, ProcessOptions{})
			await(t, ctx, client.Done())
			process, ok := client.LocalProcess()
			require.True(t, ok)
			closeCtx, stop := context.WithCancel(ctx)
			stop()
			exit, err := process.WaitExit(closeCtx)
			require.NoError(t, err)
			assert.False(t, exit.Expected)
			if tc.code == 0 {
				assert.NoError(t, exit.WaitErr)
			} else {
				var result *exec.ExitError
				require.ErrorAs(t, exit.WaitErr, &result)
				assert.Equal(t, tc.code, result.ExitCode())
			}
			require.ErrorIs(t, process.WaitRelease(closeCtx), context.Canceled)
			for _, kind := range []string{"first", "second"} {
				event, err := client.Receive(ctx)
				require.NoError(t, err)
				require.NotNil(t, event.Update)
				assert.Equal(t, kind, event.Update.Kind)
			}
			_, err = client.Receive(ctx)
			require.ErrorIs(t, err, ErrDisconnected)
			require.ErrorIs(t, err, io.EOF)
			require.NoError(t, process.WaitRelease(closeCtx))
			closeErr := client.Close()
			assert.ErrorIs(t, closeErr, exit.WaitErr)
			assert.Equal(t, closeErr, client.Close())
			assert.Same(t, err, client.Err())
			_, err = client.Receive(ctx)
			require.ErrorIs(t, err, io.EOF)
			again, err := process.WaitExit(ctx)
			require.NoError(t, err)
			assert.Equal(t, exit, again)
			require.NoError(t, process.WaitRelease(ctx))
		})
	}
}

func TestSubprocessDrainFailureIsNotRelease(t *testing.T) {
	for _, tc := range []struct {
		name    string
		script  string
		want    error
		waitErr error
	}{
		{
			name:   "stdout held after wait",
			script: `/bin/sleep 1 &` + "\nexit 0",
			want:   os.ErrDeadlineExceeded,
		},
		{
			name:   "truncated output",
			script: `printf '%s' '{"jsonrpc":"2.0",'`,
			want:   ErrProtocol,
		},
		{
			name: "malformed frame with live child",
			script: `printf '%s\n' '{malformed'
while IFS= read -r line; do :; done`,
			want: ErrProtocol,
		},
		{
			name: "malformed frame with child ignoring shutdown",
			script: `printf '%s\n' '{malformed'
while :; do :; done`,
			want:    ErrProtocol,
			waitErr: ErrProcess,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			client := startProcessPeer(t, ctx, tc.script, ProcessOptions{ShutdownTimeout: 100 * time.Millisecond})
			process, ok := client.LocalProcess()
			require.True(t, ok)
			exit, err := process.WaitExit(ctx)
			require.NoError(t, err)
			assert.False(t, exit.Expected)
			assert.ErrorIs(t, exit.WaitErr, tc.waitErr)
			releaseErr := process.WaitRelease(ctx)
			require.ErrorIs(t, releaseErr, tc.want)
			assert.Equal(t, releaseErr, process.WaitRelease(ctx))
			require.NoError(t, client.Close())
		})
	}
}

func TestSubprocessWaitWithoutStateIsNotExitEvidence(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "exit 0")
	require.NoError(t, cmd.Start())
	// Simulate a host reaping the child before exec.Cmd.Wait runs.
	_, err := cmd.Process.Wait()
	require.NoError(t, err)
	peerInput, input, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = peerInput.Close() })
	output, peerOutput, err := os.Pipe()
	require.NoError(t, err)
	require.NoError(t, peerOutput.Close())
	proc := &process{
		cmd: cmd, input: processPipe{file: input}, output: processPipe{file: output}, timeout: shutdownGrace,
		wait: make(chan struct{}), shutdownDone: make(chan struct{}),
	}
	go proc.reap()
	limits, err := (Limits{}).defaults()
	require.NoError(t, err)
	client := attach(input, output, limits, ConnectionOptions{}, proc)
	t.Cleanup(func() { _ = client.Close() })
	process, ok := client.LocalProcess()
	require.True(t, ok)
	exit, waitErr := process.WaitExit(ctx)
	require.ErrorIs(t, waitErr, ErrProcess)
	assert.Zero(t, exit)
	assert.ErrorIs(t, process.WaitRelease(ctx), waitErr)
	assert.ErrorIs(t, client.Close(), waitErr)
	exit, err = process.WaitExit(ctx)
	assert.Zero(t, exit)
	assert.Same(t, waitErr, err)
}

func TestSubprocessReleaseDrainsPendingInteraction(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client := startProcessPeer(t, ctx, `printf '%s\n' \
  '{"jsonrpc":"2.0","id":41,"method":"session/request_permission","params":{"sessionId":"test","toolCall":{"toolCallId":"tool","title":"Tool"},"options":[{"optionId":"allow","name":"Allow","kind":"allow_once"}]}}'`, ProcessOptions{})
	process, ok := client.LocalProcess()
	require.True(t, ok)
	await(t, ctx, client.Done())
	event, err := client.Receive(ctx)
	require.NoError(t, err)
	require.NotNil(t, event.Permission)
	assert.Equal(t, "test", event.Permission.SessionID)
	require.NoError(t, process.WaitRelease(ctx))
	require.NoError(t, client.Close())
}

func startProcessPeer(t *testing.T, ctx context.Context, shell string, options ProcessOptions) *Client {
	t.Helper()
	options.Command = filepath.Join(t.TempDir(), "fake-agy")
	require.NoError(t, os.WriteFile(options.Command, []byte("#!/bin/sh\n"+shell+"\n"), 0o700))
	client, err := Start(ctx, options)
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestSubprocessRedactsStartupErrors(t *testing.T) {
	_, err := Start(t.Context(), ProcessOptions{Command: filepath.Join(t.TempDir(), "sensitive-example")})
	require.ErrorIs(t, err, ErrProcess)
	assert.NotContains(t, err.Error(), "sensitive-example")

	_, err = Start(t.Context(), ProcessOptions{Env: processenv.Declaration{}.WithOverrides("invalid-sensitive-example")})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "sensitive-example")
}

func TestSubprocessReplacesEnvironmentWithoutEntries(t *testing.T) {
	t.Setenv("SDK_AGY_TEST_HOST_ONLY", "present")
	dir := t.TempDir()
	command := filepath.Join(dir, "fake-agy")
	require.NoError(t, os.WriteFile(command, []byte(`#!/bin/sh
test -z "${SDK_AGY_TEST_HOST_ONLY+x}" || exit 3
IFS= read -r line || exit 2
printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}'
while IFS= read -r line; do :; done
`), 0o700))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	client, err := Start(ctx, ProcessOptions{Command: command, Cwd: dir, Env: processenv.Complete(nil)})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, client.Close()) })
	_, err = client.Initialize(ctx, nil)
	require.NoError(t, err)
}
