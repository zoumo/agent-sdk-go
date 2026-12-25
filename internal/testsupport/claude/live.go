package claudetest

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

	"github.com/zoumo/agent-sdk-go/internal/claudeconfig"
	"github.com/zoumo/agent-sdk-go/internal/confighome"
)

func AssignedSessionLiveEnvironment(t *testing.T) (string, string, []string) {
	t.Helper()
	if os.Getenv("SDK_REAL_AGENT_E2E") != "1" {
		t.Skip("SDK_REAL_AGENT_E2E=1 is required for real model calls")
	}
	require.Equal(t, "1", os.Getenv("CLAUDE_E2E"))
	require.Empty(t, os.Getenv("CI"), "real Claude model calls are forbidden in CI")
	cliPath, model := os.Getenv("CLAUDE_E2E_CLI"), os.Getenv("CLAUDE_E2E_MODEL")
	require.True(t, filepath.IsAbs(cliPath))
	require.NotEmpty(t, model)
	binary, err := os.ReadFile(cliPath)
	require.NoError(t, err)
	config, values, err := claudeconfig.Prepare(claudeconfig.ParentFirst)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(config)) })
	values["HOME"] = t.TempDir()
	values["PATH"] = os.Getenv("PATH")
	values[claudeconfig.ConfigEnv] = config
	values["CLAUDE_CODE_SIMPLE"] = "1"
	values["CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"] = "1"
	values["DISABLE_AUTOUPDATER"] = "1"
	for _, key := range []string{"ANTHROPIC_DEFAULT_HAIKU_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL", "ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_SMALL_FAST_MODEL"} {
		values[key] = model
	}
	env := confighome.Entries(values)
	digest := sha256.Sum256(binary)
	versionCtx, cancelVersion := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancelVersion()
	probe := exec.CommandContext(versionCtx, cliPath, "--version")
	probe.Env = env
	version, err := probe.Output()
	require.NoError(t, err)
	t.Logf("CLI version=%s sha256=%s model=%s", strings.TrimSpace(string(version)), hex.EncodeToString(digest[:]), model)
	return cliPath, model, env
}
