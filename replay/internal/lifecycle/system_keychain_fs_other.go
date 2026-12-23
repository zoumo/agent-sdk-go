//go:build !unix

package lifecycle

import (
	"errors"
	"os"
	"path/filepath"
)

type unlinkedDirectory struct {
	root *os.Root
	path string
}

func openUnlinkedSystemDirectory(path string) (*unlinkedDirectory, bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, false, errors.New("path is not an unlinked directory")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, false, err
	}
	return &unlinkedDirectory{root: root, path: path}, true, nil
}

func (d *unlinkedDirectory) openDirectory(name string) (*unlinkedDirectory, bool, error) {
	path := filepath.Join(d.path, name)
	info, err := d.root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, false, errors.New("path is not an unlinked directory")
	}
	root, err := d.root.OpenRoot(name)
	if err != nil {
		return nil, false, err
	}
	return &unlinkedDirectory{root: root, path: path}, true, nil
}

func (d *unlinkedDirectory) ensureDirectory(name string, mode os.FileMode) (*unlinkedDirectory, error) {
	directory, exists, err := d.openDirectory(name)
	if err != nil || exists {
		return directory, err
	}
	if err := d.root.Mkdir(name, mode); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	directory, exists, err = d.openDirectory(name)
	if err != nil || !exists {
		return nil, errors.New("keychain bridge directory disappeared")
	}
	return directory, nil
}

func (d *unlinkedDirectory) mkdir(name string, mode os.FileMode) (bool, error) {
	if err := d.root.Mkdir(name, mode); err != nil {
		if errors.Is(err, os.ErrExist) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (d *unlinkedDirectory) readSymlink(name string) (string, bool, error) {
	_, err := d.root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", true, err
	}
	target, err := d.root.Readlink(name)
	return target, true, err
}

func (d *unlinkedDirectory) symlink(target, name string) error {
	return d.root.Symlink(target, name)
}

func (d *unlinkedDirectory) renameEntry(name string, destination *unlinkedDirectory, destinationName string) error {
	return d.root.Rename(name, filepath.Join(destination.path, destinationName))
}

func (d *unlinkedDirectory) renameEntryNoReplace(string, *unlinkedDirectory, string) error {
	return errors.New("atomic non-replacing rename is unsupported on this system")
}

func (d *unlinkedDirectory) unlink(name string) error {
	return d.root.Remove(name)
}

func (d *unlinkedDirectory) removeDirectory(name string) error {
	return d.root.Remove(name)
}

func (d *unlinkedDirectory) close() error {
	if d == nil || d.root == nil {
		return nil
	}
	root := d.root
	d.root = nil
	return root.Close()
}
