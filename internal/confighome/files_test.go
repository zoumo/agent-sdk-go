package confighome

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPrepareRollsBackAfterWriteFailure(t *testing.T) {
	parent := t.TempDir()
	t.Setenv("TMPDIR", parent)
	t.Setenv("TMP", parent)
	dir, err := Prepare("rollback-", func(dir string) error {
		if err := WriteFile(dir, "settings.json", []byte("synthetic settings")); err != nil {
			return err
		}
		return WriteFile(dir, "settings.json", []byte("must not overwrite"))
	})
	require.ErrorIs(t, err, os.ErrExist)
	require.Empty(t, dir)
	entries, err := os.ReadDir(parent)
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestWriteFileDoesNotFollowDestinationLink(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	target := filepath.Join(outside, "private")
	require.NoError(t, os.WriteFile(target, []byte("untouched"), 0o600))
	if err := os.Symlink(target, filepath.Join(dir, "settings.json")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	require.ErrorIs(t, WriteFile(dir, "settings.json", []byte("must not overwrite")), os.ErrExist)
	data, err := os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, "untouched", string(data))
}
