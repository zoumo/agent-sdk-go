//go:build unix

package lifecycle

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

type unlinkedDirectory struct {
	fd int
}

// openUnlinkedSystemDirectory binds anchor once, then opens every component
// below it through no-follow directory descriptors.
func openUnlinkedSystemDirectory(anchor, path string) (*unlinkedDirectory, bool, error) {
	if !filepath.IsAbs(anchor) || filepath.Clean(anchor) != anchor || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, false, errors.New("keychain bridge paths must be clean and absolute")
	}
	relative, err := filepath.Rel(anchor, path)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return nil, false, errors.New("keychain bridge path is outside its trusted directory")
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(anchor))
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	target := filepath.Join(parent, filepath.Base(anchor))
	root, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, false, err
	}
	current := &unlinkedDirectory{fd: root}
	for component := range strings.SplitSeq(strings.TrimPrefix(target, string(filepath.Separator)), string(filepath.Separator)) {
		if component == "" {
			continue
		}
		next, exists, err := openSystemKeychainDirectory(current.fd, component)
		_ = current.close()
		if err != nil {
			return nil, false, err
		}
		if !exists {
			return nil, false, nil
		}
		current = next
	}
	if relative == "." {
		return current, true, nil
	}
	for component := range strings.SplitSeq(relative, string(filepath.Separator)) {
		if component == "" {
			continue
		}
		next, exists, err := openSystemKeychainDirectory(current.fd, component)
		_ = current.close()
		if err != nil {
			return nil, false, err
		}
		if !exists {
			return nil, false, nil
		}
		current = next
	}
	return current, true, nil
}

func openSystemKeychainDirectory(parentFD int, name string) (*unlinkedDirectory, bool, error) {
	flags := unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	fd, err := unix.Openat(parentFD, name, flags, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return &unlinkedDirectory{fd: fd}, true, nil
}

func (d *unlinkedDirectory) openDirectory(name string) (*unlinkedDirectory, bool, error) {
	return openSystemKeychainDirectory(d.fd, name)
}

// requireRegularFile opens name without following a symbolic link and verifies
// the opened descriptor is a regular file. The descriptor is closed without
// reading any content.
func (d *unlinkedDirectory) requireRegularFile(name string) error {
	flags := unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC
	fd, err := unix.Openat(d.fd, name, flags, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG {
		return errors.New("path is not a regular file")
	}
	return nil
}

func (d *unlinkedDirectory) ensureDirectory(name string, mode os.FileMode) (*unlinkedDirectory, error) {
	directory, exists, err := d.openDirectory(name)
	if err != nil || exists {
		return directory, err
	}
	if err := unix.Mkdirat(d.fd, name, uint32(mode.Perm())); err != nil && !errors.Is(err, unix.EEXIST) {
		return nil, err
	}
	directory, exists, err = d.openDirectory(name)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, errors.New("keychain bridge directory disappeared")
	}
	return directory, nil
}

func (d *unlinkedDirectory) mkdir(name string, mode os.FileMode) (bool, error) {
	if err := unix.Mkdirat(d.fd, name, uint32(mode.Perm())); err != nil {
		if errors.Is(err, unix.EEXIST) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (d *unlinkedDirectory) readSymlink(name string) (string, bool, error) {
	buffer := make([]byte, 64*1024)
	n, err := unix.Readlinkat(d.fd, name, buffer)
	if errors.Is(err, unix.ENOENT) {
		return "", false, nil
	}
	if err != nil {
		return "", true, err
	}
	if n == len(buffer) {
		return "", true, errors.New("keychain bridge symbolic link is too long")
	}
	return string(buffer[:n]), true, nil
}

func (d *unlinkedDirectory) symlink(target, name string) error {
	return unix.Symlinkat(target, d.fd, name)
}

func (d *unlinkedDirectory) renameEntry(name string, destination *unlinkedDirectory, destinationName string) error {
	return unix.Renameat(d.fd, name, destination.fd, destinationName)
}

func (d *unlinkedDirectory) unlink(name string) error {
	return unix.Unlinkat(d.fd, name, 0)
}

func (d *unlinkedDirectory) removeDirectory(name string) error {
	return unix.Unlinkat(d.fd, name, unix.AT_REMOVEDIR)
}

func (d *unlinkedDirectory) close() error {
	if d == nil || d.fd < 0 {
		return nil
	}
	fd := d.fd
	d.fd = -1
	return unix.Close(fd)
}
