package lifecycle

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/confighome"
	"github.com/zoumo/agent-sdk-go/replay/internal/corpus"
)

func TestCodexFixtureBindsPrivateCredentialsOnlyToRecording(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the controlled CLI uses /bin/sh")
	}
	root, source := t.TempDir(), t.TempDir()
	t.Setenv("CODEX_HOME", source)
	t.Setenv("OPENAI_BASE_URL", "https://wrong-provider.invalid")
	t.Setenv("OPENAI_API_KEY", "fixture-wrong-provider-key")
	t.Setenv("SDK_TEST_CODEX_TOKEN", "fixture-saved-codex-key")
	t.Setenv("SDK_TEST_CODEX_ACTOR", "fixture-saved-codex-actor")
	t.Setenv("HTTPS_PROXY", "http://fixture-prepare-proxy.invalid")
	config := `model = "fixture-model"
model_catalog_json = 'catalog.json'
model_provider = "fixture"
[model_providers.fixture]
base_url = "https://selected-provider.invalid/v1"
env_key = "SDK_TEST_CODEX_TOKEN"
experimental_bearer_token = "fixture-private-inline-bearer"
http_headers = {"X-Static" = "fixture-private-inline-header"}
env_http_headers = {"X-Actor" = "SDK_TEST_CODEX_ACTOR"}
[model_providers.unused]
env_key = "TMPDIR"
`
	sourceFiles := map[string]string{
		"config.toml":  config,
		"auth.json":    `{"tokens":{"access_token":"fixture-private-auth-file-key"}}`,
		"catalog.json": `{"models":[{"slug":"fixture-model"}]}`,
	}
	for name, value := range sourceFiles {
		require.NoError(t, os.WriteFile(filepath.Join(source, name), []byte(value), 0o600))
	}
	prepared, err := Prepare(PrepareOptions{FixtureDir: filepath.Join(root, "fixture"), Agent: "codex", Case: "conversation.follow-up", Model: "fixture-model"})
	require.NoError(t, err)
	fixture, err := readFixture(prepared.dir)
	require.NoError(t, err)
	privateConfig := PrivateConfigRoot(fixture.dir)
	for _, name := range []string{"auth.json", "inline-auth.private.json"} {
		info, err := os.Stat(filepath.Join(privateConfig, name))
		require.NoError(t, err)
		require.Equal(t, fs.FileMode(0o600), info.Mode().Perm())
	}
	secrets := []string{
		"fixture-private-inline-bearer", "fixture-private-inline-header", "fixture-private-auth-file-key",
		"fixture-saved-codex-key", "fixture-saved-codex-actor", "fixture-wrong-provider-key",
		"fixture-prepare-proxy.invalid",
	}
	require.NoError(t, filepath.WalkDir(fixture.dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == privateConfig {
			return fs.SkipDir
		}
		if entry.Type().IsRegular() && entry.Name() != privateEnvironmentName {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, secret := range secrets {
				require.NotContains(t, string(data), secret, "%s", path)
			}
		}
		return nil
	}))
	for _, dir := range []string{fixture.Config, filepath.Join(TemplateRoot(fixture.dir, "record"), "config")} {
		data, err := os.ReadFile(filepath.Join(dir, "config.toml"))
		require.NoError(t, err)
		var routing struct {
			Catalog string `toml:"model_catalog_json"`
		}
		require.NoError(t, toml.Unmarshal(data, &routing))
		require.Equal(t, filepath.Join(fixture.Config, "model-catalog.json"), routing.Catalog)
		catalog, err := os.ReadFile(routing.Catalog)
		require.NoError(t, err)
		require.Equal(t, sourceFiles["catalog.json"], string(catalog))
		require.NoFileExists(t, filepath.Join(dir, "auth.json"))
	}

	t.Setenv("CODEX_HOME", "must-not-resolve-at-launch")
	t.Setenv("SDK_TEST_CODEX_TOKEN", "fixture-unmatched-ambient-key")
	t.Setenv("SDK_TEST_CODEX_ACTOR", "fixture-unmatched-ambient-actor")
	t.Setenv("HTTPS_PROXY", "http://fixture-current-proxy.invalid")
	for _, action := range []string{"record", "mock", "verify"} {
		t.Run(action, func(t *testing.T) {
			if action == "mock" {
				for _, path := range []string{
					filepath.Join(fixture.ResourceRoot, privateEnvironmentName),
					filepath.Join(privateConfig, "auth.json"),
					filepath.Join(privateConfig, "inline-auth.private.json"),
				} {
					require.NoError(t, os.WriteFile(path, []byte("must-not-read invalid JSON"), 0o600))
				}
			}
			overlay := filepath.Join(t.TempDir(), action)
			require.NoError(t, os.MkdirAll(filepath.Join(overlay, "config"), 0o700))
			if action == "record" {
				data, err := os.ReadFile(filepath.Join(fixture.Config, "config.toml"))
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(filepath.Join(overlay, "config", "config.toml"), data, 0o600))
			} else {
				require.NoError(t, cleanMockConfig(overlay, map[string]any{"model": "fixture-model"}, fixture.AgentType))
			}
			require.NoError(t, prepareExecutionAuthentication(fixture, action, overlay))
			env, err := executionRuntimeEnvironment(fixture, action, overlay)
			require.NoError(t, err)
			cmd := exec.CommandContext(t.Context(), "/bin/sh", "-eu", "-c", `
printf '%s\n' "$CODEX_HOME" "${HTTPS_PROXY-}" "${SDK_TEST_CODEX_TOKEN-}" "${SDK_TEST_CODEX_ACTOR-}" "${OPENAI_API_KEY-}" "${OPENAI_BASE_URL-}"
cat "$CODEX_HOME/config.toml"
if [ -f "$CODEX_HOME/auth.json" ]; then cat "$CODEX_HOME/auth.json"; fi
`)
			cmd.Env = confighome.Entries(env)
			output, err := cmd.Output()
			require.NoError(t, err)
			require.Equal(t, filepath.Join(overlay, "config"), strings.SplitN(string(output), "\n", 2)[0])
			require.NotContains(t, string(output), "wrong-provider")
			require.NotContains(t, string(output), "unmatched-ambient")
			if action != "record" {
				for _, secret := range secrets {
					require.NotContains(t, string(output), secret)
				}
				require.NotContains(t, string(output), "fixture-current-proxy")
				return
			}
			for _, value := range []string{
				"fixture-current-proxy", "fixture-saved-codex-key", "fixture-saved-codex-actor",
				"https://selected-provider.invalid/v1", "fixture-private-inline-bearer", "fixture-private-inline-header", "fixture-private-auth-file-key",
			} {
				require.Contains(t, string(output), value)
			}
			artifact := t.TempDir()
			report := filepath.Join(artifact, "report.json")
			for _, secret := range secrets[:5] {
				require.NoError(t, os.WriteFile(report, []byte(secret), 0o600))
				status, err := corpus.ScanCaptureCredentialsWithFiles(artifact, "codex", corpus.FileCredentialSources{ExecutionConfig: env["CODEX_HOME"]}, nil, env)
				require.ErrorContains(t, err, "capture contains selected credentials")
				require.Equal(t, "quarantined", status)
			}
			require.NoError(t, os.WriteFile(report, []byte("safe report"), 0o600))
			status, err := corpus.ScanCaptureCredentialsWithFiles(artifact, "codex", corpus.FileCredentialSources{ExecutionConfig: env["CODEX_HOME"]}, nil, env)
			require.NoError(t, err)
			require.Equal(t, "pass", status)
			require.NoError(t, scrubExecutionAuthentication(fixture, overlay, false))
			require.NoFileExists(t, filepath.Join(overlay, "config", "auth.json"))
			clean, err := os.ReadFile(filepath.Join(overlay, "config", "config.toml"))
			require.NoError(t, err)
			require.NotContains(t, string(clean), "fixture-private-inline")
		})
	}
	for name, want := range sourceFiles {
		got, err := os.ReadFile(filepath.Join(source, name))
		require.NoError(t, err)
		require.Equal(t, want, string(got))
	}
}
