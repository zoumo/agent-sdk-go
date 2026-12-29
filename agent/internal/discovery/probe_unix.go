//go:build darwin || linux

package discovery

import (
	"context"
	"errors"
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
	if !opts.PathOnly {
		if probe.Platform != "" && probe.Platform != runtime.GOOS+"/"+runtime.GOARCH {
			return agent.Installation{}, failure(agent.ErrorUnsupported, "discovery_unsupported_platform")
		}
		output, err := search.versionOutput(ctx, selected)
		if err != nil {
			return agent.Installation{}, err
		}
		result.Version, err = probe.ParseVersion(output)
		if err != nil {
			return agent.Installation{}, err
		}
	}
	if err := search.recheck(ctx, selected); err != nil {
		return agent.Installation{}, err
	}
	if err := ctx.Err(); err != nil {
		return agent.Installation{}, err
	}
	return result, nil
}

func (search pathSearch) versionOutput(ctx context.Context, selected entry) (string, error) {
	scratch, err := os.MkdirTemp("/tmp", "agent-sdk-discover-")
	if err != nil {
		return "", failure(agent.ErrorUnavailable, "discovery_probe_environment")
	}
	defer os.RemoveAll(scratch)
	home, work := filepath.Join(scratch, "home"), filepath.Join(scratch, "work")
	for _, dir := range []string{home, work} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			return "", failure(agent.ErrorUnavailable, "discovery_probe_environment")
		}
	}

	path := "/usr/bin:/bin"
	if node, err := search.find(ctx, "node"); err == nil {
		if err := search.recheck(ctx, node); err != nil {
			return "", err
		}
		if err := os.Symlink(node.path, filepath.Join(scratch, "node")); err != nil {
			return "", failure(agent.ErrorUnavailable, "discovery_probe_environment")
		}
		path = scratch + ":" + path
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	output := versionOutput{cancel: cancel}
	cmd := exec.CommandContext(runCtx, selected.path, "--version")
	cmd.Dir = work
	cmd.Env = []string{"PATH=" + path, "HOME=" + home, "TMPDIR=" + scratch, "LC_ALL=C"}
	cmd.Stdout = &output
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return killGroup(cmd.Process.Pid) }
	cmd.WaitDelay = waitDelay
	if err := search.recheck(ctx, selected); err != nil {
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
