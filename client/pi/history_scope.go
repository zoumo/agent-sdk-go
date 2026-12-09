package pi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// HistoryScope resolves the native directory used by exact Resume without
// starting Pi or creating directories.
func (o Options) HistoryScope() (HistoryScope, error) {
	cwd, err := filepath.Abs(o.Cwd)
	if err != nil {
		return HistoryScope{}, err
	}
	o.Cwd = cwd
	env, err := o.environment()
	if err != nil {
		return HistoryScope{}, err
	}
	return o.historyScope(env)
}

func (o Options) historyScope(env environment) (HistoryScope, error) {
	cwd := nativeCwd(o.Cwd)
	dir := o.SessionDir
	if dir == "" {
		dir, _ = env.LookupEnv("PI_CODING_AGENT_SESSION_DIR")
	}
	if dir != "" {
		resolved, err := env.resolvePath(cwd, dir)
		if err != nil {
			return HistoryScope{}, err
		}
		return HistoryScope{Cwd: o.Cwd, SessionDir: resolved}, nil
	}

	agentDir, _ := env.LookupEnv("PI_CODING_AGENT_DIR")
	if agentDir == "" {
		home, err := env.home()
		if err != nil {
			return HistoryScope{}, err
		}
		agentDir = filepath.Join(home, ".pi", "agent")
	}
	agentDir, err := env.resolvePath(cwd, agentDir)
	if err != nil {
		return HistoryScope{}, err
	}
	dir, err = settingsSessionDir(filepath.Join(cwd, ".pi", "settings.json"), filepath.Join(agentDir, "settings.json"))
	if err != nil {
		return HistoryScope{}, err
	}
	if dir == "" {
		key := cwd
		if strings.HasPrefix(key, "/") || strings.HasPrefix(key, `\`) {
			key = key[1:]
		}
		key = strings.NewReplacer("/", "-", `\`, "-", ":", "-").Replace(key)
		dir = filepath.Join(agentDir, "sessions", "--"+key+"--")
	} else {
		dir, err = env.resolvePath(cwd, dir)
		if err != nil {
			return HistoryScope{}, err
		}
	}
	return HistoryScope{Cwd: o.Cwd, SessionDir: dir}, nil
}

func settingsSessionDir(paths ...string) (string, error) {
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) || err == nil && len(data) == 0 {
			continue
		}
		if err != nil {
			return "", err
		}
		var settings map[string]json.RawMessage
		if err := json.Unmarshal(bytes.TrimPrefix(data, []byte("\uFEFF")), &settings); err != nil || settings == nil {
			return "", fmt.Errorf("pi: invalid settings in %q", path)
		}
		if raw, ok := settings["sessionDir"]; ok {
			var dir string
			if err := json.Unmarshal(raw, &dir); err != nil {
				return "", fmt.Errorf("pi: invalid sessionDir in %q", path)
			}
			return dir, nil
		}
	}
	return "", nil
}

func nativeCwd(cwd string) string {
	if physical, err := filepath.EvalSymlinks(cwd); err == nil {
		return physical
	}
	return cwd
}
