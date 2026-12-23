//go:build darwin

package lifecycle

import "golang.org/x/sys/unix"

func systemKeychainBridgeAtomicRestoreSupported() bool {
	return true
}

func (d *unlinkedDirectory) renameEntryNoReplace(name string, destination *unlinkedDirectory, destinationName string) error {
	return unix.RenameatxNp(d.fd, name, destination.fd, destinationName, unix.RENAME_EXCL)
}
