package pi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zoumo/agent-sdk-go/processenv"
)

// Options configure a native Pi process. Args precede the RPC arguments (for
// launchers such as node). ExtraArgs are resource controls; options that can
// start work or select a session or another protocol are excluded.
type Options struct {
	Command                string
	Args                   []string
	Cwd                    string
	Env                    processenv.Declaration
	SessionDir             string
	SessionFile            string // an existing file, used with ResumeID
	ResumeID               string
	Provider               string
	Model                  string
	ThinkingLevel          string
	AdditionalSystemPrompt string // literal text
	NoTools                bool
	NoExtensions           bool
	ExtensionPaths         []string // explicit -e paths or builtin:<name>
	ExtraArgs              []string
	// Stderr receives diagnostics. A nil writer discards them. A blocked
	// call to a custom writer can outlive the session.
	Stderr io.Writer
}

const shutdownGrace = 2 * time.Second

type process struct {
	cmd         *exec.Cmd
	promptFile  string
	stderr      *stderrForwarder
	exited      chan struct{}
	exit        ProcessExit
	evidenceErr error
}

func (p *process) forceShutdown() {
	_ = p.cmd.Process.Kill()
	p.stopStderr()
}

func (p *process) removePrompt() error {
	if p.promptFile == "" {
		return nil
	}
	return os.Remove(p.promptFile)
}

func (p *process) stopStderr() {
	if p.stderr != nil {
		p.stderr.finish(nil)
	}
}

func (p *process) waitStderr() error {
	if p.stderr == nil {
		return nil
	}
	<-p.stderr.done
	return p.stderr.err
}

type stderrForwarder struct {
	source *os.File
	done   chan struct{}
	once   sync.Once
	err    error
}

func (f *stderrForwarder) forward(dst io.Writer) {
	_, err := io.Copy(dst, f.source)
	f.finish(err)
}

// Shutdown can close the pipe and release the session while a caller's Write
// is still running. Only the caller can unblock that Write.
func (f *stderrForwarder) finish(err error) {
	f.once.Do(func() {
		f.err = errors.Join(err, closeError(f.source.Close()))
		close(f.done)
	})
}

// Open starts one local Pi RPC process. Its lifetime belongs to Session;
// cancellation of ctx after the initial handshake does not stop it.
func Open(ctx context.Context, options Options) (*Session, error) {
	return open(ctx, options, false)
}

func open(ctx context.Context, options Options, modelProbe bool) (*Session, error) {
	if ctx == nil {
		return nil, errors.New("pi: nil context")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cwd, err := filepath.Abs(options.Cwd)
	if err != nil {
		return nil, err
	}
	options.Cwd = cwd
	env, err := options.environment()
	if err != nil {
		return nil, err
	}
	launchEnv, err := env.LaunchEntries()
	if err != nil {
		return nil, fmt.Errorf("pi: process environment: %w", err)
	}
	if _, err := env.home(); err != nil {
		return nil, err
	}
	args, err := options.arguments(env)
	if err != nil {
		return nil, err
	}
	if modelProbe {
		args = append(args, "--no-session")
	}
	command := options.Command
	if command == "" {
		command = "pi"
	}
	command, err = env.executable(command)
	if err != nil {
		return nil, err
	}
	var promptFile string
	if options.AdditionalSystemPrompt != "" {
		f, err := os.CreateTemp("", "pi-system-prompt-*")
		if err != nil {
			return nil, err
		}
		promptFile = f.Name()
		defer func() {
			if promptFile != "" {
				_ = os.Remove(promptFile)
			}
		}()
		_, writeErr := f.WriteString(options.AdditionalSystemPrompt)
		if err := errors.Join(writeErr, f.Close()); err != nil {
			return nil, err
		}
		args = append(args, "--append-system-prompt", f.Name())
	}
	// The caller's context bounds the handshake. Session.Close owns process shutdown.
	cmd := exec.CommandContext(context.WithoutCancel(ctx), command, args...)
	cmd.Dir = cwd
	cmd.Env = launchEnv
	cmd.Stderr = options.Stderr
	// The session owns the read end so Wait can reap Pi without cutting off
	// buffered records. Descendants may still hold the write end after Pi exits.
	output, childOutput, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd.Stdout = childOutput
	proc := &process{cmd: cmd, promptFile: promptFile, exited: make(chan struct{})}
	var childStderr *os.File
	if _, direct := options.Stderr.(*os.File); options.Stderr != nil && !direct {
		// A file lets Wait reap Pi without waiting on code in the caller's writer.
		var stderr *os.File
		stderr, childStderr, err = os.Pipe()
		if err != nil {
			_ = output.Close()
			_ = childOutput.Close()
			return nil, err
		}
		cmd.Stderr = childStderr
		proc.stderr = &stderrForwarder{source: stderr, done: make(chan struct{})}
	}

	var input io.WriteCloser
	if err = ctx.Err(); err == nil {
		input, err = cmd.StdinPipe()
	}
	if err == nil {
		err = cmd.Start()
	}
	_ = childOutput.Close()
	if childStderr != nil {
		_ = childStderr.Close()
	}
	if err != nil {
		if input != nil {
			_ = input.Close()
		}
		_ = output.Close()
		proc.stopStderr()
		return nil, err
	}
	if proc.stderr != nil {
		go proc.stderr.forward(options.Stderr)
	}
	promptFile = "" // the process owns the prompt source through resource reloads
	if modelProbe {
		return startRPC(ctx, input, output, proc), nil
	}
	return attach(ctx, input, output, options.ResumeID, proc)
}

func (o Options) arguments(env environment) ([]string, error) {
	args := append(slices.Clone(o.Args), "--mode", "rpc")
	for _, arg := range o.ExtraArgs {
		switch arg {
		case "--offline", "--no-mcp", "--no-skills", "--no-context-files", "--no-themes", "--no-prompt-templates", "--no-approve", "--no-builtin-tools":
			args = append(args, arg)
		default:
			return nil, fmt.Errorf("pi: unsupported extra argument %q", arg)
		}
	}
	for _, kv := range []struct{ flag, value string }{{"--session-dir", o.SessionDir}, {"--provider", o.Provider}, {"--model", o.Model}, {"--thinking", o.ThinkingLevel}} {
		if kv.value != "" {
			args = append(args, kv.flag, kv.value)
		}
	}
	if o.NoExtensions {
		args = append(args, "--no-extensions")
	}
	for _, path := range o.ExtensionPaths {
		if path == "" || strings.ContainsRune(path, 0) {
			return nil, errors.New("pi: invalid extension path")
		}
		args = append(args, "-e", path)
	}
	if o.NoTools {
		args = append(args, "--no-tools")
	}
	if o.ResumeID != "" {
		file, err := o.resumeFile(env)
		if err != nil {
			return nil, err
		}
		args = append(args, "--session", file)
	} else if o.SessionFile != "" {
		return nil, errors.New("pi: SessionFile requires an exact ResumeID")
	}
	return args, nil
}
