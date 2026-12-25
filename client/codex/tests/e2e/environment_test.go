package e2e_test

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/codexconfig"
	"github.com/zoumo/agent-sdk-go/internal/confighome"
)

func liveEnvironment(t *testing.T) []string {
	t.Helper()
	config, env, err := codexconfig.Prepare(os.LookupEnv)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(config)) })
	maps.Copy(env, codexconfig.ProcessDefaults(config))
	env["HOME"] = t.TempDir()
	env["TMPDIR"] = t.TempDir()
	env["PATH"] = os.Getenv("PATH")
	env["LANG"] = "C.UTF-8"
	confighome.ApplyCurrentProxies(env)
	return confighome.Entries(env)
}

func TestCodexLiveEnvironmentRunsIsolatedPeer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test peer uses /bin/sh")
	}
	for _, scenario := range []struct {
		name, config, parentEndpoint, expectedEndpoint, expectedKey, expectedDynamic string
		keepAuth                                                                     bool
	}{
		{"selected provider", `model_provider="active"
[model_providers.active]
base_url="https://active.invalid/v1"
env_key="SDK_TEST_ROUTE"
env_http_headers={"X-Account"="SDK_TEST_ACCOUNT"}
[model_providers.unselected]
env_key="SDK_TEST_UNSELECTED"
`, "https://other.invalid/v1", "", "", "route-key:route-account", true},
		{"matching configured endpoint", `openai_base_url="https://configured.invalid/v1"`, "https://configured.invalid/v1/", "", "parent-key", ":", true},
		{"conflicting configured endpoint", `openai_base_url="https://configured.invalid/v1"`, "https://other.invalid/v1", "", "", ":", true},
		{"parent endpoint without configured URL", `model="fixture-model"`, "https://parent.invalid/v1", "https://parent.invalid/v1", "parent-key", ":", false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			source := t.TempDir()
			t.Setenv("CODEX_HOME", source)
			t.Setenv("OPENAI_BASE_URL", scenario.parentEndpoint)
			t.Setenv("OPENAI_API_KEY", "parent-key")
			t.Setenv("SDK_TEST_ROUTE", "route-key")
			t.Setenv("SDK_TEST_ACCOUNT", "route-account")
			t.Setenv("SDK_TEST_UNSELECTED", "ignored-key")
			auth := []byte(`{"OPENAI_API_KEY":"disk-key"}`)
			require.NoError(t, os.WriteFile(filepath.Join(source, "config.toml"), []byte(scenario.config), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(source, "auth.json"), auth, 0o600))

			cmd := exec.CommandContext(t.Context(), "/bin/sh", "-eu", "-c", `
printf '%s\n' "$HOME" "$CODEX_HOME" "${OPENAI_BASE_URL-}" "${OPENAI_API_KEY-}" "${SDK_TEST_ROUTE-}:${SDK_TEST_ACCOUNT-}" "${SDK_TEST_UNSELECTED-}"
test -f "$CODEX_HOME/auth.json" && printf 'has-auth\n'
cat "$CODEX_HOME/config.toml"
`)
			cmd.Env = liveEnvironment(t)
			data, err := cmd.Output()
			require.NoError(t, err)
			lines := strings.Split(string(data), "\n")
			require.GreaterOrEqual(t, len(lines), 7)
			require.NotEqual(t, os.Getenv("HOME"), lines[0])
			require.NotEqual(t, source, lines[1])
			require.Equal(t, []string{scenario.expectedEndpoint, scenario.expectedKey, scenario.expectedDynamic, ""}, lines[2:6])
			require.Equal(t, scenario.keepAuth, lines[6] == "has-auth")
			if scenario.name == "selected provider" {
				require.Contains(t, string(data), "https://active.invalid/v1")
				require.NotContains(t, string(data), "model_providers.unselected")
			}
			require.Equal(t, scenario.parentEndpoint, os.Getenv("OPENAI_BASE_URL"))
			require.Equal(t, source, os.Getenv("CODEX_HOME"))
			original, err := os.ReadFile(filepath.Join(source, "auth.json"))
			require.NoError(t, err)
			require.Equal(t, auth, original)
		})
	}
}
