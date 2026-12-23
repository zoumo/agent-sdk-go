//go:build !unix

package lifecycle

import (
	"errors"
	"os"
)

var errSystemKeychainBridgeUnsupported = errors.New("login keychain bridge is unsupported on this system")

type unlinkedDirectory struct{}

func openUnlinkedSystemDirectory(string, string) (*unlinkedDirectory, bool, error) {
	return nil, false, errSystemKeychainBridgeUnsupported
}

func (d *unlinkedDirectory) openDirectory(string) (*unlinkedDirectory, bool, error) {
	return nil, false, errSystemKeychainBridgeUnsupported
}

func (d *unlinkedDirectory) requireRegularFile(string) error {
	return errSystemKeychainBridgeUnsupported
}

func (d *unlinkedDirectory) ensureDirectory(string, os.FileMode) (*unlinkedDirectory, error) {
	return nil, errSystemKeychainBridgeUnsupported
}

func (d *unlinkedDirectory) mkdir(string, os.FileMode) (bool, error) {
	return false, errSystemKeychainBridgeUnsupported
}

func (d *unlinkedDirectory) readSymlink(string) (string, bool, error) {
	return "", false, errSystemKeychainBridgeUnsupported
}

func (d *unlinkedDirectory) symlink(string, string) error {
	return errSystemKeychainBridgeUnsupported
}

func (d *unlinkedDirectory) renameEntry(string, *unlinkedDirectory, string) error {
	return errSystemKeychainBridgeUnsupported
}

func systemKeychainBridgeAtomicRestoreSupported() bool {
	return false
}

func (d *unlinkedDirectory) renameEntryNoReplace(string, *unlinkedDirectory, string) error {
	return errSystemKeychainBridgeUnsupported
}

func (d *unlinkedDirectory) unlink(string) error {
	return errSystemKeychainBridgeUnsupported
}

func (d *unlinkedDirectory) removeDirectory(string) error {
	return errSystemKeychainBridgeUnsupported
}

func (d *unlinkedDirectory) close() error {
	return nil
}
