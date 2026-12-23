package lifecycle

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/native"
)

const (
	privateEnvironmentName       = "runtime.env.private.json"
	selectedProxyEnvironmentName = "runtime.selected-proxy.private.json"
)

var recordingProxyEnvironmentNames = native.RecordingProxyEnvironmentNames()

func writePrivateEnvironment(root string, values map[string]string) error {
	persisted := make(map[string]string, len(values))
	for name, value := range values {
		if native.IsRecordingProxyEnvironmentName(name) {
			continue
		}
		persisted[name] = value
	}
	if len(persisted) == 0 {
		return nil
	}
	return tool.WriteJSON(filepath.Join(root, privateEnvironmentName), persisted)
}

func readPrivateEnvironment(root string) (map[string]string, error) {
	return readPrivateEnvironmentFile(filepath.Join(root, privateEnvironmentName), "private runtime environment")
}

func writeSelectedProxyEnvironment(root string, values map[string]string) error {
	if len(values) == 0 {
		return nil
	}
	return tool.WriteJSON(filepath.Join(root, selectedProxyEnvironmentName), values)
}

func readSelectedProxyEnvironment(root string) (map[string]string, error) {
	return readPrivateEnvironmentFile(filepath.Join(root, selectedProxyEnvironmentName), "private selected proxy environment")
}

func readPrivateEnvironmentFile(path, description string) (map[string]string, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%s must be a private regular file", description)
	}
	var values map[string]string
	if err := tool.ReadJSON(path, &values); err != nil {
		return nil, err
	}
	return values, nil
}

func prepareExecutionAuthentication(fixture *Fixture, action, root string) error {
	profile, err := agentProfileFor(fixture.AgentType)
	if err != nil {
		return err
	}
	config := filepath.Join(root, "config")
	for _, name := range profile.authFiles {
		if err := os.RemoveAll(filepath.Join(config, name)); err != nil {
			return err
		}
	}
	if action != "record" {
		return nil
	}
	for _, name := range profile.authFiles {
		source := filepath.Join(fixture.ResourceRoot, "private-config", name)
		info, err := os.Lstat(source)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
			return errors.New("private authentication file must be a private regular file")
		}
		if err := os.MkdirAll(config, 0o700); err != nil {
			return err
		}
		target := filepath.Join(config, name)
		if profile.copyAuthFiles {
			// Pi can update its auth store. Keep those writes in this execution.
			if err := tool.CopyFile(source, target); err != nil {
				return err
			}
		} else if err := os.Symlink(source, target); err != nil {
			return err
		}
	}
	return nil
}

func scrubExecutionAuthentication(fixture *Fixture, overlayRoot string, removeKeychainBridge bool) error {
	profile, err := agentProfileFor(fixture.AgentType)
	if err != nil {
		return err
	}
	var errs []error
	for _, name := range profile.authFiles {
		if err := os.RemoveAll(filepath.Join(overlayRoot, "config", name)); err != nil {
			errs = append(errs, err)
		}
	}
	if removeKeychainBridge {
		if !profile.macOSLoginKeychainBridge {
			return errors.Join(append(errs, errors.New("login keychain bridge cleanup requires a Keychain-capable provider"))...)
		}
		errs = append(errs, removeSystemKeychainBridge(fixture.dir, filepath.Join(overlayRoot, "home")))
	}
	return errors.Join(errs...)
}

func environmentNames(values map[string]string) []string {
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func recordingRuntimeEnvironmentNames(private map[string]string) []string {
	names := append(environmentNames(private), recordingProxyEnvironmentNames...)
	slices.Sort(names)
	return slices.Compact(names)
}

func applyRuntimeEnvironment(env map[string]string, names []string, private, selectedProxy map[string]string) {
	for _, name := range names {
		if native.IsRecordingProxyEnvironmentName(name) {
			if value, ok := selectedProxy[name]; ok {
				env[name] = value
				continue
			}
			if value, ok := os.LookupEnv(name); ok {
				env[name] = value
				continue
			}
			delete(env, name)
			continue
		}
		if value, ok := os.LookupEnv(name); ok {
			env[name] = value
			continue
		}
		if value, ok := private[name]; ok {
			env[name] = value
		}
	}
}

func executionRuntimeEnvironment(fixture *Fixture, action, root string) (map[string]string, error) {
	env := baseEnvironment(fixture.AgentType, root)
	if action != "record" {
		return env, nil
	}
	private, err := readPrivateEnvironment(fixture.ResourceRoot)
	if err != nil {
		return nil, err
	}
	selectedProxy, err := readSelectedProxyEnvironment(fixture.ResourceRoot)
	if err != nil {
		return nil, err
	}
	applyRuntimeEnvironment(env, fixture.Routes[action].RuntimeEnv, private, selectedProxy)
	return env, nil
}
