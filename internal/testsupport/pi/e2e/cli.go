package pie2e

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func CLI(t *testing.T, executableEnv string) (string, string) {
	t.Helper()
	expected := os.Getenv("PI_E2E_VERSION")
	if expected == "" {
		expected = "1.10.0"
	}
	return CLIAtVersion(t, executableEnv, expected), expected
}

func CLIAtVersion(t *testing.T, executableEnv, expected string) string {
	t.Helper()
	executable := os.Getenv(executableEnv)
	if executable == "" {
		t.Skipf("set %s to the absolute Pi executable for this loopback check", executableEnv)
	}
	require.True(t, filepath.IsAbs(executable), "%s must be an absolute path", executableEnv)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, executable, "--version").Output()
	require.NoError(t, err)
	version := strings.TrimSpace(string(output))
	require.Equal(t, expected, version)
	t.Logf("Pi %s local loopback", version)
	return executable
}
