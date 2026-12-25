package claudetest

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAssignedSessionLiveEnvironmentRunsIsolatedCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the controlled CLI uses /bin/sh")
	}
	source := t.TempDir()
	settings := `{"model":"file-model","env":{"ANTHROPIC_BASE_URL":"https://settings.invalid","ANTHROPIC_API_KEY":"settings-key","CLAUDE_CODE_OAUTH_TOKEN":"settings-oauth","ANTHROPIC_CUSTOM_HEADERS":"X-Fake: settings","ANTHROPIC_MODEL":"settings-model","HOME":"/outside","NODE_OPTIONS":"--require outside.js"},"permissions":{"allow":["Bash"]}}`
	credentials := `{"accessToken":"file-only"}`
	require.NoError(t, os.WriteFile(filepath.Join(source, "settings.json"), []byte(settings), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(source, ".credentials.json"), []byte(credentials), 0o600))
	cli := filepath.Join(t.TempDir(), "fake-claude")
	require.NoError(t, os.WriteFile(cli, []byte(`#!/bin/sh
if [ "$1" = "--version" ]; then
  test -z "${NODE_OPTIONS+x}" || exit 12
  printf 'synthetic Claude\n'
  exit 0
fi
printf '%s\n' "$HOME" "$CLAUDE_CONFIG_DIR" "$ANTHROPIC_BASE_URL" "$ANTHROPIC_AUTH_TOKEN" "$ANTHROPIC_API_KEY" "$CLAUDE_CODE_OAUTH_TOKEN" "$ANTHROPIC_CUSTOM_HEADERS" "$NODE_OPTIONS" "$ANTHROPIC_MODEL" "$ANTHROPIC_DEFAULT_OPUS_MODEL"
/bin/cat "$CLAUDE_CONFIG_DIR/settings.json"
if [ -f "$CLAUDE_CONFIG_DIR/.credentials.json" ]; then
  /bin/cat "$CLAUDE_CONFIG_DIR/.credentials.json"
fi
`), 0o700))
	for name, value := range map[string]string{
		"SDK_REAL_AGENT_E2E": "1", "CLAUDE_E2E": "1", "CI": "", "CLAUDE_E2E_CLI": cli,
		"CLAUDE_E2E_MODEL": "explicit-live-model", "CLAUDE_CONFIG_DIR": source, "HOME": t.TempDir(),
		"NODE_OPTIONS": "--require parent.js", "ANTHROPIC_AUTH_TOKEN": "parent-token", "ANTHROPIC_MODEL": "parent-model",
	} {
		t.Setenv(name, value)
	}
	for _, name := range []string{"ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_CUSTOM_HEADERS"} {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}
	for _, testCase := range []struct {
		name, endpoint string
		wantFile       bool
	}{
		{name: "conflict", endpoint: "https://parent.invalid"},
		{name: "matching", endpoint: "https://settings.invalid", wantFile: true},
	} {
		var config string
		t.Run(testCase.name, func(t *testing.T) {
			t.Setenv("ANTHROPIC_BASE_URL", testCase.endpoint)
			path, model, env := AssignedSessionLiveEnvironment(t)
			require.Equal(t, cli, path)
			require.Equal(t, "explicit-live-model", model)
			cmd := exec.CommandContext(t.Context(), path)
			cmd.Env = env
			output, err := cmd.Output()
			require.NoError(t, err)
			fields := strings.SplitN(string(output), "\n", 11)
			require.Len(t, fields, 11)
			config = fields[1]
			require.NotEqual(t, os.Getenv("HOME"), fields[0])
			require.NotEqual(t, source, config)
			expected := []string{testCase.endpoint, "parent-token", "", "", "", "", "parent-model", model}
			if testCase.wantFile {
				expected[2], expected[3], expected[4] = "settings-key", "settings-oauth", "X-Fake: settings"
			}
			require.Equal(t, expected, fields[2:10])
			copiedSettings, file, hasSeparator := strings.Cut(fields[10], "}\n")
			require.True(t, hasSeparator)
			require.JSONEq(t, `{"model":"file-model"}`, copiedSettings+"}")
			if testCase.wantFile {
				require.Equal(t, credentials, file)
			} else {
				require.Empty(t, file)
			}
			require.Equal(t, testCase.endpoint, os.Getenv("ANTHROPIC_BASE_URL"))
		})
		require.NoDirExists(t, config)
	}
	original, err := os.ReadFile(filepath.Join(source, "settings.json"))
	require.NoError(t, err)
	require.Equal(t, settings, string(original))
}
