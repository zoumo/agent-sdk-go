package pi

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFindResumeFileAfterDeletion(t *testing.T) {
	const unrelated = "00-unrelated.jsonl"
	const target = "99-target.jsonl"
	for _, tc := range []struct {
		name    string
		deleted string
	}{
		{name: "unrelated file disappears", deleted: unrelated},
		{name: "target file disappears", deleted: target},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			options := Options{Cwd: dir, ResumeID: "target-id"}
			require.NoError(t, os.WriteFile(filepath.Join(dir, unrelated), []byte(fmt.Sprintf(`{"type":"session","id":"other-id","cwd":%q}`, dir)+"\n"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(dir, target), []byte(fmt.Sprintf(`{"type":"session","id":%q,"cwd":%q}`, options.ResumeID, dir)+"\n"), 0o600))
			entries, err := os.ReadDir(dir)
			require.NoError(t, err)
			require.Len(t, entries, 2)
			require.NoError(t, os.Remove(filepath.Join(dir, tc.deleted)))

			path, err := options.findResumeFile(dir, entries)
			if tc.deleted == target {
				require.ErrorIs(t, err, os.ErrNotExist)
				require.ErrorContains(t, err, `session "target-id"`)
				require.Empty(t, path)
				return
			}
			require.NoError(t, err)
			require.Equal(t, filepath.Join(dir, target), path)
		})
	}
}
