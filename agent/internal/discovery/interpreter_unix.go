//go:build darwin || linux

package discovery

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

var systemSearchDirs = []string{"/usr/bin", "/bin"}

func (search pathSearch) inspectProgram(ctx context.Context, path string) (entry, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return entry{}, untrustedPath()
	}
	target, trace, err := search.inspect(ctx, path)
	if err != nil {
		return entry{}, err
	}
	if !executable(trace[len(trace)-1]) {
		return entry{}, untrustedPath()
	}
	return entry{path: path, target: target, trace: trace}, nil
}

func (search pathSearch) interpreters(ctx context.Context, program, node entry, nodeErr error) ([]entry, error) {
	var chain []entry
	for range 8 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		line, err := interpreterLine(program)
		if err != nil || line == "" {
			return chain, err
		}
		path, arg := splitInterpreter(line)
		program, err = search.inspectProgram(ctx, path)
		if err != nil {
			return nil, err
		}
		chain = append(chain, program)
		if !isEnvInterpreter(program) {
			continue
		}
		switch {
		case arg == "", strings.ContainsAny(arg, "/= \t"), strings.HasPrefix(arg, "-"), arg == ".", arg == "..":
			return nil, untrustedPath()
		case arg == "node" && nodeErr != nil:
			return nil, nodeErr
		case arg == "node" && node.path != "":
			program = node
		default:
			system := pathSearch{dirs: systemSearchDirs, project: search.project}
			program, err = system.find(ctx, arg)
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return nil, untrustedPath()
			}
		}
		chain = append(chain, program)
	}
	return nil, untrustedPath()
}

func isEnvInterpreter(program entry) bool {
	if filepath.Base(program.target) == "env" {
		return true
	}
	target := program.trace[len(program.trace)-1]
	for _, dir := range systemSearchDirs {
		if systemEnv, err := os.Stat(filepath.Join(dir, "env")); err == nil && os.SameFile(target, systemEnv) {
			return true
		}
	}
	return false
}

func splitInterpreter(line string) (string, string) {
	if end := strings.IndexAny(line, " \t"); end >= 0 {
		return line[:end], strings.TrimLeft(line[end:], " \t")
	}
	return line, ""
}

func interpreterLine(program entry) (string, error) {
	fd, err := unix.Open(program.target, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return "", untrustedPath()
	}
	file := os.NewFile(uintptr(fd), program.target)
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !os.SameFile(info, program.trace[len(program.trace)-1]) {
		return "", untrustedPath()
	}
	var buf [256]byte
	length, err := io.ReadFull(file, buf[:])
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return "", untrustedPath()
	}
	line, ok := bytes.CutPrefix(buf[:length], []byte("#!"))
	if !ok {
		return "", nil
	}
	line, _, ended := bytes.Cut(line, []byte("\n"))
	if (!ended && length == len(buf)) || bytes.IndexByte(line, 0) >= 0 {
		return "", untrustedPath()
	}
	shebang := strings.Trim(string(line), " \t")
	if shebang == "" {
		return "", untrustedPath()
	}
	return shebang, nil
}
