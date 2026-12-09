package agentpi_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentpi "github.com/zoumo/agent-sdk-go/agent/pi"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestPiUnifiedProcessReleasePreservesCleanupFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	root := t.TempDir()
	t.Setenv("TMPDIR", root)
	t.Setenv("TMP", root)
	executable, err := os.Executable()
	require.NoError(t, err)
	core := agentpi.New(agentpi.Config{
		CLIPath: executable, Args: []string{"-test.run=^TestPiRPCPeer$", "--"},
		Env:                    processenv.Declaration{}.WithOverrides("SDK_PI_PEER=1", "GORACE=atexit_sleep_ms=0"),
		DisableContextSampling: true,
	})
	_, err = core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = core.Stop(context.Background()) })
	session, err := core.Open(ctx, agent.OpenOptions{Cwd: t.TempDir(), AdditionalSystemPrompt: "synthetic"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close(context.Background()) })
	owner, ok := session.(agent.LocalProcessOwner)
	require.True(t, ok)
	process, ok := owner.LocalProcess()
	require.True(t, ok)

	paths, err := filepath.Glob(filepath.Join(root, "pi-system-prompt-*"))
	require.NoError(t, err)
	require.Len(t, paths, 1)
	path := paths[0]
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.Mkdir(path, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(path, "hold"), nil, 0o600))

	var cleanupErr *os.PathError
	require.ErrorAs(t, session.Close(ctx), &cleanupErr)
	exit, err := process.WaitExit(ctx)
	require.NoError(t, err)
	assert.True(t, exit.Expected)
	assert.NoError(t, exit.WaitErr)
	released := process.WaitRelease(ctx)
	require.ErrorIs(t, released, cleanupErr)
	assert.Same(t, released, process.WaitRelease(ctx))
}
