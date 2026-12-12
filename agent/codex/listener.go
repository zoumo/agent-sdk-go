package agentcodex

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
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
	file     os.FileInfo
	mu       sync.Mutex
	stopping sync.Once
}

func (p *Core) launchListener(ctx context.Context) (*listenerProcess, error) {
	options := p.child
	args, err := codexbridge.LaunchArgs(options.Args, options.Limits)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(context.WithoutCancel(ctx), options.Executable, args...)
	if err := prepareGroup(cmd); err != nil {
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
	switch endpoint := p.config.(type) {
	case codex.UnixOptions:
		child.socket = endpoint.Path
		if _, statErr := os.Lstat(endpoint.Path); !errors.Is(statErr, os.ErrNotExist) {
			return nil, errors.New("codex: socket path already exists or is inaccessible")
		}
	case codex.WebSocketOptions:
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
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go func() {
		waitErr := cmd.Wait()
		child.exit = agent.ProcessExit{Expected: child.expected.Load(), WaitErr: waitErr}
		close(child.exited)
	}()
	return child, nil
}

func (child *listenerProcess) stop() {
	child.stopping.Do(func() {
		killGroup(child.cmd.Process.Pid)
		<-child.exited
		child.mu.Lock()
		defer child.mu.Unlock()
		if child.file != nil {
			if info, err := os.Lstat(child.socket); err == nil && os.SameFile(info, child.file) {
				_ = os.Remove(child.socket)
			}
		}
		close(child.released)
	})
}

func (child *listenerProcess) dial(ctx context.Context, network, address string) (net.Conn, error) {
	for {
		select {
		case <-child.exited:
			return nil, errListenerExited
		default:
		}
		conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
		if err == nil {
			var file os.FileInfo
			if child.socket != "" {
				file, _ = os.Lstat(child.socket)
			}
			if !ownsSocket(ctx, child.cmd.Process.Pid, conn) {
				_ = conn.Close()
				return nil, errors.New("codex: listener belongs to another process")
			}
			if file != nil && file.Mode()&os.ModeSocket != 0 {
				child.mu.Lock()
				child.file = file
				child.mu.Unlock()
			}
			return conn, nil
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
	client, err := p.connect(context.WithValue(ctx, codexbridge.DialKey{}, codexbridge.Dial(child.dial)))
	select {
	case <-child.exited:
		if client != nil {
			_ = client.Close()
		}
		err = errListenerExited
	default:
	}
	if err != nil {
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
