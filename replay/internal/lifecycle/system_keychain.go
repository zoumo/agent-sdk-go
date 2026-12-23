package lifecycle

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"runtime"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/corpus"
)

const systemKeychainBridgeKind = "macos-login-keychain"

func systemKeychainBridgeRequired(agentType, action string, plan tool.Object, origin *corpus.OfficialOrigin) bool {
	profile, ok := agentProfiles[agentType]
	return ok && profile.macOSLoginKeychainBridge && origin != nil && action == "record" && corpus.AntigravityOfficialLogin(plan)
}

func systemKeychainSourcePath() (string, error) {
	if runtime.GOOS != "darwin" {
		return "", errors.New("macOS login keychain bridge is unsupported on this system")
	}
	account, err := user.Current()
	if err != nil || account.HomeDir == "" || !filepath.IsAbs(account.HomeDir) {
		return "", errors.New("cannot resolve the macOS account home for the login keychain bridge")
	}
	return filepath.Join(filepath.Clean(account.HomeDir), "Library", "Keychains", "login.keychain-db"), nil
}

func originalSystemKeychainSource() (string, error) {
	source, err := systemKeychainSourcePath()
	if err != nil {
		return "", err
	}
	if err := validateSystemKeychainSource(source); err != nil {
		return "", err
	}
	return source, nil
}

// validateSystemKeychainSource resolves the account keychain from the trusted
// root with no-follow directory descriptors, so no parent component may be a
// symbolic link, and requires the final file itself to be a regular file.
func validateSystemKeychainSource(source string) error {
	if !filepath.IsAbs(source) || filepath.Clean(source) != source {
		return errors.New("login keychain bridge source is not a canonical absolute path")
	}
	directory, exists, err := openUnlinkedSystemDirectory("/", filepath.Dir(source))
	if err != nil || !exists {
		return errors.New("macOS login keychain is unavailable")
	}
	defer directory.close()
	if err := directory.requireRegularFile(filepath.Base(source)); err != nil {
		return errors.New("macOS login keychain is not an unlinked regular file")
	}
	return nil
}

func prepareSystemKeychainBridge(anchor, home string) error {
	source, err := originalSystemKeychainSource()
	if err != nil {
		return err
	}
	return linkSystemKeychainBridge(anchor, home, source)
}

func linkSystemKeychainBridge(anchor, home, source string) error {
	if err := validateSystemKeychainSource(source); err != nil {
		return err
	}
	homeDirectory, exists, err := openUnlinkedSystemDirectory(anchor, home)
	if err != nil || !exists {
		return errors.New("login keychain bridge home is not an unlinked directory")
	}
	defer homeDirectory.close()
	library, err := homeDirectory.ensureDirectory("Library", 0o700)
	if err != nil {
		return fmt.Errorf("login keychain bridge directory: %w", err)
	}
	defer library.close()
	keychains, err := library.ensureDirectory("Keychains", 0o700)
	if err != nil {
		return fmt.Errorf("login keychain bridge directory: %w", err)
	}
	defer keychains.close()
	const target = "login.keychain-db"
	linked, exists, err := keychains.readSymlink(target)
	if err == nil && exists {
		if linked != source {
			return errors.New("login keychain bridge destination conflicts with another symbolic link")
		}
		return nil
	}
	if err != nil {
		return errors.New("login keychain bridge destination conflicts with an existing path")
	}
	if err := keychains.symlink(source, target); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return errors.New("cannot create the login keychain bridge")
		}
		linked, exists, err = keychains.readSymlink(target)
		if err != nil || !exists || linked != source {
			return errors.New("login keychain bridge destination conflicts with another symbolic link")
		}
	}
	return nil
}

func validateSystemKeychainBridge(anchor, home string) error {
	source, err := systemKeychainSourcePath()
	if err != nil {
		return err
	}
	return validateSystemKeychainBridgeTarget(anchor, home, source)
}

func validateSystemKeychainBridgeTarget(anchor, home, source string) error {
	if err := validateSystemKeychainSource(source); err != nil {
		return err
	}
	homeDirectory, exists, err := openUnlinkedSystemDirectory(anchor, home)
	if err != nil || !exists {
		return errors.New("official login requires the macOS login keychain bridge")
	}
	defer homeDirectory.close()
	library, exists, err := homeDirectory.openDirectory("Library")
	if err != nil || !exists {
		return errors.New("official login requires the macOS login keychain bridge")
	}
	defer library.close()
	keychains, exists, err := library.openDirectory("Keychains")
	if err != nil || !exists {
		return errors.New("official login requires the macOS login keychain bridge")
	}
	defer keychains.close()
	linked, exists, err := keychains.readSymlink("login.keychain-db")
	if err != nil || !exists || linked != source {
		return errors.New("macOS login keychain bridge does not target the account login keychain")
	}
	return nil
}

func systemKeychainBridgeEvidence(fixture *Fixture, execution Execution, plan tool.Object) (tool.Object, error) {
	if !systemKeychainBridgeRequired(fixture.AgentType, execution.Command, plan, execution.Artifact.OfficialOrigin) {
		return nil, nil
	}
	if err := validateSystemKeychainBridge(fixture.dir, execution.Home); err != nil {
		return nil, err
	}
	return tool.Object{"kind": systemKeychainBridgeKind, "platform": "darwin", "validated": true}, nil
}

func removeSystemKeychainBridge(anchor, home string) error {
	source, err := systemKeychainSourcePath()
	if err != nil {
		return err
	}
	return removeSystemKeychainBridgeTarget(anchor, home, source)
}

func removeSystemKeychainBridgeTarget(anchor, home, source string) error {
	if !filepath.IsAbs(source) || filepath.Clean(source) != source {
		return errors.New("login keychain bridge source is not a canonical absolute path")
	}
	if !systemKeychainBridgeAtomicRestoreSupported() {
		return errors.New("login keychain bridge cleanup requires atomic non-replacing rename support")
	}
	homeDirectory, exists, err := openUnlinkedSystemDirectory(anchor, home)
	if err != nil {
		return errors.New("login keychain bridge home is not an unlinked directory")
	}
	if !exists {
		return nil
	}
	defer homeDirectory.close()
	library, exists, err := homeDirectory.openDirectory("Library")
	if err != nil {
		return errors.New("login keychain bridge parent is not an unlinked directory")
	}
	if !exists {
		return nil
	}
	defer library.close()
	keychains, exists, err := library.openDirectory("Keychains")
	if err != nil {
		return errors.New("login keychain bridge parent is not an unlinked directory")
	}
	if !exists {
		return nil
	}
	defer keychains.close()
	captureName, capture, err := createSystemKeychainCaptureDirectory(keychains)
	if err != nil {
		return errors.New("cannot prepare the login keychain bridge cleanup")
	}
	defer capture.close()
	const captureEntry = "entry"
	if err := keychains.renameEntry("login.keychain-db", capture, captureEntry); err != nil {
		_ = capture.close()
		_ = keychains.removeDirectory(captureName)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return errors.New("cannot capture the login keychain bridge for cleanup")
	}
	if err := removeCapturedSystemKeychainBridge(capture, captureEntry, source); err != nil {
		restoreErr := capture.renameEntryNoReplace(captureEntry, keychains, "login.keychain-db")
		if restoreErr != nil {
			return errors.Join(err, fmt.Errorf("cannot restore the captured destination: %w", restoreErr))
		}
		_ = capture.close()
		_ = keychains.removeDirectory(captureName)
		return err
	}
	if err := capture.close(); err != nil {
		return errors.New("cannot close the login keychain bridge cleanup directory")
	}
	if err := keychains.removeDirectory(captureName); err != nil {
		return errors.New("cannot finish the login keychain bridge cleanup")
	}
	return nil
}

func removeCapturedSystemKeychainBridge(capture *unlinkedDirectory, name, source string) error {
	linked, exists, err := capture.readSymlink(name)
	if err != nil || !exists || linked != source {
		return errors.New("login keychain bridge cleanup refuses an unexpected destination")
	}
	if err := capture.unlink(name); err != nil {
		return errors.New("cannot remove the login keychain bridge")
	}
	return nil
}

func createSystemKeychainCaptureDirectory(parent *unlinkedDirectory) (string, *unlinkedDirectory, error) {
	for range 16 {
		name := ".login-keychain-cleanup-" + rand.Text()
		created, err := parent.mkdir(name, 0o700)
		if err != nil {
			return "", nil, err
		}
		if !created {
			continue
		}
		capture, exists, err := parent.openDirectory(name)
		if err != nil || !exists {
			_ = parent.removeDirectory(name)
			return "", nil, errors.New("cannot open a private cleanup directory")
		}
		return name, capture, nil
	}
	return "", nil, errors.New("cannot allocate a private cleanup directory")
}
