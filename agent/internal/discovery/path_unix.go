//go:build darwin || linux

package discovery

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"

	"github.com/zoumo/agent-sdk-go/agent"
)

type pathSearch struct {
	dirs    []string
	project fs.FileInfo
}

type entry struct {
	path   string
	target string
	trace  []fs.FileInfo
}

func searchPath() (pathSearch, error) {
	search := pathSearch{dirs: filepath.SplitList(os.Getenv("PATH"))}
	cwd, err := os.Getwd()
	if err != nil {
		return search, untrustedPath()
	}
	cwd, err = filepath.EvalSymlinks(cwd)
	if err != nil {
		return search, untrustedPath()
	}
	if filepath.Dir(cwd) == cwd {
		return search, nil
	}
	info, err := os.Stat(cwd)
	if err != nil {
		return search, untrustedPath()
	}
	if home, err := os.UserHomeDir(); err == nil {
		if homeInfo, err := os.Stat(home); err == nil && os.SameFile(info, homeInfo) {
			return search, nil
		}
	}
	search.project = info
	for dir := cwd; filepath.Dir(dir) != dir; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			search.project, err = os.Stat(dir)
			if err != nil {
				return search, untrustedPath()
			}
			break
		}
	}
	return search, nil
}

func (search pathSearch) find(ctx context.Context, command string) (entry, error) {
	for _, dir := range search.dirs {
		if err := ctx.Err(); err != nil {
			return entry{}, err
		}
		if dir == "" {
			dir = "."
		}
		path := strings.TrimRight(dir, "/") + "/" + command
		info, err := os.Lstat(path)
		switch {
		case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
			continue
		case err != nil:
			return entry{}, untrustedPath()
		case info.Mode()&fs.ModeSymlink == 0 && !executable(info):
			continue
		}
		if !filepath.IsAbs(path) || slices.Contains(strings.Split(path, "/"), "..") {
			return entry{}, untrustedPath()
		}
		path = filepath.Clean(path)
		target, trace, err := search.inspect(ctx, path)
		if err != nil {
			return entry{}, err
		}
		if !executable(trace[len(trace)-1]) {
			continue
		}
		if _, err := exec.LookPath(target); err != nil {
			return entry{}, untrustedPath()
		}
		return entry{path: path, target: target, trace: trace}, nil
	}
	return entry{}, fs.ErrNotExist
}

func (search pathSearch) inspect(ctx context.Context, path string) (string, []fs.FileInfo, error) {
	root, err := os.Lstat("/")
	if err != nil || !trusted(root) || !trustedACL("/") {
		return "", nil, untrustedPath()
	}
	trace := []fs.FileInfo{root}
	resolved := "/"
	links := 0
	for parts := strings.Split(path, "/"); len(parts) > 0; {
		if err := ctx.Err(); err != nil {
			return "", nil, err
		}
		part := parts[0]
		parts = parts[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			resolved = filepath.Dir(resolved)
			continue
		}
		next := filepath.Join(resolved, part)
		info, err := os.Lstat(next)
		if err != nil || !trusted(info) || !trustedACL(next) || (search.project != nil && os.SameFile(info, search.project)) {
			return "", nil, untrustedPath()
		}
		trace = append(trace, info)
		if info.Mode()&fs.ModeSymlink == 0 {
			if len(parts) > 0 && !info.IsDir() {
				return "", nil, untrustedPath()
			}
			resolved = next
			continue
		}
		links++
		dest, err := os.Readlink(next)
		if err != nil || links > 40 {
			return "", nil, untrustedPath()
		}
		if filepath.IsAbs(dest) {
			resolved = "/"
		}
		parts = append(strings.Split(dest, "/"), parts...)
	}
	return resolved, trace, nil
}

func (search pathSearch) recheck(ctx context.Context, initial entry) error {
	target, trace, err := search.inspect(ctx, initial.path)
	if err != nil {
		return err
	}
	if target != initial.target || len(trace) != len(initial.trace) {
		return untrustedPath()
	}
	for index, info := range trace {
		previous := initial.trace[index]
		if !os.SameFile(info, previous) || info.Mode() != previous.Mode() ||
			(!info.IsDir() && (info.Size() != previous.Size() || !info.ModTime().Equal(previous.ModTime()))) {
			return untrustedPath()
		}
	}
	return nil
}

func trusted(info fs.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || (stat.Uid != 0 && stat.Uid != uint32(os.Geteuid())) {
		return false
	}
	mode := info.Mode()
	if mode&fs.ModeSymlink != 0 {
		return true
	}
	if mode.IsDir() && mode&fs.ModeSticky != 0 {
		return true
	}
	return mode&0o002 == 0 && (mode&0o020 == 0 || (runtime.GOOS == "darwin" && stat.Gid == 80)) &&
		mode&(fs.ModeSetuid|fs.ModeSetgid) == 0
}

func executable(info fs.FileInfo) bool {
	return info.Mode().IsRegular() && info.Mode()&0o111 != 0
}

func untrustedPath() error {
	return failure(agent.ErrorFailedPrecondition, "discovery_untrusted_path")
}
