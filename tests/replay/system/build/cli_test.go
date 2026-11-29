package build

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest"
)

func TestCLIArtifactModesAndReleaseSmoke(t *testing.T) {
	normal, race := testutil.BuildCLI(t, false), testutil.BuildCLI(t, true)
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
