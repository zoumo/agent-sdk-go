package lifecycle

import (
	"context"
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

type offlineKeychainKey struct{}

// WithOfflineKeychain scopes a synthetic source to one offline recording.
// An empty source runs the normal login flow without a bridge.
func WithOfflineKeychain(ctx context.Context, source string) context.Context {
	return context.WithValue(ctx, offlineKeychainKey{}, &source)
}

func (f *Fixture) systemKeychainBridgeRequired(action string, plan tool.Object, origin *corpus.OfficialOrigin) bool {
	profile, ok := agentProfiles[f.AgentType]
	return runtime.GOOS == "darwin" && (f.offlineKeychain == nil || *f.offlineKeychain != "") &&
		ok && profile.macOSLoginKeychainBridge && origin != nil && action == "record" && corpus.AntigravityOfficialLogin(plan)
}

func (f *Fixture) systemKeychainSourcePath() (string, error) {
	if f.offlineKeychain != nil {
		return *f.offlineKeychain, nil
	}
	if runtime.GOOS != "darwin" {
		return "", errors.New("macOS login keychain bridge is unsupported on this system")
	}
	account, err := user.Current()
	if err != nil || account.HomeDir == "" || !filepath.IsAbs(account.HomeDir) {
		return "", errors.New("cannot resolve the macOS account home for the login keychain bridge")
	}
	return filepath.Join(filepath.Clean(account.HomeDir), "Library", "Keychains", "login.keychain-db"), nil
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

func (f *Fixture) prepareSystemKeychainBridge(home string) error {
	source, err := f.systemKeychainSourcePath()
	if err != nil {
		return err
	}
	return linkSystemKeychainBridge(f.dir, home, source)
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

func (f *Fixture) validateSystemKeychainBridge(home string) error {
	source, err := f.systemKeychainSourcePath()
	if err != nil {
		return err
	}
	return validateSystemKeychainBridgeTarget(f.dir, home, source)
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
	if !fixture.systemKeychainBridgeRequired(execution.Command, plan, execution.Artifact.OfficialOrigin) {
		return nil, nil
	}
	if err := fixture.validateSystemKeychainBridge(execution.Home); err != nil {
		return nil, err
	}
	return tool.Object{"kind": systemKeychainBridgeKind, "platform": "darwin", "validated": true}, nil
}

func (f *Fixture) removeSystemKeychainBridge(home string) error {
	source, err := f.systemKeychainSourcePath()
	if err != nil {
		return err
	}
	return removeSystemKeychainBridgeTarget(f.dir, home, source)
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
