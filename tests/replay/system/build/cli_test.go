package build

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest"
)

func buildCLI(t *testing.T, race bool) string {
	t.Helper()
	name := "AGENT_REPLAY_NORMAL_BIN"
	if race {
		name = "AGENT_REPLAY_RACE_BIN"
	}
	if binary := os.Getenv(name); binary != "" {
		require.NoError(t, testutil.ValidateBinary(binary, race))
		return binary
	}
	root, err := testutil.RepositoryRoot()
	require.NoError(t, err)
	binary := filepath.Join(t.TempDir(), "agent-replay")
	args := []string{"build", "-o", binary}
	if race {
		args = append(args, "-race")
	}
	cmd := exec.CommandContext(t.Context(), "go", append(args, "./cmd/agent-replay")...)
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	return binary
}

func TestCLIArtifactModesAndReleaseSmoke(t *testing.T) {
	normal, race := buildCLI(t, false), buildCLI(t, true)
	require.NoError(t, testutil.ValidateBinary(normal, false))
	require.NoError(t, testutil.ValidateBinary(race, true))
	require.ErrorContains(t, testutil.ValidateBinary(normal, true), "race mode mismatch")
	require.ErrorContains(t, testutil.ValidateBinary(race, false), "race mode mismatch")
	root, err := testutil.RepositoryRoot()
	require.NoError(t, err)
	// The public wrapper rejects an ordinary override before running the caller.
	cmd := exec.CommandContext(t.Context(), "bash", filepath.Join(root, "scripts", "replay", "with-agent-replay.sh"), "--race", "false")
	cmd.Env = append(os.Environ(), "AGENT_REPLAY_BIN="+normal)
	out, err := cmd.CombinedOutput()
	require.Error(t, err)
	require.Contains(t, string(out), "race mode mismatch")
	for _, arg := range []string{"version", "--help"} {
		cmd = exec.CommandContext(t.Context(), normal, arg)
		cmd.Dir = t.TempDir()
		out, err = cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		require.NotEmpty(t, out)
	}
}
