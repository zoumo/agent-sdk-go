package lifecycle

import (
	"errors"
	"os"
	"path/filepath"
)

// removeExecutionOverlay releases the complete private execution tree after
// its last native connection settles. Neither the shared baseline nor a caller
// directory can satisfy the exact fixture-owned path required here.
func removeExecutionOverlay(fixtureDir, executionID, overlayRoot string) error {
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
	return os.RemoveAll(overlayRoot)
}
