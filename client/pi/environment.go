package pi

import (
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

type environment []string

func (o Options) environment() (environment, error) {
	for _, entry := range o.Env {
		name, _, ok := strings.Cut(entry, "=")
		if !ok || name == "" || strings.ContainsRune(entry, 0) {
			return nil, errors.New("pi: invalid environment entry")
		}
	}
	env := make(environment, 0, len(o.Env))
	if !o.ReplaceEnv {
		env = (&exec.Cmd{Dir: o.Cwd}).Environ()
	}
	env = append(env, o.Env...)
	if o.Environment.Empty() {
		return env, nil
	}
	snapshot, err := o.Environment.Resolve(env)
	if err != nil {
		return nil, fmt.Errorf("pi: process environment: %w", err)
	}
	return snapshot.Entries(), nil
}

func (env environment) value(key string) (string, bool) {
	for _, entry := range slices.Backward(env) {
		name, value, ok := strings.Cut(entry, "=")
		if ok && (key == name || runtime.GOOS == "windows" && strings.EqualFold(key, name)) {
			return value, true
		}
	}
	return "", false
}

func (env environment) home() (string, error) {
	key := "HOME"
	if runtime.GOOS == "windows" {
		key = "USERPROFILE"
	}
	home, _ := env.value(key)
	if home == "" {
		return "", fmt.Errorf("pi: effective %s is required to resolve the native home directory", key)
	}
	return home, nil
}

func (env environment) executable(command string) (string, error) {
	if runtime.GOOS == "windows" {
		if _, ok := env.value("SYSTEMROOT"); !ok {
			return "", errors.New("pi: replacement environment requires SYSTEMROOT on Windows")
		}
	}
	if filepath.IsAbs(command) || filepath.Base(command) != command {
		return command, nil
	}
	path, _ := env.value("PATH")
	for _, dir := range filepath.SplitList(path) {
		if !filepath.IsAbs(dir) {
			continue
		}
		if executable, err := exec.LookPath(filepath.Join(dir, command)); err == nil {
			return executable, nil
		}
	}
	return "", &exec.Error{Name: command, Err: exec.ErrNotFound}
}

var windowsShellPath = regexp.MustCompile(`(?i)^/(?:mnt/|cygdrive/)?([a-z])(?:/(.*))?$`)

func (env environment) resolvePath(cwd, path string) (string, error) {
	if runtime.GOOS == "windows" && !strings.Contains(path, `\`) {
		if match := windowsShellPath.FindStringSubmatch(path); match != nil {
			path = strings.ToUpper(match[1]) + `:\` + filepath.FromSlash(match[2])
		}
	}
	switch {
	case path == "~", strings.HasPrefix(path, "~/"), runtime.GOOS == "windows" && strings.HasPrefix(path, `~\`):
		home, err := env.home()
		if err != nil {
			return "", err
		}
		if path == "~" {
			path = home
		} else {
			path = filepath.Join(home, path[2:])
		}
	case strings.HasPrefix(path, "file://"):
		parsed, err := url.Parse(path)
		if err != nil || parsed.User != nil || parsed.Port() != "" || parsed.Path == "" ||
			strings.Contains(strings.ToLower(parsed.EscapedPath()), "%2f") {
			return "", errors.New("pi: invalid native file URL")
		}
		host := parsed.Hostname()
		path = parsed.Path
		if runtime.GOOS == "windows" {
			if strings.Contains(strings.ToLower(parsed.EscapedPath()), "%5c") {
				return "", errors.New("pi: invalid native file URL")
			}
			if host != "" && !strings.EqualFold(host, "localhost") {
				path = "//" + host + path
			} else {
				path = strings.TrimPrefix(path, "/")
				if !filepath.IsAbs(filepath.FromSlash(path)) {
					return "", errors.New("pi: invalid native file URL")
				}
			}
		} else if host != "" && !strings.EqualFold(host, "localhost") {
			return "", errors.New("pi: invalid native file URL")
		}
		path = filepath.FromSlash(path)
	}
	if strings.ContainsRune(path, 0) {
		return "", errors.New("pi: invalid native path")
	}
	if filepath.IsAbs(path) {
		return filepath.Clean(path), nil
	}
	return filepath.Join(cwd, path), nil
}
