//go:build darwin || linux

package e2e_test

import (
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentpi "github.com/zoumo/agent-sdk-go/agent/pi"
	pie2e "github.com/zoumo/agent-sdk-go/internal/testsupport/pi/e2e"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestOfficialPiSessionProcessExit(t *testing.T) {
	cli, _ := pie2e.CLI(t, "AGENT_SDK_TEST_PI_CLI")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	root, cwd, configDir, sessionDir := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	calls := make(chan string, 8)
	server := httptest.NewServer(injectModel(calls, nil, ctx.Done()))
	t.Cleanup(server.Close)
	models := `{"providers":{"localexit":{"api":"openai-completions","apiKey":"loopback-only","baseUrl":"` + server.URL + `/v1","models":[{"id":"fixture"}]}}}`
	require.NoError(t, os.WriteFile(filepath.Join(configDir, "models.json"), []byte(models), 0o600))
	launcher := filepath.Join(root, "pi-launch")
	require.NoError(t, os.WriteFile(launcher, []byte(`#!/bin/sh
cli="$1"
shift
printf '%s' "$$" > "$SDK_PI_PROBE_PIDFILE"
printf '%s\n' "$$" >> "$SDK_PI_PROBE_LAUNCHES"
exec "$cli" --offline --no-extensions --no-mcp --no-skills --no-context-files --no-prompt-templates --no-approve "$@"
`), 0o700))
	core := agentpi.New(agentpi.Config{
		Launch: &agentpi.LaunchOptions{Executable: launcher, Args: []string{cli}, Env: processenv.Complete([]string{
			"PATH=" + os.Getenv("PATH"), "HOME=" + root,
			"PI_CODING_AGENT_DIR=" + configDir, "PI_CODING_AGENT_SESSION_DIR=" + sessionDir,
			"SDK_PI_PROBE_LAUNCHES=" + filepath.Join(root, "launches"),
		})},
		Provider:               "localexit",
		DisableContextSampling: true,
	})
	_, err := core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = core.Stop(context.Background()) })
	options := func(label string) agent.OpenOptions {
		return agent.OpenOptions{
			Cwd: cwd, Config: agent.SessionConfig{Model: "fixture"}, Tools: agent.ToolOptions{RestrictLocal: true},
			ProcessEnv: map[string]string{"SDK_PI_PROBE_PIDFILE": filepath.Join(root, label+".pid")},
		}
	}
	first, err := core.Open(ctx, options("crash"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = first.Close(context.Background()) })
	second, err := core.Open(ctx, options("healthy"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = second.Close(context.Background()) })
	require.NotEqual(t, first.ID(), second.ID())
	firstPID := requirePiProbeProcess(t, ctx, root, "crash")
	secondPID := requirePiProbeProcess(t, ctx, root, "healthy")
	require.NotEqual(t, firstPID, secondPID)
	secondProcess := requirePiProcessEvidence(t, second)

	completeSeed := func(session agent.Session) {
		stream, err := session.Events()
		require.NoError(t, err)
		submit(t, ctx, session, "SEED_REQUEST", agent.InputAppliedNewWork)
		require.Contains(t, readModelCall(t, ctx, calls), "SEED_REQUEST")
		require.Equal(t, "SEED_RESULT", collectUntilIdle(t, ctx, stream).assistantText)
	}
	completeSeed(first)
	require.NoError(t, syscall.Kill(firstPID, syscall.SIGKILL))
	firstProcess := requirePiProcessEvidence(t, first)
	exited, err := firstProcess.WaitExit(ctx)
	require.NoError(t, err)
	require.False(t, exited.Expected)
	var nativeExit *exec.ExitError
	require.ErrorAs(t, exited.WaitErr, &nativeExit)
	status, ok := nativeExit.Sys().(syscall.WaitStatus)
	require.True(t, ok)
	require.Equal(t, syscall.SIGKILL, status.Signal())
	require.NoError(t, firstProcess.WaitRelease(ctx))
	_ = first.Wait(ctx)
	require.NoError(t, ctx.Err())
	require.Error(t, first.Wait(ctx))
	require.ErrorIs(t, syscall.Kill(firstPID, 0), syscall.ESRCH)

	wait, stopWaiting := context.WithTimeout(ctx, 15*time.Millisecond)
	defer stopWaiting()
	_, err = secondProcess.WaitExit(wait)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.ErrorIs(t, secondProcess.WaitRelease(wait), context.DeadlineExceeded)
	require.Equal(t, secondPID, requirePiProbeProcess(t, ctx, root, "healthy"))
	completeSeed(second)
	resumed, err := core.Resume(ctx, agent.ResumeOptions{SessionID: first.ID(), OpenOptions: options("resumed")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = resumed.Close(context.Background()) })
	require.Equal(t, first.ID(), resumed.ID())
	resumedPID := requirePiProbeProcess(t, ctx, root, "resumed")
	require.NotEqual(t, firstPID, resumedPID)
	require.NotEqual(t, secondPID, resumedPID)
	resumedProcess := requirePiProcessEvidence(t, resumed)
	require.NoError(t, resumed.Close(ctx))
	resumedExit, err := resumedProcess.WaitExit(ctx)
	require.NoError(t, err)
	require.True(t, resumedExit.Expected)
	require.NoError(t, resumedExit.WaitErr)
	require.NoError(t, resumedProcess.WaitRelease(ctx))
	lateExit, err := firstProcess.WaitExit(ctx)
	require.NoError(t, err)
	require.Equal(t, exited, lateExit)
	require.NoError(t, firstProcess.WaitRelease(ctx))
	require.NoError(t, second.Close(ctx))
	require.ErrorIs(t, syscall.Kill(resumedPID, 0), syscall.ESRCH)
	require.ErrorIs(t, syscall.Kill(secondPID, 0), syscall.ESRCH)
	require.NoError(t, core.Stop(ctx))
	expectNoModelCall(t, calls)
	launches, err := os.ReadFile(filepath.Join(root, "launches"))
	require.NoError(t, err)
	require.Equal(t, []string{strconv.Itoa(firstPID), strconv.Itoa(secondPID), strconv.Itoa(resumedPID)}, strings.Fields(string(launches)))
	t.Logf("Pi child %d reported unexpected exit and release after SIGKILL. Sibling %d completed a loopback turn. Child %d resumed the original Session and reported expected exit and release.", firstPID, secondPID, resumedPID)
}

func requirePiProcessEvidence(t *testing.T, session agent.Session) agent.LocalProcess {
	t.Helper()
	owner, ok := session.(agent.LocalProcessOwner)
	require.True(t, ok)
	process, ok := owner.LocalProcess()
	require.True(t, ok)
	return process
}

func requirePiProbeProcess(t *testing.T, ctx context.Context, root, label string) int {
	t.Helper()
	pid := readPiPID(t, root, label)
	output, err := exec.CommandContext(ctx, "ps", "-p", strconv.Itoa(pid), "-o", "ppid=", "-o", "command=").Output()
	require.NoError(t, err)
	parent, command, found := strings.Cut(strings.TrimSpace(string(output)), " ")
	require.True(t, found)
	require.Equal(t, strconv.Itoa(os.Getpid()), parent)
	require.True(t, filepath.Base(strings.TrimSpace(command)) == "pi" || strings.Contains(command, "--mode rpc"), "pid %d is not Pi RPC", pid)
	require.NoError(t, syscall.Kill(pid, 0))
	return pid
}
