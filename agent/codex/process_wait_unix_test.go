//go:build darwin || linux

package agentcodex_test

import (
	"context"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

func TestCodexCoreProcessWaitCannotConfirmExit(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if os.Getenv("CODEX_CORE_IGNORE_SIGCHLD") != "1" {
		executable, err := os.Executable()
		require.NoError(t, err)
		cmd := exec.CommandContext(ctx, executable, "-test.run=^TestCodexCoreProcessWaitCannotConfirmExit$")
		cmd.Env = append(cmd.Environ(), "CODEX_CORE_IGNORE_SIGCHLD=1", "GORACE=atexit_sleep_ms=0")
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", output)
		return
	}

	// Isolate the signal disposition from the rest of the test binary. The
	// kernel discards the child's status, so the SDK's sole Wait gets ECHILD.
	signal.Ignore(syscall.SIGCHLD)
	provider := startOwnedCodexCore(t, ctx)
	client, err := provider.NativeClient()
	require.NoError(t, err)
	require.NoError(t, client.Call(ctx, "synthetic/finalExit", nil, nil))
	process, ok := provider.LocalProcess()
	require.True(t, ok)
	exit, err := process.WaitExit(ctx)
	assert.ErrorIs(t, err, syscall.ECHILD)
	assert.Equal(t, agent.ProcessExit{}, exit)
	assert.ErrorIs(t, process.WaitRelease(ctx), syscall.ECHILD)
	assert.ErrorIs(t, provider.Stop(ctx), syscall.ECHILD)
	lateExit, err := process.WaitExit(ctx)
	assert.ErrorIs(t, err, syscall.ECHILD)
	assert.Equal(t, exit, lateExit)
}
