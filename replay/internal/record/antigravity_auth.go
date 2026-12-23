package record

import (
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/corpus"
	"github.com/zoumo/agent-sdk-go/replay/internal/lifecycle"
)

type antigravityTerminalOpener func() (io.ReadWriteCloser, error)

func openAntigravityLoginTerminal() (io.ReadWriteCloser, error) {
	return os.OpenFile("/dev/tty", os.O_RDWR, 0)
}

func antigravityOfficialLoginEnvironment(values map[string]string) map[string]string {
	filtered := maps.Clone(values)
	delete(filtered, "GEMINI_API_KEY")
	delete(filtered, "GOOGLE_GEMINI_BASE_URL")
	return filtered
}

// prepareAntigravityAuthentication runs only before an official capture. The
// login is an interactive native CLI process outside the captured protocol.
func prepareAntigravityAuthentication(ctx context.Context, plan tool.Object, execution lifecycle.Execution, receiptRoot, connection string, allowLogin bool, openTerminal antigravityTerminalOpener, validateBridge func() error) error {
	if err := corpus.ValidateAntigravityAuthMode(plan); err != nil {
		return err
	}
	if !corpus.AntigravityOfficialLogin(plan) {
		return nil
	}
	cli := tool.Str(plan["cli"])
	environment := antigravityOfficialLoginEnvironment(execution.RuntimeEnv)
	status := func() (int, error) {
		if err := validateBridge(); err != nil {
			return 0, err
		}
		return antigravityLoginStatus(ctx, cli, environment, execution.Workspace)
	}
	if _, err := os.Stat(filepath.Join(receiptRoot, corpus.AntigravityAuthenticationFile)); err == nil {
		if err := corpus.ValidateAntigravityAuthentication(receiptRoot, plan); err != nil {
			return err
		}
		confirmed, err := status()
		if err != nil {
			return err
		}
		if confirmed != 0 {
			return errors.New("official-login became unavailable after its prepared authentication")
		}
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	if !allowLogin || connection != "main" {
		return errors.New("official-login capture requires its prepared main authentication receipt")
	}

	initial, err := status()
	if err != nil {
		return err
	}
	receipt := tool.Object{
		"schemaVersion":   1,
		"authMode":        corpus.AntigravityAuthOfficialLogin,
		"model":           plan["model"],
		"nativeSHA256":    plan["cliSHA256"],
		"initialStatus":   initial,
		"loginInvoked":    initial == 1,
		"confirmedStatus": 0,
	}
	if initial == 1 {
		if openTerminal == nil {
			return errors.New("official-login interactive terminal is unavailable")
		}
		terminal, err := openTerminal()
		if err != nil {
			return errors.New("official-login interactive terminal is unavailable")
		}
		if err := validateBridge(); err != nil {
			return errors.Join(err, terminal.Close())
		}
		process, err := antigravityInteractiveLogin(ctx, cli, environment, execution.Workspace, terminal)
		closeErr := terminal.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return errors.New("official-login interactive terminal did not close")
		}
		receipt["loginProcess"] = process
	}
	confirmed, err := status()
	if err != nil {
		return err
	}
	if confirmed != 0 {
		return errors.New("official-login did not become available after authentication")
	}
	if err := tool.WriteJSON(filepath.Join(receiptRoot, corpus.AntigravityAuthenticationFile), receipt); err != nil {
		return err
	}
	return corpus.ValidateAntigravityAuthentication(receiptRoot, plan)
}

func antigravityLoginStatus(ctx context.Context, cli string, isolatedEnv map[string]string, cwd string) (int, error) {
	cmd := exec.CommandContext(context.WithoutCancel(ctx), cli, "login", "--status")
	cmd.Dir = cwd
	cmd.Env = environment(isolatedEnv)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	code, err := waitAuthenticationProcess(ctx, cmd)
	if err != nil {
		return 0, err
	}
	if code != 0 && code != 1 {
		return 0, errors.New("official-login status returned an unsupported exit code")
	}
	return code, nil
}

func antigravityInteractiveLogin(ctx context.Context, cli string, isolatedEnv map[string]string, cwd string, terminal io.ReadWriteCloser) (tool.Object, error) {
	cmd := exec.CommandContext(context.WithoutCancel(ctx), cli, corpus.AntigravityLoginArgs()...)
	cmd.Dir = cwd
	cmd.Env = environment(isolatedEnv)
	cmd.Stdin = terminal
	cmd.Stdout = terminal
	cmd.Stderr = terminal
	code, err := waitInteractiveAuthenticationProcess(ctx, cmd)
	if err != nil {
		return nil, err
	}
	if code != 0 {
		return nil, errors.New("official interactive login did not exit successfully")
	}
	return tool.Object{
		"started":         true,
		"reaped":          true,
		"cleanupComplete": true,
		"exitCode":        code,
		"args":            corpus.AntigravityLoginArgs(),
	}, nil
}

func waitInteractiveAuthenticationProcess(ctx context.Context, cmd *exec.Cmd) (int, error) {
	// The login CLI reads /dev/tty directly. Keep it in the caller's foreground
	// process group so the terminal does not stop it with SIGTTIN. Cancellation
	// signals only the direct child; signaling its inherited group would also
	// signal the replay process and its caller's foreground job.
	cmd.SysProcAttr = nil
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	type processResult struct{ err error }
	done := make(chan processResult, 1)
	go func() { done <- processResult{err: cmd.Wait()} }()
	select {
	case result := <-done:
		err := result.err
		if err == nil {
			return 0, nil
		}
		if exit, ok := onlyProcessExit(err); ok {
			return exit.ExitCode(), nil
		}
		return 0, errors.New("official native authentication process did not settle")
	case <-ctx.Done():
		_ = cmd.Process.Signal(os.Interrupt)
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
		return 0, ctx.Err()
	}
}

func waitAuthenticationProcess(ctx context.Context, cmd *exec.Cmd) (int, error) {
	err := tool.WaitDriver(ctx, cmd)
	if err == nil {
		return 0, nil
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	if exit, ok := onlyProcessExit(err); ok {
		return exit.ExitCode(), nil
	}
	return 0, errors.New("official native authentication process did not settle")
}

func onlyProcessExit(err error) (*exec.ExitError, bool) {
	var selected *exec.ExitError
	pending := []error{err}
	for len(pending) != 0 {
		current := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		//nolint:errorlint // Cleanup failures join the exit error and must stay distinguishable.
		switch value := current.(type) {
		case *exec.ExitError:
			if selected != nil {
				//nolint:nilerr // Two exits are not one uniquely attributable process failure.
				return nil, false
			}
			selected = value
		case interface{ Unwrap() []error }:
			pending = append(pending, value.Unwrap()...)
		default:
			//nolint:nilerr // The false result means the error also contains non-exit evidence.
			return nil, false
		}
	}
	return selected, selected != nil
}
