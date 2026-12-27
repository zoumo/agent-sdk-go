package pi

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPrepareIndependentConfigHomePi(t *testing.T) {
	hostHome := t.TempDir()
	t.Setenv("HOME", hostHome)
	t.Setenv("USERPROFILE", hostHome)
	t.Setenv("PI_CODING_AGENT_DIR", "")
	require.NoError(t, os.Unsetenv("PI_CODING_AGENT_DIR"))
	fallback := filepath.Join(hostHome, ".pi", "agent")
	require.NoError(t, os.MkdirAll(fallback, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(fallback, "models.json"), []byte("fallback model"), 0o600))

	fallbackHome, err := PrepareIndependentConfigHome()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(fallbackHome)) })
	data, err := os.ReadFile(filepath.Join(fallbackHome, "models.json"))
	require.NoError(t, err)
	require.Equal(t, "fallback model", string(data))

	explicit := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", explicit)
	t.Setenv("HTTP_PROXY", "http://parent.invalid")
	parentEnv := os.Environ()
	inputs := map[string]string{
		"auth.json": "synthetic auth", "models.json": "synthetic models", "settings.json": "not imported",
		"extensions/tool.js": "not imported", "sessions/sample.jsonl": "not imported",
	}
	for name, content := range inputs {
		path := filepath.Join(explicit, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	}

	type prepared struct {
		dir string
		err error
	}
	results := make(chan prepared, 2)
	for range 2 {
		go func() {
			dir, err := PrepareIndependentConfigHome()
			results <- prepared{dir: dir, err: err}
		}()
	}
	first, second := <-results, <-results
	for _, result := range []prepared{first, second} {
		require.NoError(t, result.err)
		t.Cleanup(func() { require.NoError(t, os.RemoveAll(result.dir)) })
		stat, err := os.Stat(result.dir)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o700), stat.Mode().Perm())
		entries, err := os.ReadDir(result.dir)
		require.NoError(t, err)
		require.Len(t, entries, 2)
		for _, entry := range entries {
			require.Contains(t, []string{"auth.json", "models.json"}, entry.Name())
			info, err := entry.Info()
			require.NoError(t, err)
			require.True(t, info.Mode().IsRegular())
			require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
			content, err := os.ReadFile(filepath.Join(result.dir, entry.Name()))
			require.NoError(t, err)
			require.Equal(t, inputs[entry.Name()], string(content))
		}
	}
	require.NotEqual(t, first.dir, second.dir)
	require.NoError(t, os.WriteFile(filepath.Join(first.dir, "auth.json"), []byte("local change"), 0o600))
	require.NoError(t, os.RemoveAll(first.dir))
	data, err = os.ReadFile(filepath.Join(second.dir, "auth.json"))
	require.NoError(t, err)
	require.Equal(t, inputs["auth.json"], string(data))
	for name, value := range inputs {
		content, err := os.ReadFile(filepath.Join(explicit, name))
		require.NoError(t, err)
		require.Equal(t, value, string(content))
	}
	require.Equal(t, parentEnv, os.Environ())
}

func TestPrepareIndependentConfigHomePiMissingSource(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(t.TempDir(), "missing"))
	dir, err := PrepareIndependentConfigHome()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(dir)) })
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestPrepareIndependentConfigHomePiRejectsUnsafeSourceAndRollsBack(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TMP", tmp)
	t.Setenv("TEMP", tmp)
	source := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", source)
	require.NoError(t, os.WriteFile(filepath.Join(source, "auth.json"), []byte("first file"), 0o600))
	invalid := filepath.Join(source, "models.json")
	require.NoError(t, os.Mkdir(invalid, 0o700))

	verifyRollback := func() {
		t.Helper()
		dir, err := PrepareIndependentConfigHome()
		require.Error(t, err)
		require.Empty(t, dir)
		entries, err := os.ReadDir(tmp)
		require.NoError(t, err)
		require.Empty(t, entries)
	}
	verifyRollback()
	require.NoError(t, os.Remove(invalid))
	target := filepath.Join(t.TempDir(), "outside.json")
	require.NoError(t, os.WriteFile(target, []byte("outside"), 0o600))
	if err := os.Symlink(target, invalid); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	verifyRollback()
	require.NoError(t, os.Remove(invalid))

	linked := filepath.Join(t.TempDir(), "linked-source")
	require.NoError(t, os.Symlink(source, linked))
	t.Setenv("PI_CODING_AGENT_DIR", linked)
	verifyRollback()

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	require.NoError(t, os.Unsetenv("PI_CODING_AGENT_DIR"))
	require.NoError(t, os.Symlink(source, filepath.Join(home, ".pi")))
	verifyRollback()
	data, err := os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, "outside", string(data))
}
