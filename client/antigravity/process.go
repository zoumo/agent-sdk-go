package antigravity

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/zoumo/agent-sdk-go/processenv"
)

const shutdownGrace = 2 * time.Second

// ProcessOptions configures one agy acp subprocess. Stderr is discarded when unset.
type ProcessOptions struct {
	ConnectionOptions
	Command string
	Cwd     string
	// Env contains KEY=value entries that overlay the inherited environment.
	Env []string
	// ReplaceEnv uses only Env as the child environment, even when Env is nil.
	ReplaceEnv bool
	// Environment applies declarations after Env.
	Environment                processenv.Declaration
	Sandbox                    bool
	DangerouslySkipPermissions bool
	AddDirs                    []string
	GeminiDir                  string
	DisableTelemetry           bool
	LogFile                    string
	Stderr                     *os.File
	ShutdownTimeout            time.Duration
}

type process struct {
	cmd     *exec.Cmd
	input   io.WriteCloser
	output  *os.File
	wait    chan struct{}
	waitErr error
	timeout time.Duration

	inputOnce    sync.Once
	outputOnce   sync.Once
	shutdownOnce sync.Once
	shutdownErr  error
}

// Start launches one local agy acp process. The context bounds startup.
// Close owns the process lifetime after Start returns.
func Start(ctx context.Context, options ProcessOptions) (*Client, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	limits, err := options.Limits.defaults()
	if err != nil {
		return nil, err
	}
	cmd, err := options.command(ctx)
	if err != nil {
		return nil, err
	}
	timeout := options.ShutdownTimeout
	if timeout < 0 {
		return nil, errors.New("antigravity: invalid shutdown timeout")
	}
	if timeout == 0 {
		timeout = shutdownGrace
	}
	prepareProcess(cmd)
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, processError("create stdin", err)
	}
	output, childOutput, err := os.Pipe()
	if err != nil {
		_ = input.Close()
		return nil, processError("create stdout", err)
	}
	cmd.Stdout = childOutput
	err = ctx.Err()
	if err == nil {
		err = cmd.Start()
		if err != nil {
			err = processError("start", err)
		}
	}
	_ = childOutput.Close()
	if err != nil {
		_ = input.Close()
		_ = output.Close()
		return nil, err
	}
	p := &process{cmd: cmd, input: input, output: output, wait: make(chan struct{}), timeout: timeout}
	go func() {
		p.waitErr = cmd.Wait()
		close(p.wait)
	}()
	c := attach(input, output, limits, options.ConnectionOptions, p) //nolint:contextcheck // Transport loop runs for the client lifetime, not Start ctx.
	if err := ctx.Err(); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

func (o ProcessOptions) command(ctx context.Context) (*exec.Cmd, error) {
	command := o.Command
	if command == "" {
		command = "agy"
	}
	args := []string{"acp"}
	if o.Sandbox {
		args = append(args, "--sandbox")
	}
	if o.DangerouslySkipPermissions {
		args = append(args, "--dangerously-skip-permissions")
	}
	if o.DisableTelemetry {
		args = append(args, "--disable-telemetry")
	}
	for _, dir := range o.AddDirs {
		if !validFlagValue(dir) {
			return nil, errors.New("antigravity: invalid add-dir")
		}
		args = append(args, "--add-dir", dir)
	}
	if o.GeminiDir != "" {
		if !validFlagValue(o.GeminiDir) {
			return nil, errors.New("antigravity: invalid gemini-dir")
		}
		args = append(args, "--gemini-dir", o.GeminiDir)
	}
	if o.LogFile != "" {
		if !validFlagValue(o.LogFile) {
			return nil, errors.New("antigravity: invalid log-file")
		}
		args = append(args, "--log-file", o.LogFile)
	}
	for _, entry := range o.Env {
		key, _, ok := strings.Cut(entry, "=")
		if !ok || key == "" || strings.ContainsRune(entry, 0) {
			return nil, errors.New("antigravity: invalid process environment entry")
		}
	}
	cmd := exec.CommandContext(context.WithoutCancel(ctx), command, args...)
	cmd.Dir = o.Cwd
	if o.ReplaceEnv {
		cmd.Env = append([]string{}, o.Env...)
	} else {
		cmd.Env = append(cmd.Environ(), o.Env...)
	}
	if !o.Environment.Empty() {
		snapshot, err := o.Environment.Resolve(cmd.Env)
		if err != nil {
			return nil, fmt.Errorf("antigravity: process environment: %w", err)
		}
		cmd.Env = snapshot.Entries()
	}
	if o.Stderr != nil {
		cmd.Stderr = o.Stderr
	}
	return cmd, nil
}

func validFlagValue(value string) bool {
	return value != "" && !strings.HasPrefix(value, "-") && !strings.ContainsRune(value, 0)
}

func (p *process) closePipes() error {
	p.inputOnce.Do(func() { _ = p.input.Close() })
	p.outputOnce.Do(func() { _ = p.output.Close() })
	return nil
}

func (p *process) shutdown() error {
	p.shutdownOnce.Do(func() {
		p.inputOnce.Do(func() { _ = p.input.Close() })
		timer := time.NewTimer(p.timeout)
		defer timer.Stop()
		select {
		case <-p.wait:
			if p.waitErr != nil {
				p.shutdownErr = processError("wait", p.waitErr)
			}
		case <-timer.C:
			err := killProcess(p.cmd)
			if err != nil && !errors.Is(err, os.ErrProcessDone) {
				// Reap even if group termination is unavailable.
				if killErr := p.cmd.Process.Kill(); killErr != nil && !errors.Is(killErr, os.ErrProcessDone) {
					p.shutdownErr = processError("kill", killErr)
				}
			}
			<-p.wait
		}
		_ = p.closePipes()
	})
	return p.shutdownErr
}

func processError(operation string, err error) error {
	// PathError and exec.Error include executable paths. Never format them,
	// argument values, or the child environment in startup errors.
	if pathErr, ok := errors.AsType[*os.PathError](err); ok {
		err = pathErr.Err
	}
	if execErr, ok := errors.AsType[*exec.Error](err); ok {
		err = execErr.Err
	}
	return fmt.Errorf("%w: %s: %w", ErrProcess, operation, err)
}
