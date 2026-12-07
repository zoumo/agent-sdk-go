package mcpe2e

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func RequireOptIn(t *testing.T, names ...string) {
	t.Helper()
	if os.Getenv("CI") != "" {
		t.Skip("installed Agent checks are forbidden in CI")
	}
	var missing []string
	for _, name := range names {
		if os.Getenv(name) != "1" {
			missing = append(missing, name+"=1")
		}
	}
	if len(missing) != 0 {
		t.Skipf("set %s to opt in to installed Agent checks", strings.Join(missing, " and "))
	}
}

func RequireCLI(t *testing.T, executableEnv, versionEnv string) (string, string) {
	t.Helper()
	path := os.Getenv(executableEnv)
	require.True(t, filepath.IsAbs(path), "%s must be an absolute executable path", executableEnv)
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.True(t, info.Mode().IsRegular())
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	digest := sha256.Sum256(content)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, path, "--version").CombinedOutput()
	require.NoError(t, err)
	fields := strings.Fields(strings.TrimSpace(string(output)))
	require.NotEmpty(t, fields)
	version := fields[0]
	want := os.Getenv(versionEnv)
	require.NotEmpty(t, want, "%s must name the fixed CLI version", versionEnv)
	require.Equal(t, want, version, "installed CLI version does not match the fixed build")
	t.Logf("CLI version=%s sha256=%s path=%s", version, hex.EncodeToString(digest[:]), path)
	return path, version
}
