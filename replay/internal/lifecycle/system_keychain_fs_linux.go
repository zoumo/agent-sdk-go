//go:build linux

package lifecycle

import "golang.org/x/sys/unix"

func (d *unlinkedDirectory) renameEntryNoReplace(name string, destination *unlinkedDirectory, destinationName string) error {
	return unix.Renameat2(d.fd, name, destination.fd, destinationName, unix.RENAME_NOREPLACE)
}
