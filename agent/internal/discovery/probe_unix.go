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
	"syscall"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
)

const (
	probeBudget = 2 * time.Second
	waitDelay   = 100 * time.Millisecond
	outputLimit = 4 << 10
)

func (probe Probe) Discover(ctx context.Context, opts agent.DiscoverOptions) (agent.Installation, error) {
	if ctx == nil {
		return agent.Installation{}, failure(agent.ErrorInvalidArgument, "discovery_nil_context")
	}
	ctx, cancel := context.WithTimeout(ctx, probeBudget)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return agent.Installation{}, err
	}
	search, err := searchPath()
	if err != nil {
		return agent.Installation{}, err
	}
	selected, err := search.find(ctx, probe.Command)
	if err != nil {
		return agent.Installation{}, err
	}
	result := agent.Installation{Executable: selected.path}
	node, nodeChain, nodeErr := search.versionNode(ctx)
	chain, err := search.interpreters(ctx, selected, node, nodeErr)
	if err != nil {
		return agent.Installation{}, err
	}
	entries := append([]entry{selected}, chain...)
	if !opts.PathOnly {
		if probe.Platform != "" && probe.Platform != runtime.GOOS+"/"+runtime.GOARCH {
			return agent.Installation{}, failure(agent.ErrorUnsupported, "discovery_unsupported_platform")
		}
		if node.path != "" {
			entries = append(entries, node)
			entries = append(entries, nodeChain...)
		}
		output, err := search.versionOutput(ctx, entries, node)
		if err != nil {
			return agent.Installation{}, err
		}
		result.Version, err = probe.ParseVersion(output)
		if err != nil {
			return agent.Installation{}, err
		}
	}
	if err := search.recheckPrograms(ctx, entries); err != nil {
		return agent.Installation{}, err
	}
	if err := ctx.Err(); err != nil {
		return agent.Installation{}, err
	}
	return result, nil
}

func (search pathSearch) versionNode(ctx context.Context) (entry, []entry, error) {
	node, err := search.find(ctx, "node")
	if errors.Is(err, fs.ErrNotExist) {
		return entry{}, nil, nil
	}
	if err != nil {
		return entry{}, nil, err
	}
	chain, err := search.interpreters(ctx, node, entry{}, untrustedPath())
	if err != nil {
		return entry{}, nil, err
	}
	return node, chain, nil
}

func (search pathSearch) recheckPrograms(ctx context.Context, entries []entry) error {
	for _, program := range entries {
		if err := search.recheck(ctx, program); err != nil {
			return err
		}
	}
	return nil
}

func (search pathSearch) versionOutput(ctx context.Context, entries []entry, node entry) (version string, resultErr error) {
	scratch, err := os.MkdirTemp("/tmp", "agent-sdk-discover-")
	if err != nil {
		return "", failure(agent.ErrorUnavailable, "discovery_probe_environment")
	}
	original, err := os.Lstat(scratch)
	if err != nil || !original.IsDir() {
		return "", failure(agent.ErrorUnavailable, "discovery_probe_environment")
	}
	defer func() {
		current, err := os.Lstat(scratch)
		if err == nil {
			if os.SameFile(original, current) {
				err = os.RemoveAll(scratch)
			} else {
				err = fs.ErrExist
			}
		}
		switch {
		case ctx.Err() != nil:
			version, resultErr = "", ctx.Err()
		case err != nil:
			version, resultErr = "", failure(agent.ErrorUnavailable, "discovery_probe_cleanup")
		}
	}()
	home, work := filepath.Join(scratch, "home"), filepath.Join(scratch, "work")
	for _, dir := range []string{home, work} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			return "", failure(agent.ErrorUnavailable, "discovery_probe_environment")
		}
	}

	path := "/usr/bin:/bin"
	if node.path != "" {
		if err := os.Symlink(node.path, filepath.Join(scratch, "node")); err != nil {
			return "", failure(agent.ErrorUnavailable, "discovery_probe_environment")
		}
		path = scratch + ":" + path
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	output := versionOutput{cancel: cancel}
	cmd := exec.CommandContext(runCtx, entries[0].path, "--version")
	cmd.Dir = work
	cmd.Env = []string{"PATH=" + path, "HOME=" + home, "TMPDIR=" + scratch, "LC_ALL=C"}
	cmd.Stdout = &output
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return killGroup(cmd.Process.Pid) }
	cmd.WaitDelay = waitDelay
	if err := search.recheckPrograms(ctx, entries); err != nil {
		return "", err
	}
	err = cmd.Run()
	var cleanupErr error
	if cmd.Process != nil {
		cleanupErr = killGroup(cmd.Process.Pid)
	}
	switch {
	case ctx.Err() != nil:
		return "", ctx.Err()
	case output.overflow:
		return "", failure(agent.ErrorResourceExhausted, "discovery_output_limit")
	case err != nil, cleanupErr != nil:
		return "", failure(agent.ErrorUnavailable, "discovery_probe_failed")
	}
	return string(output.data), nil
}

func killGroup(pid int) error {
	err := syscall.Kill(-pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

type versionOutput struct {
	data     []byte
	cancel   context.CancelFunc
	overflow bool
}

func (output *versionOutput) Write(data []byte) (int, error) {
	remaining := outputLimit - len(output.data)
	output.data = append(output.data, data[:min(len(data), remaining)]...)
	if len(data) > remaining && !output.overflow {
		output.overflow = true
		output.cancel()
	}
	return len(data), nil
}
