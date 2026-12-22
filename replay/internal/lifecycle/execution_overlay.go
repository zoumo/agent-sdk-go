package lifecycle

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// removeOfficialLoginScratch clears only paths through which official agy may
// persist login exchange state. The execution tree itself remains intact: its
// workspace and isolation paths are referenced by execution evidence.
func removeOfficialLoginScratch(fixtureDir, executionID, overlayRoot string, enabled bool) error {
	expected := ExecutionOverlayRoot(fixtureDir, executionID)
	if !filepath.IsAbs(overlayRoot) || filepath.Clean(overlayRoot) != overlayRoot || overlayRoot != expected {
		return errors.New("execution overlay is outside its fixture identity")
	}
	info, err := os.Lstat(overlayRoot)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("execution overlay is not an unlinked directory")
	}
	if !enabled {
		return nil
	}
	var errs []error
	for _, relative := range []string{
		"tmp",
		"home/.config/antigravity",
		"home/.config/antigravity-cli",
		"home/.cache/antigravity",
		"home/.cache/antigravity-cli",
		"home/.local/share/antigravity",
		"home/.local/share/antigravity-cli",
		"home/.gemini/antigravity-cli",
	} {
		errs = append(errs, clearPrivateDirectory(overlayRoot, relative))
	}
	return errors.Join(errs...)
}

func clearPrivateDirectory(root, relative string) error {
	path := root
	for component := range strings.SplitSeq(filepath.ToSlash(relative), "/") {
		if component == "" {
			continue
		}
		path = filepath.Join(path, component)
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("official login scratch traverses a symbolic link")
		}
		if !info.IsDir() {
			return errors.New("official login scratch path is not a directory")
		}
	}
	entries, err := os.ReadDir(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, entry := range entries {
		errs = append(errs, os.RemoveAll(filepath.Join(path, entry.Name())))
	}
	return errors.Join(errs...)
}
