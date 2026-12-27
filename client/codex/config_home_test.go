package codex_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/pelletier/go-toml/v2"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/client/codex"
)

func TestCodexIndependentConfigHome(t *testing.T) {
	t.Run("concurrent private copies", func(t *testing.T) {
		source := t.TempDir()
		t.Setenv("CODEX_HOME", source)
		t.Setenv("SYNTHETIC_PROVIDER_TOKEN", "fixture-environment-only")
		files := map[string]string{
			"auth.json":    `{"OPENAI_API_KEY":"fixture-file-key"}`,
			"catalog.json": `{"models":[{"slug":"fixture-model"}]}`,
			"config.toml": `model = "fixture-model"
model_provider = "fixture"
model_catalog_json = "catalog.json"
approval_policy = "never"
cli_auth_credentials_store = "keyring"
[model_providers.fixture]
env_key = "SYNTHETIC_PROVIDER_TOKEN"
http_headers = {"X-Account" = "fixture-inline-header"}
[model_providers.unused]
env_key = "HOME"
[projects.fixture]
trust_level = "trusted"
[mcp_servers.fixture]
command = "not-run"
`,
			"AGENTS.md": "not copied",
		}
		for name, data := range files {
			require.NoError(t, os.WriteFile(filepath.Join(source, name), []byte(data), 0o644))
		}
		type outcome struct {
			dir string
			err error
		}
		results := make(chan outcome, 2)
		for range cap(results) {
			go func() {
				dir, err := codex.PrepareIndependentConfigHome()
				results <- outcome{dir, err}
			}()
		}
		first, second := <-results, <-results
		for _, result := range []outcome{first, second} {
			require.NoError(t, result.err)
			t.Cleanup(func() { require.NoError(t, os.RemoveAll(result.dir)) })
			for name, mode := range map[string]os.FileMode{".": 0o700, "config.toml": 0o600, "auth.json": 0o600, "model-catalog.json": 0o600} {
				info, err := os.Stat(filepath.Join(result.dir, name))
				require.NoError(t, err)
				if runtime.GOOS != "windows" {
					require.Equal(t, mode, info.Mode().Perm())
				}
			}
		}
		require.NotEqual(t, first.dir, second.dir)
		require.NoError(t, os.RemoveAll(first.dir))
		data := readConfigHomeFile(t, second.dir, "config.toml")
		require.NotContains(t, data, "fixture-environment-only")
		require.NotContains(t, data, "approval_policy")
		require.NotContains(t, data, "trust_level")
		require.NotContains(t, data, "mcp_servers")
		require.NotContains(t, data, "unused")
		require.Contains(t, data, "fixture-inline-header")
		require.Contains(t, data, "SYNTHETIC_PROVIDER_TOKEN")
		var config struct {
			Catalog string `toml:"model_catalog_json"`
			Store   string `toml:"cli_auth_credentials_store"`
		}
		require.NoError(t, toml.Unmarshal([]byte(data), &config))
		require.Equal(t, "file", config.Store)
		require.Equal(t, filepath.Join(second.dir, "model-catalog.json"), config.Catalog)
		require.Equal(t, files["catalog.json"], readConfigHomeFile(t, second.dir, "model-catalog.json"))
		require.Equal(t, files["auth.json"], readConfigHomeFile(t, second.dir, "auth.json"))
		require.NoFileExists(t, filepath.Join(second.dir, "AGENTS.md"))
		for name, value := range files {
			require.Equal(t, value, readConfigHomeFile(t, source, name))
		}
		require.Equal(t, source, os.Getenv("CODEX_HOME"))
		require.Equal(t, "fixture-environment-only", os.Getenv("SYNTHETIC_PROVIDER_TOKEN"))
	})

	t.Run("HOME fallback and absent source", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		t.Setenv("CODEX_HOME", "")
		require.NoError(t, os.Unsetenv("CODEX_HOME"))
		dir, err := codex.PrepareIndependentConfigHome()
		require.NoError(t, err)
		defer os.RemoveAll(dir)
		files, err := os.ReadDir(dir)
		require.NoError(t, err)
		require.Empty(t, files)
		source := filepath.Join(home, ".codex")
		require.NoError(t, os.Mkdir(source, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(source, "config.toml"), []byte("model='fallback-model'"), 0o600))
		copied, err := codex.PrepareIndependentConfigHome()
		require.NoError(t, err)
		defer os.RemoveAll(copied)
		require.Contains(t, readConfigHomeFile(t, copied, "config.toml"), "fallback-model")
	})

	t.Run("reject files and links without leaving a temporary directory", func(t *testing.T) {
		for _, kind := range []string{"linked source", "linked config", "linked auth", "linked catalog", "escaping catalog", "auth as catalog", "directory auth", "malformed config"} {
			t.Run(kind, func(t *testing.T) {
				if runtime.GOOS == "windows" {
					t.Skip("POSIX temporary-directory and symlink checks")
				}
				temp, source, external := t.TempDir(), t.TempDir(), t.TempDir()
				t.Setenv("TMPDIR", temp)
				t.Setenv("CODEX_HOME", source)
				outside := filepath.Join(external, "outside")
				require.NoError(t, os.WriteFile(outside, []byte("fixture secret"), 0o600))
				switch kind {
				case "linked source":
					link := filepath.Join(external, "linked-config-dir")
					require.NoError(t, os.Symlink(source, link))
					t.Setenv("CODEX_HOME", link)
				case "linked config":
					require.NoError(t, os.Symlink(outside, filepath.Join(source, "config.toml")))
				case "linked auth":
					require.NoError(t, os.Symlink(outside, filepath.Join(source, "auth.json")))
				case "linked catalog":
					require.NoError(t, os.Symlink(external, filepath.Join(source, "linked")))
					require.NoError(t, os.WriteFile(filepath.Join(source, "config.toml"), []byte("model_catalog_json='linked/outside'"), 0o600))
				case "escaping catalog":
					require.NoError(t, os.WriteFile(filepath.Join(source, "config.toml"), []byte("model_catalog_json='../outside'"), 0o600))
				case "auth as catalog":
					require.NoError(t, os.WriteFile(filepath.Join(source, "auth.json"), []byte(`{"OPENAI_API_KEY":"must-stay-private"}`), 0o600))
					require.NoError(t, os.WriteFile(filepath.Join(source, "config.toml"), []byte("model_catalog_json='auth.json'"), 0o600))
				case "directory auth":
					require.NoError(t, os.Mkdir(filepath.Join(source, "auth.json"), 0o700))
				case "malformed config":
					require.NoError(t, os.WriteFile(filepath.Join(source, "config.toml"), []byte("model = ["), 0o600))
				}
				dir, err := codex.PrepareIndependentConfigHome()
				require.Error(t, err)
				require.Empty(t, dir)
				files, err := os.ReadDir(temp)
				require.NoError(t, err)
				require.Empty(t, files)
				require.Equal(t, "fixture secret", readConfigHomeFile(t, external, "outside"))
			})
		}
	})

	t.Run("roll back on destination write failure", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("requires POSIX permission enforcement for a non-root user")
		}
		temp, source := t.TempDir(), t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(source, "config.toml"), []byte("model='fixture-model'"), 0o600))
		executable, err := os.Executable()
		require.NoError(t, err)
		cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", `umask 0777; exec "$@"`, "codex-write-failure",
			executable, "-test.run=^TestCodexConfigHomeWriteFailurePeer$")
		cmd.Env = append(os.Environ(), "TMPDIR="+temp, "CODEX_HOME="+source, "SDK_TEST_CODEX_WRITE_FAILURE=1")
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", output)
		require.Contains(t, string(output), "PASS")
		files, err := os.ReadDir(temp)
		require.NoError(t, err)
		require.Empty(t, files)
	})
}

func TestCodexConfigHomeWriteFailurePeer(t *testing.T) {
	if os.Getenv("SDK_TEST_CODEX_WRITE_FAILURE") != "1" {
		return
	}
	dir, err := codex.PrepareIndependentConfigHome()
	require.ErrorIs(t, err, os.ErrPermission)
	require.Empty(t, dir)
}

func readConfigHomeFile(t *testing.T, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	require.NoError(t, err)
	return string(data)
}
