package claude_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/client/claude"
)

func TestPrepareIndependentConfigHomeConcurrent(t *testing.T) {
	source := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", source)
	t.Setenv("ANTHROPIC_API_KEY", "parent-only")
	settings := []byte(`{"model":"synthetic-model","effortLevel":"medium","permissions":{"allow":["Bash"]},"hooks":{},"env":{"ANTHROPIC_AUTH_TOKEN":"settings-token","HOME":"/escape","NODE_OPTIONS":"--require hook.js"}}`)
	credentials := []byte(`{"accessToken":"synthetic-file-token"}`)
	require.NoError(t, os.WriteFile(filepath.Join(source, "settings.json"), settings, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(source, ".credentials.json"), credentials, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(source, "CLAUDE.md"), []byte("excluded"), 0o600))

	type result struct {
		dir string
		err error
	}
	results := make(chan result, 2)
	for range cap(results) {
		go func() {
			dir, err := claude.PrepareIndependentConfigHome()
			results <- result{dir, err}
		}()
	}
	first, second := <-results, <-results
	for _, prepared := range []result{first, second} {
		if prepared.dir != "" {
			t.Cleanup(func() { require.NoError(t, os.RemoveAll(prepared.dir)) })
		}
		require.NoError(t, prepared.err)
		require.NotEmpty(t, prepared.dir)
		info, err := os.Stat(prepared.dir)
		require.NoError(t, err)
		if runtime.GOOS != "windows" {
			require.Equal(t, os.FileMode(0o700), info.Mode().Perm())
			for _, name := range []string{"settings.json", ".credentials.json"} {
				info, err := os.Stat(filepath.Join(prepared.dir, name))
				require.NoError(t, err)
				require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
			}
		}
	}
	require.NotEqual(t, first.dir, second.dir)
	require.NoError(t, os.RemoveAll(first.dir))
	copiedSettings, err := os.ReadFile(filepath.Join(second.dir, "settings.json"))
	require.NoError(t, err)
	require.JSONEq(t, `{"model":"synthetic-model","effortLevel":"medium","env":{"ANTHROPIC_AUTH_TOKEN":"settings-token"}}`, string(copiedSettings))
	copiedCredentials, err := os.ReadFile(filepath.Join(second.dir, ".credentials.json"))
	require.NoError(t, err)
	require.Equal(t, credentials, copiedCredentials)
	require.NoFileExists(t, filepath.Join(second.dir, "CLAUDE.md"))
	for name, expected := range map[string][]byte{"settings.json": settings, ".credentials.json": credentials} {
		original, err := os.ReadFile(filepath.Join(source, name))
		require.NoError(t, err)
		require.Equal(t, expected, original)
	}
	require.Equal(t, source, os.Getenv("CLAUDE_CONFIG_DIR"))
	require.Equal(t, "parent-only", os.Getenv("ANTHROPIC_API_KEY"))
}

func TestPrepareIndependentConfigHomeMissingSource(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(t.TempDir(), "missing"))
	dir, err := claude.PrepareIndependentConfigHome()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(dir)) })
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestPrepareIndependentConfigHomeUsesUserHomeFallback(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	require.NoError(t, os.Unsetenv("CLAUDE_CONFIG_DIR"))
	source := filepath.Join(home, ".claude")
	require.NoError(t, os.Mkdir(source, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(source, "settings.json"), []byte(`{"model":"fallback-model"}`), 0o600))

	dir, err := claude.PrepareIndependentConfigHome()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(dir)) })
	copied, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	require.NoError(t, err)
	require.JSONEq(t, `{"model":"fallback-model"}`, string(copied))
}

func TestPrepareIndependentConfigHomeRejectsLinkedAndNonRegularInput(t *testing.T) {
	base, outside := t.TempDir(), t.TempDir()
	target := filepath.Join(outside, "settings.json")
	require.NoError(t, os.WriteFile(target, []byte("{}"), 0o600))
	link := filepath.Join(base, "linked-config")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	require.NoError(t, os.Symlink(target, filepath.Join(base, "settings.json")))
	nonRegular := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(nonRegular, ".credentials.json"), 0o700))
	for _, source := range []string{link + string(os.PathSeparator), base, nonRegular} {
		t.Setenv("CLAUDE_CONFIG_DIR", source)
		dir, err := claude.PrepareIndependentConfigHome()
		require.Error(t, err)
		require.Empty(t, dir)
	}
}

func TestPrepareIndependentConfigHomeRollsBackRejectingMalformedSettings(t *testing.T) {
	source, temp := t.TempDir(), t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", source)
	t.Setenv("TMPDIR", temp)
	t.Setenv("TMP", temp)
	require.NoError(t, os.WriteFile(filepath.Join(source, "settings.json"), []byte(`{"env":[`), 0o600))
	dir, err := claude.PrepareIndependentConfigHome()
	require.Error(t, err)
	require.Empty(t, dir)
	entries, err := os.ReadDir(temp)
	require.NoError(t, err)
	require.Empty(t, entries)
}
