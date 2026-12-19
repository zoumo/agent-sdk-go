package agentopencode

import (
	"bufio"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/processenv"
)

// LaunchOptions configures a Core-owned local server. Args precede
// "serve --stdio --port 0". The executable defaults to opencode.
type LaunchOptions struct {
	Executable string
	Args       []string
	Env        processenv.Declaration
	Dir        string
}

type serverProcess struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	exited  chan struct{}
	waitErr error
}

func launch(ctx context.Context, opts LaunchOptions) (*connection, error) {
	for _, arg := range opts.Args {
		flag, _, _ := strings.Cut(arg, "=")
		switch flag {
		case "--hostname", "--port", "--stdio", "--service":
			return nil, &agent.Error{Code: agent.ErrorInvalidArgument, Reason: "reserved_launch_flag"}
		}
	}
	password := rand.Text()
	// The CLI reads OPENCODE_PASSWORD first and falls back to the server alias.
	env, err := opts.Env.WithOverrides("OPENCODE_PASSWORD="+password, "OPENCODE_SERVER_PASSWORD="+password).ResolveForDir(opts.Dir)
	if err != nil {
		return nil, &agent.Error{Code: agent.ErrorInvalidArgument, Reason: "invalid_launch_environment", Cause: err}
	}
	cmd := exec.CommandContext(context.WithoutCancel(ctx), cmp.Or(opts.Executable, "opencode"), opts.Args...)
	cmd.Args = append(cmd.Args, "serve", "--stdio", "--port", "0")
	cmd.Dir = opts.Dir
	cmd.Env, err = env.LaunchEntries()
	if err != nil {
		return nil, &agent.Error{Code: agent.ErrorInvalidArgument, Reason: "invalid_launch_environment", Cause: err}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	startup, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	child, ready, err := startServer(cmd, cancel)
	if err != nil {
		return nil, nativeError("launch_failed", err)
	}
	var address string
	select {
	case address = <-ready:
	case <-startup.Done():
	}
	var conn *connection
	switch {
	case startup.Err() != nil:
		err = startup.Err()
	case address == "":
		err = nativeError("invalid_server_readiness", nil)
	default:
		conn, err = connect(startup, ConnectOptions{URL: address, Password: password}, child)
	}
	if err != nil {
		if startup.Err() == context.Canceled && ctx.Err() == nil {
			err = nativeError("server_exited_during_startup", nil)
		}
		return nil, errors.Join(err, child.stop())
	}
	go func() {
		<-child.exited
		_ = conn.stream.Close()
	}()
	return conn, nil
}

func startServer(cmd *exec.Cmd, cancel context.CancelFunc) (*serverProcess, <-chan string, error) {
	// Own the read end so Wait can detect exit even if a descendant retains stdout.
	out, writer, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	defer writer.Close()
	cmd.Stdout = writer
	in, err := cmd.StdinPipe()
	if err != nil {
		out.Close()
		return nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		out.Close()
		return nil, nil, err
	}
	child := &serverProcess{cmd: cmd, stdin: in, exited: make(chan struct{})}
	ready := make(chan string, 1)
	go func() {
		reader := bufio.NewReader(out)
		line, err := reader.ReadSlice('\n')
		if err == nil {
			ready <- serverAddress(line)
		}
		close(ready)
		_, _ = io.Copy(io.Discard, reader)
	}()
	go func() {
		child.waitErr = cmd.Wait()
		close(child.exited)
		cancel()
		_ = out.Close()
	}()
	return child, ready, nil
}

func serverAddress(line []byte) string {
	var ready struct {
		URL string `json:"url"`
	}
	if json.Unmarshal(line, &ready) != nil {
		return ""
	}
	u, err := url.Parse(ready.URL)
	if err != nil || u.Scheme != "http" || u.User != nil || (u.Path != "" && u.Path != "/") || strings.ContainsAny(ready.URL, "?#%") {
		return ""
	}
	addr, err := netip.ParseAddrPort(u.Host)
	if err != nil || !addr.Addr().IsLoopback() || addr.Port() == 0 {
		return ""
	}
	return ready.URL
}

// Only the startup path or, after handoff, the event reader owns shutdown.
func (p *serverProcess) stop() error {
	_ = p.stdin.Close()
	select {
	case <-p.exited:
		if p.waitErr != nil {
			return nativeError("server_exit_failed", p.waitErr)
		}
		return nil
	case <-time.After(3 * time.Second):
		_ = p.cmd.Process.Kill()
		<-p.exited
		return nativeError("server_shutdown_timeout", context.DeadlineExceeded)
	}
}
