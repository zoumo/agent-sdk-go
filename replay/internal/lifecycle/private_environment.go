package lifecycle

import (
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/zoumo/agent-sdk-go/internal/antigravityconfig"
	"github.com/zoumo/agent-sdk-go/internal/claudeconfig"
	"github.com/zoumo/agent-sdk-go/internal/codexconfig"
	"github.com/zoumo/agent-sdk-go/internal/confighome"
	"github.com/zoumo/agent-sdk-go/internal/piconfig"
	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/native"
)

const privateEnvironmentName = "runtime.env.private.json"

var recordingProxyEnvironmentNames = native.RecordingProxyEnvironmentNames()

func writePrivateEnvironment(root string, values map[string]string) error {
	persisted := confighome.WithoutProxies(values)
	if len(persisted) == 0 {
		return nil
	}
	return confighome.WriteJSON(root, privateEnvironmentName, persisted)
}

func readPrivateEnvironment(root string) (map[string]string, error) {
	values := map[string]string{}
	if err := confighome.ReadPrivateJSON(root, privateEnvironmentName, &values); err != nil {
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
	if fixture.AgentType == "codex" {
		source := filepath.Join(fixture.ResourceRoot, "private-config")
		if err := codexconfig.RestorePrivateConfig(source, config); err != nil {
			return err
		}
		return codexconfig.CopyPrivateAuth(source, config)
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
	if fixture.AgentType == "codex" {
		errs = append(errs, codexconfig.ScrubInlineAuth(filepath.Join(overlayRoot, "config")))
		if err := os.Remove(filepath.Join(overlayRoot, "native.env.private.json")); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
		}
	}
	if removeKeychainBridge {
		if !profile.macOSLoginKeychainBridge {
			return errors.Join(append(errs, errors.New("login keychain bridge cleanup requires a Keychain-capable provider"))...)
		}
		errs = append(errs, fixture.removeSystemKeychainBridge(filepath.Join(overlayRoot, "home")))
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

func applyRuntimeEnvironment(provider string, env map[string]string, names []string, private map[string]string) {
	confighome.ApplyCurrentProxies(env)
	for _, name := range names {
		if native.IsRecordingProxyEnvironmentName(name) {
			continue
		}
		if provider == "claude" {
			if value, ok := private[name]; ok && claudeconfig.IsEnvironmentName(name) {
				env[name] = value
			}
			continue
		}
		if provider == "codex" || provider == "pi" || provider == "antigravity" {
			allowed := provider == "codex" && codexconfig.AllowedEnvironmentName(name) ||
				provider == "pi" && piconfig.IsEnvironmentName(name) ||
				provider == "antigravity" && antigravityconfig.IsEnvironmentName(name)
			if value, ok := private[name]; ok && allowed {
				env[name] = value
			}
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
	applyRuntimeEnvironment(fixture.AgentType, env, fixture.Routes[action].RuntimeEnv, private)
	return env, nil
}
