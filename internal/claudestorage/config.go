package claudestorage

import (
	"errors"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

const ConfigEnv = "CLAUDE_CONFIG_DIR"

func ConfigOverride(env []string) (string, bool) {
	return lookupEnv(env, ConfigEnv)
}

func ResolveConfigDir(cwd string, env []string) (string, error) {
	config, _ := ConfigOverride(env)
	if config == "" {
		home, _ := lookupEnv(env, "HOME")
		if home == "" {
			return "", errors.New("effective HOME/config unknown")
		}
		config = filepath.Join(home, ".claude")
	}
	if !filepath.IsAbs(config) {
		resolvedCwd, err := filepath.EvalSymlinks(cwd)
		if err != nil {
			return "", err
		}
		config = filepath.Join(resolvedCwd, config)
	}
	return filepath.Clean(config), nil
}

func lookupEnv(env []string, key string) (string, bool) {
	for _, entry := range slices.Backward(env) {
		name, value, ok := strings.Cut(entry, "=")
		if ok && (name == key || runtime.GOOS == "windows" && strings.EqualFold(name, key)) {
			return value, true
		}
	}
	return "", false
}
