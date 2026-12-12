package antigravity

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zoumo/agent-sdk-go/processenv"
)

const shutdownGrace = 2 * time.Second

// ProcessOptions configures one agy acp subprocess. Stderr is discarded when unset.
type ProcessOptions struct {
	ConnectionOptions
	Command                    string
	Args                       []string
	Cwd                        string
	Env                        processenv.Declaration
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
	input   processPipe
	output  processPipe
	timeout time.Duration

	mu           sync.Mutex
	wait         chan struct{}
	exit         ProcessExit
	waitFailure  error
	readLimitErr error
	stopReason   shutdownReason
	shutdownDone chan struct{}
	shutdownErr  error
	graceWaitErr error
}

type shutdownReason uint8

const (
	shutdownNone shutdownReason = iota
	shutdownExplicit
	shutdownFault
)

type processPipe struct {
	file     *os.File
	mu       sync.Mutex
	closed   bool
	closeErr error
}

func (p *processPipe) close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.closed {
		p.closed = true
		p.closeErr = closeStream(p.file)
	}
	return p.closeErr
}

func (p *processPipe) deadline(at time.Time) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	return p.file.SetDeadline(at)
}

// ProcessExit is the result of the sole process wait, independent of ACP EOF.
type ProcessExit struct {
	Expected bool
	WaitErr  error
}

// LocalProcess observes the subprocess owned by one Client.
type LocalProcess struct{ client *Client }

// LocalProcess is available for Start, not Attach or Connect.
func (c *Client) LocalProcess() (*LocalProcess, bool) {
	if c.process == nil {
		return nil, false
	}
	return &LocalProcess{client: c}, true
}

// WaitExit reads the retained exit result without closing the client. A wait
// that failed to obtain an exit status returns an error in place of a result.
func (p *LocalProcess) WaitExit(ctx context.Context) (ProcessExit, error) {
	proc := p.client.process
	if err := waitForResult(ctx, proc.wait); err != nil {
		return ProcessExit{}, err
	}
	return proc.exit, proc.waitFailure
}

// WaitRelease waits for process and connection cleanup and for all queued
// events to be received. It does not consume events.
func (p *LocalProcess) WaitRelease(ctx context.Context) error {
	client := p.client
	if err := waitForResult(ctx, client.done); err != nil {
		return err
	}
	if client.releaseErr != nil {
		return client.releaseErr
	}
	return waitForResult(ctx, client.eventsDrained)
}

func waitForResult(ctx context.Context, done <-chan struct{}) error {
	if ctx == nil {
		return errors.New("antigravity: nil context")
	}
	select {
	case <-done:
		return nil
	default:
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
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
	childInput, input, err := os.Pipe()
	if err != nil {
		return nil, processError("create stdin", err)
	}
	cmd.Stdin = childInput
	output, childOutput, err := os.Pipe()
	if err != nil {
		_ = childInput.Close()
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
	_ = childInput.Close()
	_ = childOutput.Close()
	if err != nil {
		_ = input.Close()
		_ = output.Close()
		return nil, err
	}
	p := &process{
		cmd: cmd, input: processPipe{file: input}, output: processPipe{file: output}, timeout: timeout,
		wait: make(chan struct{}), shutdownDone: make(chan struct{}),
	}
	go p.reap()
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
	args := append(slices.Clone(o.Args), "acp")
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
	cmd := exec.CommandContext(context.WithoutCancel(ctx), command, args...)
	cmd.Dir = o.Cwd
	snapshot, err := o.Env.ResolveForDir(cmd.Dir)
	if err != nil {
		return nil, fmt.Errorf("antigravity: process environment: %w", err)
	}
	cmd.Env, err = snapshot.LaunchEntries()
	if err != nil {
		return nil, fmt.Errorf("antigravity: process environment: %w", err)
	}
	if o.Stderr != nil {
		cmd.Stderr = o.Stderr
	}
	return cmd, nil
}

func validFlagValue(value string) bool {
	return value != "" && !strings.HasPrefix(value, "-") && !strings.ContainsRune(value, 0)
}

func (p *process) reap() {
	waitErr := p.cmd.Wait()
	if waitErr != nil {
		waitErr = processError("wait", waitErr)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cmd.ProcessState != nil {
		p.exit = ProcessExit{Expected: p.stopReason == shutdownExplicit, WaitErr: waitErr}
	} else {
		if waitErr == nil {
			waitErr = processError("wait", errors.New("missing process exit status"))
		}
		p.waitFailure = waitErr
	}
	if err := p.output.deadline(time.Now().Add(p.timeout)); err != nil {
		p.readLimitErr = processError("bound stdout drain", err)
		_ = p.output.close()
	}
	close(p.wait)
}

func (p *process) disconnect(cause error) error {
	var err error
	switch {
	case errors.Is(cause, io.EOF):
		// Unblock pending writes while keeping stdin open for a live child.
		if deadlineErr := p.input.deadline(time.Now()); deadlineErr != nil {
			err = processError("interrupt stdin writes", deadlineErr)
		}
	case !errors.Is(cause, ErrClosed):
		p.beginShutdown(nil)
	}
	return errors.Join(err, p.output.close())
}

func (p *process) beginShutdown(admitClose func() bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopReason != shutdownNone {
		return
	}
	select {
	case <-p.wait:
		return
	default:
	}
	p.stopReason = shutdownFault
	if admitClose != nil && admitClose() {
		p.stopReason = shutdownExplicit
	}
	go p.shutdown()
}

func (p *process) shutdown() {
	defer close(p.shutdownDone)
	_ = p.input.close()
	timer := time.NewTimer(p.timeout)
	defer timer.Stop()
	select {
	case <-p.wait:
		p.graceWaitErr = p.exit.WaitErr
		return
	case <-timer.C:
	}
	if err := p.kill(); err != nil {
		p.shutdownErr = processError("kill", err)
		_ = p.output.close()
		return
	}
	timer.Reset(p.timeout)
	select {
	case <-p.wait:
	case <-timer.C:
		p.shutdownErr = processError("reap after kill", os.ErrDeadlineExceeded)
		_ = p.output.close()
	}
}

func (p *process) kill() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-p.wait:
		return nil
	default:
	}
	if err := killProcess(p.cmd); err != nil {
		if killErr := p.cmd.Process.Kill(); !errors.Is(killErr, os.ErrProcessDone) {
			return killErr
		}
	}
	return nil
}

func (p *process) release() (closeWaitErr, cleanupErr error) {
	select {
	case <-p.wait:
	case <-p.shutdownDone:
	}
	p.mu.Lock()
	stopping := p.stopReason != shutdownNone
	waitFailure, readLimitErr := p.waitFailure, p.readLimitErr
	closeWaitErr = p.exit.WaitErr
	p.mu.Unlock()
	if stopping {
		<-p.shutdownDone
		// Close has historically omitted the exit diagnostic after a timed kill.
		closeWaitErr = p.graceWaitErr
	}
	return closeWaitErr, errors.Join(p.shutdownErr, waitFailure, readLimitErr, p.input.close(), p.output.close())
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
