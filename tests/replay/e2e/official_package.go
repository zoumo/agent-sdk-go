package conformance

import (
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func OfficialInventory(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	require.NoError(t, filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(relative)] = DigestFile(t, path)
		return nil
	}))
	return files
}

func AssertMaterialHashes(t *testing.T, root string, material Object) {
	t.Helper()
	manifest := ReadJSON(t, filepath.Join(root, "manifest.json"))
	require.Equal(t, material["manifestSHA256"], DigestFile(t, filepath.Join(root, "manifest.json")))
	require.Equal(t, material["planSHA256"], DigestFile(t, filepath.Join(root, "plan.json")))
	require.Equal(t, material["sourcePlanSHA256"], DigestFile(t, filepath.Join(root, "source-plan.json")))
	AssertFileHashes(t, root, Obj(manifest["files"]))
	files := OfficialInventory(t, root)
	delete(files, "manifest.json")
	delete(files, "material.json")
	require.Len(t, Obj(manifest["files"]), len(files))
}
