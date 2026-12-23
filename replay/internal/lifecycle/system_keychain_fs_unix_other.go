//go:build unix && !darwin && !linux

package lifecycle

import "errors"

func systemKeychainBridgeAtomicRestoreSupported() bool {
	return false
}

func (d *unlinkedDirectory) renameEntryNoReplace(string, *unlinkedDirectory, string) error {
	return errors.New("atomic non-replacing rename is unsupported on this system")
}
