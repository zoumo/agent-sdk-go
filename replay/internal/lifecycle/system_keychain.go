package lifecycle

import (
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
	return origin != nil && action == "record" && agentType == "antigravity" && corpus.AntigravityOfficialLogin(plan)
}

func originalSystemKeychainSource() (string, error) {
	if runtime.GOOS != "darwin" {
		return "", errors.New("macOS login keychain bridge is unsupported on this system")
	}
	account, err := user.Current()
	if err != nil || account.HomeDir == "" || !filepath.IsAbs(account.HomeDir) {
		return "", errors.New("cannot resolve the macOS account home for the login keychain bridge")
	}
	source := filepath.Join(filepath.Clean(account.HomeDir), "Library", "Keychains", "login.keychain-db")
	info, err := os.Lstat(source)
	if err != nil {
		return "", errors.New("macOS login keychain is unavailable")
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("macOS login keychain is not an unlinked regular file")
	}
	return source, nil
}

func prepareSystemKeychainBridge(home string) error {
	source, err := originalSystemKeychainSource()
	if err != nil {
		return err
	}
	return linkSystemKeychainBridge(home, source)
}

func linkSystemKeychainBridge(home, source string) error {
	if !filepath.IsAbs(source) || filepath.Clean(source) != source {
		return errors.New("login keychain bridge source is not a canonical absolute path")
	}
	info, err := os.Lstat(source)
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("login keychain bridge source is not an unlinked regular file")
	}
	destination, err := ensureUnlinkedDirectory(home, "Library", "Keychains")
	if err != nil {
		return fmt.Errorf("login keychain bridge directory: %w", err)
	}
	target := filepath.Join(destination, "login.keychain-db")
	info, err = os.Lstat(target)
	if os.IsNotExist(err) {
		if err := os.Symlink(source, target); err != nil {
			return errors.New("cannot create the login keychain bridge")
		}
		return nil
	}
	if err != nil {
		return errors.New("cannot inspect the login keychain bridge")
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return errors.New("login keychain bridge destination conflicts with an existing path")
	}
	existing, err := os.Readlink(target)
	if err != nil || existing != source {
		return errors.New("login keychain bridge destination conflicts with another symbolic link")
	}
	return nil
}

func validateSystemKeychainBridge(home string) error {
	source, err := originalSystemKeychainSource()
	if err != nil {
		return err
	}
	target := filepath.Join(home, "Library", "Keychains", "login.keychain-db")
	info, err := os.Lstat(target)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return errors.New("official login requires the macOS login keychain bridge")
	}
	existing, err := os.Readlink(target)
	if err != nil || existing != source {
		return errors.New("macOS login keychain bridge does not target the account login keychain")
	}
	return nil
}

func systemKeychainBridgeEvidence(fixture *Fixture, execution Execution, plan tool.Object) (tool.Object, error) {
	if !systemKeychainBridgeRequired(fixture.AgentType, execution.Command, plan, execution.Artifact.OfficialOrigin) {
		return nil, nil
	}
	if err := validateSystemKeychainBridge(execution.Home); err != nil {
		return nil, err
	}
	return tool.Object{"kind": systemKeychainBridgeKind, "platform": "darwin"}, nil
}

func removeSystemKeychainBridge(home string) error {
	info, err := os.Lstat(home)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("login keychain bridge home is not an unlinked directory")
	}
	path := home
	for _, component := range []string{"Library", "Keychains"} {
		path = filepath.Join(path, component)
		info, err = os.Lstat(path)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return errors.New("login keychain bridge cleanup encountered an unlinked path conflict")
		}
	}
	target := filepath.Join(path, "login.keychain-db")
	info, err = os.Lstat(target)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return errors.New("login keychain bridge cleanup refuses an unexpected destination")
	}
	if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
		return errors.New("cannot remove the login keychain bridge")
	}
	return nil
}

func ensureUnlinkedDirectory(root string, components ...string) (string, error) {
	path := root
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("root is not an unlinked directory")
	}
	for _, component := range components {
		path = filepath.Join(path, component)
		info, err = os.Lstat(path)
		if os.IsNotExist(err) {
			if err := os.Mkdir(path, 0o700); err != nil {
				return "", errors.New("cannot create a private directory")
			}
			continue
		}
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("path component is not an unlinked directory")
		}
	}
	return path, nil
}
