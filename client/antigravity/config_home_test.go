package antigravity

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPrepareIndependentConfigHomeAntigravity(t *testing.T) {
	host := t.TempDir()
	hostConfig := filepath.Join(host, ".gemini", "antigravity-cli")
	require.NoError(t, os.MkdirAll(hostConfig, 0o700))
	settings := filepath.Join(hostConfig, "settings.json")
	require.NoError(t, os.WriteFile(settings, []byte("personal settings and approvals"), 0o600))
	t.Setenv("HOME", host)
	t.Setenv("USERPROFILE", host)
	t.Setenv("GEMINI_API_KEY", "synthetic-parent-key")
	t.Setenv("GOOGLE_GEMINI_BASE_URL", "https://parent.invalid")
	parentEnv := os.Environ()

	first, err := PrepareIndependentConfigHome()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(first)) })
	second, err := PrepareIndependentConfigHome()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(second)) })
	require.NotEqual(t, first, second)
	for _, home := range []string{first, second} {
		info, err := os.Stat(home)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o700), info.Mode().Perm())
		entries, err := os.ReadDir(home)
		require.NoError(t, err)
		require.Empty(t, entries)
	}
	require.NoError(t, os.WriteFile(filepath.Join(first, "local"), []byte("local change"), 0o600))
	require.NoError(t, os.RemoveAll(first))
	require.DirExists(t, second)
	require.NoFileExists(t, filepath.Join(second, "local"))
	unchanged, err := os.ReadFile(settings)
	require.NoError(t, err)
	require.Equal(t, "personal settings and approvals", string(unchanged))
	require.Equal(t, parentEnv, os.Environ())
}

func TestPrepareIndependentConfigHomeAntigravityInvalidTempRoot(t *testing.T) {
	tmp := filepath.Join(t.TempDir(), "not-a-directory")
	require.NoError(t, os.WriteFile(tmp, nil, 0o600))
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TMP", tmp)
	t.Setenv("TEMP", tmp)
	dir, err := PrepareIndependentConfigHome()
	require.Error(t, err)
	require.Empty(t, dir)
}
