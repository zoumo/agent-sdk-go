package pi

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Pi creates a session when asked to open an absent path. Resolve an exact
// existing header first and check get_state again before handing out the Session.
func (o Options) resumeFile() (string, error) {
	if o.SessionFile != "" {
		path := o.inCwd(o.SessionFile)
		header, err := readSessionHeader(path)
		if err != nil {
			return "", err
		}
		if header.ID != o.ResumeID {
			return "", fmt.Errorf("pi: existing session ID %q differs from %q", header.ID, o.ResumeID)
		}
		if err := checkSessionCwd(o.Cwd, header.Cwd); err != nil {
			return "", err
		}
		return path, nil
	}
	scope, err := o.HistoryScope()
	if err != nil {
		return "", err
	}
	dir := scope.SessionDir
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var found string
	for _, entry := range entries {
		if !entry.Type().IsRegular() || filepath.Ext(entry.Name()) != ".jsonl" {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		header, err := readSessionHeader(path)
		if isInvalidSessionHeader(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		if header.ID != o.ResumeID || checkSessionCwd(o.Cwd, header.Cwd) != nil {
			continue
		}
		if found != "" {
			return "", fmt.Errorf("pi: ambiguous session ID %q in %q", header.ID, dir)
		}
		found = path
	}
	if found == "" {
		return "", fmt.Errorf("pi: session %q in %q: %w", o.ResumeID, dir, os.ErrNotExist)
	}
	return found, nil
}

// HistoryScope resolves the saved-session directory used by exact Resume.
func (o Options) HistoryScope() (HistoryScope, error) {
	dir := o.SessionDir
	if dir == "" {
		dir = o.envValue("PI_CODING_AGENT_SESSION_DIR")
	}
	if dir == "" {
		agentDir := o.envValue("PI_CODING_AGENT_DIR")
		if agentDir == "" {
			home := o.envValue("HOME")
			if home == "" {
				var err error
				home, err = os.UserHomeDir()
				if err != nil {
					return HistoryScope{}, err
				}
			}
			agentDir = filepath.Join(home, ".pi", "agent")
		}
		key := strings.NewReplacer("/", "-", "\\", "-", ":", "-").Replace(strings.TrimPrefix(filepath.ToSlash(o.Cwd), "/"))
		dir = filepath.Join(agentDir, "sessions", "--"+key+"--")
	}
	return HistoryScope{Cwd: o.Cwd, SessionDir: o.inCwd(dir)}, nil
}

func (o Options) inCwd(path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(o.Cwd, path)
}

func (o Options) envValue(key string) string {
	for _, entry := range slices.Backward(o.Env) {
		if value, ok := strings.CutPrefix(entry, key+"="); ok {
			return value
		}
	}
	return os.Getenv(key)
}

const maxSavedHeaderBytes = 1 << 20

var errInvalidHeader = errors.New("pi: invalid native session header")

type sessionHeader struct{ Type, ID, Cwd string }

func checkSessionCwd(requestedCwd, cwd string) error {
	if !filepath.IsAbs(cwd) {
		return fmt.Errorf("pi: session workspace %q is not absolute", cwd)
	}
	if filepath.Clean(requestedCwd) == filepath.Clean(cwd) {
		return nil
	}
	actual, err := os.Stat(cwd)
	requested, requestErr := os.Stat(requestedCwd)
	if err == nil && requestErr == nil && os.SameFile(actual, requested) {
		return nil
	}
	return fmt.Errorf("pi: session workspace %q differs from requested cwd %q", cwd, requestedCwd)
}

func readSessionHeader(path string) (sessionHeader, error) {
	var header sessionHeader
	info, err := os.Lstat(path)
	if err != nil {
		return header, err
	}
	if !info.Mode().IsRegular() {
		return header, fmt.Errorf("%w: %q is not a regular file", errInvalidHeader, path)
	}
	file, err := openHeader(path)
	if err != nil {
		return header, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return header, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return header, errInvalidHeader
	}
	line, err := readSessionHeaderLine(file)
	if err != nil {
		return header, err
	}
	return parseSessionHeader(line)
}

func readSessionHeaderLine(r io.Reader) ([]byte, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 4096), maxSavedHeaderBytes)
	if scanner.Scan() {
		return scanner.Bytes(), nil
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return nil, errInvalidHeader
}

func isInvalidSessionHeader(err error) bool {
	return errors.Is(err, errInvalidHeader) || errors.Is(err, bufio.ErrTooLong)
}

func parseSessionHeader(line []byte) (sessionHeader, error) {
	var header sessionHeader
	if err := json.Unmarshal(line, &header); err != nil || header.Type != "session" || header.ID == "" {
		return header, errInvalidHeader
	}
	return header, nil
}
