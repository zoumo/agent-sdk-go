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
	cmd         *exec.Cmd
	exited      chan struct{}
	released    chan struct{}
	expected    atomic.Bool
	exit        agent.ProcessExit
	releaseErr  error
	socket      string
	private     string
	alias       string
	file        os.FileInfo
	privateFile os.FileInfo
	daemon      func() error
	stopping    sync.Once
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
				return nil, errors.Join(err, os.Remove(dir))
			}
			alias := child.private
			child.private = filepath.Join(tmp, "codex.sock")
			if err := os.Symlink(child.private, alias); err != nil {
				return nil, errors.Join(err, os.Remove(dir), child.cleanupSocket())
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
		return nil, errors.Join(err, child.cleanupSocket())
	}
	if err := cmd.Start(); err != nil {
		return nil, errors.Join(err, child.cleanupSocket())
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
	child.privateFile = info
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

func removeListenerPath(path string, owned os.FileInfo) error {
	if owned != nil {
		current, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !os.SameFile(owned, current) {
			return nil
		}
	}
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (child *listenerProcess) cleanupSocket() error {
	if child.private == "" {
		return nil
	}
	var err error
	if child.file != nil {
		err = removeListenerPath(child.socket, child.file)
	}
	if child.daemon != nil {
		err = errors.Join(err, child.daemon())
	}
	if child.alias != "" {
		err = errors.Join(err, removeListenerPath(child.alias, child.file), removeListenerPath(filepath.Dir(child.alias), nil))
	}
	return errors.Join(err, removeListenerPath(child.private, child.privateFile), removeListenerPath(filepath.Dir(child.private), nil))
}

func (child *listenerProcess) stop() error {
	child.stopping.Do(func() {
		listener.KillGroup(child.cmd.Process.Pid)
		<-child.exited
		child.releaseErr = child.cleanupSocket()
		close(child.released)
	})
	return child.releaseErr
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
			err = errors.Join(err, child.stop())
		}
		return nil, err
	}
	if initial {
		p.process.Store(owner)
		go func() {
			if p.leases.Wait(context.WithoutCancel(ctx)) != nil {
				_ = child.stop()
			}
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
