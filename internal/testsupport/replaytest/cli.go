package testutil

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// BuildCLI reuses the layer's binary or builds one for a direct test run.
func BuildCLI(t *testing.T, race bool) string {
	t.Helper()
	name := "AGENT_REPLAY_NORMAL_BIN"
	if race {
		name = "AGENT_REPLAY_RACE_BIN"
	}
	if binary := os.Getenv(name); binary != "" {
		require.NoError(t, ValidateBinary(binary, race))
		return binary
	}
	root, err := RepositoryRoot()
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
