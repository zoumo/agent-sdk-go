package agentcodex

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/codex/internal/listener"
	"github.com/zoumo/agent-sdk-go/client/codex"
	"github.com/zoumo/agent-sdk-go/internal/codexbridge"
)

type listenerProcess struct {
	cmd      *exec.Cmd
	exited   chan struct{}
	released chan struct{}
	expected atomic.Bool
	exit     agent.ProcessExit
	socket   string
	private  string
	alias    string
	file     os.FileInfo
	daemon   func()
	stopping sync.Once
}

func (p *Core) launchListener(ctx context.Context) (*listenerProcess, error) {
	options := p.child
	args, err := codexbridge.LaunchArgs(options.Args, options.Limits)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(context.WithoutCancel(ctx), options.Executable, args...)
	if err := listener.PrepareGroup(cmd); err != nil {
		return nil, err
	}
	cmd.Dir = options.Dir
	env, err := options.Env.ResolveForDir(cmd.Dir)
	if err != nil {
		return nil, err
	}
	cmd.Env, err = env.LaunchEntries()
	if err != nil {
		return nil, err
	}
	child := &listenerProcess{cmd: cmd, exited: make(chan struct{}), released: make(chan struct{})}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch endpoint := p.config.(type) {
	case codex.UnixOptions:
		if len(endpoint.Path) >= listener.SocketPathLimit {
			return nil, errors.New("codex: Unix socket path too long")
		}
		child.socket = endpoint.Path
		if _, statErr := os.Lstat(endpoint.Path); !errors.Is(statErr, os.ErrNotExist) {
			return nil, errors.New("codex: socket path already exists or is inaccessible")
		}
		dir, err := os.MkdirTemp(filepath.Dir(endpoint.Path), ".codex-")
		if err != nil {
			return nil, err
		}
		child.private = filepath.Join(dir, "codex.sock")
		if len(child.private) >= listener.SocketPathLimit {
			tmp, err := os.MkdirTemp("/tmp", ".codex-")
			if err != nil {
				_ = os.Remove(dir)
				return nil, err
			}
			alias := child.private
			child.private = filepath.Join(tmp, "codex.sock")
			if err := os.Symlink(child.private, alias); err != nil {
				_ = os.Remove(dir)
				child.cleanupSocket()
				return nil, err
			}
			child.alias = alias
		}
		cmd.Args = append(cmd.Args, "--listen", "unix://"+child.private)
	case codex.WebSocketOptions:
		cmd.Args = append(cmd.Args, "--listen", endpoint.URL)
		parsed, _ := url.Parse(endpoint.URL)
		probe, listenErr := (&net.ListenConfig{}).Listen(ctx, "tcp", parsed.Host)
		if listenErr != nil {
			return nil, listenErr
		}
		if err := probe.Close(); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		child.cleanupSocket()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		child.cleanupSocket()
		return nil, err
	}
	go func() {
		waitErr := cmd.Wait()
		child.exit = agent.ProcessExit{Expected: child.expected.Load(), WaitErr: waitErr}
		close(child.exited)
	}()
	return child, nil
}

func (child *listenerProcess) publishSocket() error {
	info, err := os.Lstat(child.private)
	if err != nil {
		return err
	}
	if info.Mode()&(os.ModeSocket|os.ModeSymlink) == 0 {
		return errors.New("codex: listener path is not a socket")
	}
	source := child.private
	if child.alias != "" {
		source = child.alias
		info, err = os.Lstat(source)
		if err != nil {
			return err
		}
	}
	if err := listener.Publish(source, child.socket); err != nil {
		return err
	}
	child.file = info
	return nil
}

func (child *listenerProcess) cleanupSocket() {
	if child.private == "" {
		return
	}
	if child.file != nil {
		if info, err := os.Lstat(child.socket); err == nil && os.SameFile(info, child.file) {
			_ = os.Remove(child.socket)
		}
	}
	if child.daemon != nil {
		child.daemon()
	}
	if child.alias != "" {
		_ = os.Remove(child.alias)
		_ = os.Remove(filepath.Dir(child.alias))
	}
	_ = os.Remove(child.private)
	_ = os.Remove(filepath.Dir(child.private))
}

func (child *listenerProcess) stop() {
	child.stopping.Do(func() {
		listener.KillGroup(child.cmd.Process.Pid)
		<-child.exited
		child.cleanupSocket()
		close(child.released)
	})
}

func (child *listenerProcess) dial(ctx context.Context, network, address string, initial bool) (net.Conn, error) {
	if initial && child.private != "" {
		address = child.private
	}
	for {
		select {
		case <-child.exited:
			return nil, errListenerExited
		default:
		}
		conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
		if err == nil {
			if !listener.OwnsSocket(ctx, child.cmd.Process.Pid, conn) {
				_ = conn.Close()
				return nil, errors.New("codex: listener belongs to another process")
			}
			return conn, nil
		}
		if !initial {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-child.exited:
			return nil, errListenerExited
		case <-time.After(20 * time.Millisecond):
		}
	}
}

var errListenerExited = errors.New("codex: listener process exited")

func (p *Core) connectListener(ctx context.Context) (*codex.Client, error) {
	owner := p.process.Load()
	initial := owner == nil
	if initial {
		child, err := p.launchListener(ctx)
		if err != nil {
			return nil, err
		}
		owner = &localProcess{listener: child}
	}
	child := owner.listener
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-child.exited:
			cancel()
		case <-ctx.Done():
		}
	}()
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		return child.dial(ctx, network, address, initial)
	}
	client, err := p.connect(context.WithValue(ctx, codexbridge.DialKey{}, codexbridge.Dial(dial)))
	if initial && child.private != "" {
		child.daemon = listener.DaemonCleanup(child.private)
		if err == nil {
			err = child.publishSocket()
		}
	}
	select {
	case <-child.exited:
		err = errListenerExited
	default:
	}
	if err != nil {
		if client != nil {
			_ = client.Close()
		}
		if initial {
			child.stop()
		}
		return nil, err
	}
	if initial {
		p.process.Store(owner)
		go func() {
			if p.leases.Wait(context.WithoutCancel(ctx)) == nil {
				child.expected.Store(true)
			}
			child.stop()
		}()
	}
	go func() {
		select {
		case <-child.exited:
			_ = client.Close()
		case <-client.Done():
		}
	}()
	return client, nil
}
