//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package antigravity_test

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	adapter "github.com/zoumo/agent-sdk-go/agent/antigravity"
	native "github.com/zoumo/agent-sdk-go/client/antigravity"
)

func TestAntigravityProcessSessionIsolation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	command := filepath.Join(t.TempDir(), "fake-agy")
	require.NoError(t, os.WriteFile(command, []byte(`#!/bin/sh
printf '%s' "$$" > "$AGY_TEST_PID_FILE"
index=0
while IFS= read -r line; do
	index=$((index + 1))
	case "$line" in
		*'"method":"initialize"'*) result='{"protocolVersion":1}';;
		*'"method":"session/new"'*|*'"method":"session/resume"'*)
			result=$(printf '{"sessionId":"%s"}' "$AGY_TEST_SESSION_ID");;
		*'"method":"session/prompt"'*) result='{"stopReason":"end_turn"}';;
		*) exit 2;;
	esac
	printf '{"jsonrpc":"2.0","id":%s,"result":%s}\n' "$index" "$result"
done
`), 0o700))
	core := adapter.New(adapter.Config{Launch: &adapter.LaunchOptions{Executable: command}})
	_, err := core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })
	targetOpts, targetPIDFile := processSessionOptions(t, "resumed")
	target, err := core.Resume(ctx, agent.ResumeOptions{OpenOptions: targetOpts, SessionID: "resumed"})
	require.NoError(t, err)
	healthyOpts, _ := processSessionOptions(t, "healthy")
	healthy, err := core.Open(ctx, healthyOpts)
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, healthy.Close(context.Background()))
		_ = target.Close(context.Background())
	})
	require.Equal(t, "resumed", target.ID())
	require.Equal(t, "healthy", healthy.ID())
	healthyProcess := antigravityLocalProcess(t, healthy)

	require.NoError(t, findAntigravityTestProcess(t, targetPIDFile).Kill())
	require.Error(t, target.Wait(ctx))
	require.NoError(t, ctx.Err())
	targetProcess := antigravityLocalProcess(t, target)
	exit, err := targetProcess.WaitExit(ctx)
	require.NoError(t, err)
	assert.False(t, exit.Expected)
	assert.ErrorIs(t, exit.WaitErr, native.ErrProcess)
	require.NoError(t, targetProcess.WaitRelease(ctx))
	require.ErrorIs(t, target.Close(ctx), exit.WaitErr)
	again, err := targetProcess.WaitExit(ctx)
	require.NoError(t, err)
	assert.Equal(t, exit, again)
	require.NoError(t, targetProcess.WaitRelease(ctx))

	noWait, stop := context.WithCancel(ctx)
	stop()
	_, err = healthyProcess.WaitExit(noWait)
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorIs(t, healthy.Wait(noWait), context.Canceled)
	require.ErrorIs(t, core.Wait(noWait), context.Canceled)
	events, err := healthy.Events()
	require.NoError(t, err)
	nextNativeEvent(t, ctx, events, agent.NativeEventConsumed)
	input := agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "probe"}}}}
	receipt, err := healthy.StartOrSteer(ctx, input)
	require.NoError(t, err)
	require.Equal(t, agent.InputAppliedBestEffort, receipt.Result)
	for {
		event, err := events.Next(ctx)
		require.NoError(t, err)
		if state, ok := event.Payload.(agent.StateUpdatePayload); ok && state.State == agent.StateIdle {
			assert.Equal(t, "end_turn", state.StopReason)
			assert.Nil(t, state.Error)
			break
		}
	}
	require.NoError(t, healthy.Close(ctx))
	exit, err = healthyProcess.WaitExit(ctx)
	require.NoError(t, err)
	assert.True(t, exit.Expected)
	require.NoError(t, healthyProcess.WaitRelease(ctx))
}

func TestAntigravitySessionEOFDoesNotReleaseLocalProcess(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	command := filepath.Join(t.TempDir(), "fake-agy")
	require.NoError(t, os.WriteFile(command, []byte(`#!/bin/sh
IFS= read -r line || exit 1
printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}'
IFS= read -r line || exit 2
printf '%s\n' \
  '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"attached"}}' \
  '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"attached","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"before EOF"}}}}'
exec 1>&-
while IFS= read -r line; do :; done
`), 0o700))
	core := adapter.New(adapter.Config{Launch: &adapter.LaunchOptions{Executable: command}})
	_, err := core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })
	session, err := core.Open(ctx, agent.OpenOptions{Cwd: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, session.Close(context.Background())) })
	events, err := session.Events()
	require.NoError(t, err)
	nextNativeEvent(t, ctx, events, agent.NativeEventConsumed)
	event, err := events.Next(ctx)
	require.NoError(t, err)
	message, ok := event.Payload.(agent.MessageChunk)
	require.True(t, ok)
	require.Len(t, message.Content, 1)
	assert.Equal(t, "before EOF", message.Content[0].Text.Text)
	_, err = events.Next(ctx)
	require.ErrorIs(t, err, io.EOF)
	require.Equal(t, agent.ErrorUnavailable, agent.CodeOf(err))

	process := antigravityLocalProcess(t, session)
	noWait, stop := context.WithCancel(ctx)
	stop()
	_, err = process.WaitExit(noWait)
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorIs(t, process.WaitRelease(noWait), context.Canceled)
	require.Error(t, core.Stop(ctx), "EOF must not release the Session lease")
	waitCtx, cancelWait := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancelWait()
	require.ErrorIs(t, session.Wait(waitCtx), context.DeadlineExceeded)
	closed := make(chan error, 2)
	for range cap(closed) {
		go func() { closed <- session.Close(ctx) }()
	}
	for range cap(closed) {
		select {
		case err := <-closed:
			require.NoError(t, err)
		case <-ctx.Done():
			t.Fatal("concurrent Close did not complete after EOF")
		}
	}
	probe, cancelProbe := context.WithCancel(t.Context())
	cancelProbe()
	require.NotErrorIs(t, session.Wait(probe), context.Canceled)
	require.NoError(t, core.Stop(ctx))
	exit, err := process.WaitExit(ctx)
	require.NoError(t, err)
	assert.True(t, exit.Expected)
	assert.NoError(t, exit.WaitErr)
	require.NoError(t, process.WaitRelease(ctx))
}

func TestAntigravitySessionProcessTermination(t *testing.T) {
	for _, tc := range []struct {
		name       string
		afterOpen  string
		afterEOF   string
		streamErr  error
		exitErr    error
		closeErr   error
		releaseErr error
		expected   bool
	}{
		{
			name:      "unexpected exit",
			afterOpen: `exit 7`,
			streamErr: io.EOF,
			exitErr:   native.ErrProcess,
			closeErr:  native.ErrProcess,
		},
		{
			name:      "explicit nonzero exit",
			afterEOF:  `exit 7`,
			streamErr: native.ErrProcess,
			exitErr:   native.ErrProcess,
			closeErr:  native.ErrProcess,
			expected:  true,
		},
		{
			name:     "explicit forced exit",
			afterEOF: `while :; do :; done`,
			exitErr:  native.ErrProcess,
			expected: true,
		},
		{
			name:       "malformed frame",
			afterOpen:  `printf '%s\n' '{malformed'`,
			afterEOF:   `exit 7`,
			streamErr:  native.ErrProtocol,
			exitErr:    native.ErrProcess,
			closeErr:   native.ErrProcess,
			releaseErr: native.ErrProtocol,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			command := filepath.Join(t.TempDir(), "fake-agy")
			script := `#!/bin/sh
IFS= read -r line || exit 1
printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}'
IFS= read -r line || exit 2
printf '%s\n' '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"attached"}}'
` + tc.afterOpen + `
while IFS= read -r line; do :; done
` + tc.afterEOF + "\n"
			require.NoError(t, os.WriteFile(command, []byte(script), 0o700))
			core := adapter.New(adapter.Config{Launch: &adapter.LaunchOptions{Executable: command}})
			_, err := core.Start(ctx)
			require.NoError(t, err)
			session, err := core.Open(ctx, agent.OpenOptions{Cwd: t.TempDir()})
			require.NoError(t, err)
			t.Cleanup(func() { _ = session.Close(context.Background()) })
			process := antigravityLocalProcess(t, session)
			events, err := session.Events()
			require.NoError(t, err)
			nextNativeEvent(t, ctx, events, agent.NativeEventConsumed)
			if tc.expected {
				require.ErrorIs(t, session.Close(ctx), tc.closeErr)
			}
			_ = session.Wait(ctx)
			require.NoError(t, ctx.Err())
			require.NoError(t, core.Stop(ctx), "Wait must follow Core lease release")
			assert.ErrorIs(t, session.Wait(ctx), tc.streamErr)
			exit, err := process.WaitExit(ctx)
			require.NoError(t, err)
			assert.Equal(t, tc.expected, exit.Expected)
			assert.ErrorIs(t, exit.WaitErr, tc.exitErr)
			assert.ErrorIs(t, process.WaitRelease(ctx), tc.releaseErr)
			closeErr := session.Close(ctx)
			assert.ErrorIs(t, closeErr, tc.closeErr)
			if tc.closeErr != nil {
				var exitError *exec.ExitError
				require.ErrorAs(t, closeErr, &exitError)
				assert.Equal(t, 7, exitError.ExitCode())
			}
			_, err = events.Next(ctx)
			if tc.streamErr == nil {
				assert.ErrorIs(t, err, io.EOF)
				assert.NoError(t, session.Wait(ctx))
			} else {
				assert.ErrorIs(t, err, tc.streamErr)
				assert.Same(t, err, session.Wait(ctx))
			}
		})
	}
}

func antigravityLocalProcess(t *testing.T, session agent.Session) agent.LocalProcess {
	t.Helper()
	owner, ok := session.(agent.LocalProcessOwner)
	require.True(t, ok)
	process, ok := owner.LocalProcess()
	require.True(t, ok)
	return process
}

func processSessionOptions(t *testing.T, id string) (agent.OpenOptions, string) {
	t.Helper()
	cwd := t.TempDir()
	pidFile := filepath.Join(cwd, "child-pid")
	return agent.OpenOptions{Cwd: cwd, ProcessEnv: map[string]string{
		"AGY_TEST_PID_FILE": pidFile, "AGY_TEST_SESSION_ID": id,
	}}, pidFile
}

func findAntigravityTestProcess(t *testing.T, pidFile string) *os.Process {
	t.Helper()
	data, err := os.ReadFile(pidFile)
	require.NoError(t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	require.NoError(t, err)
	require.Greater(t, pid, 1, "invalid process ID in %s", pidFile)
	child, err := os.FindProcess(pid)
	require.NoError(t, err)
	t.Cleanup(func() { _ = child.Release() })
	return child
}
