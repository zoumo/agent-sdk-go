//go:build unix && !darwin && !linux

package lifecycle

import (
	"errors"

	"golang.org/x/sys/unix"
)

func (d *unlinkedDirectory) renameEntryNoReplace(name string, destination *unlinkedDirectory, destinationName string) error {
	var stat unix.Stat_t
	err := unix.Fstatat(destination.fd, destinationName, &stat, unix.AT_SYMLINK_NOFOLLOW)
	if err == nil {
		return unix.EEXIST
	}
	if !errors.Is(err, unix.ENOENT) {
		return err
	}
	return unix.Renameat(d.fd, name, destination.fd, destinationName)
}
