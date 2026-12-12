package agentcodex

import (
	"context"
	"sync"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/corelease"
	"github.com/zoumo/agent-sdk-go/client/codex"
)

type localProcess struct {
	native   *codex.LocalProcess
	listener *listenerProcess

	mu          sync.Mutex
	attachments int
	settled     chan struct{}
	handoffErr  error
}

// LocalProcess returns the Core's shared app-server evidence after a local
// start. The retained evidence remains available after Stop.
func (p *Core) LocalProcess() (agent.LocalProcess, bool) {
	process := p.process.Load()
	if process == nil {
		return nil, false
	}
	return process, true
}

func (p *localProcess) WaitExit(ctx context.Context) (agent.ProcessExit, error) {
	if p.listener != nil {
		if err := corelease.Wait(ctx, p.listener.exited, func() error { return nil }); err != nil {
			return agent.ProcessExit{}, err
		}
		return p.listener.exit, nil
	}
	exit, err := p.native.WaitExit(ctx)
	return agent.ProcessExit{Expected: exit.Expected, WaitErr: exit.WaitErr}, err
}

func (p *localProcess) WaitRelease(ctx context.Context) error {
	if p.listener != nil {
		if err := corelease.Wait(ctx, p.listener.released, func() error { return p.listener.releaseErr }); err != nil {
			return err
		}
	} else if err := p.native.WaitRelease(ctx); err != nil {
		return err
	}
	p.mu.Lock()
	if p.attachments == 0 {
		defer p.mu.Unlock()
		return p.handoffErr
	}
	settled := p.settled
	p.mu.Unlock()

	select {
	case <-settled:
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.handoffErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Register before a native Session can accept output. Native release implies
// clientDone is closed, so WaitRelease cannot miss a late attachment.
func (p *localProcess) beginAttachment(clientDone <-chan struct{}) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-clientDone:
		return false
	default:
	}
	if p.attachments == 0 {
		p.settled = make(chan struct{})
	}
	p.attachments++
	return true
}

func (p *localProcess) finishAttachment(handoffErr error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.handoffErr == nil {
		p.handoffErr = handoffErr
	}
	p.attachments--
	if p.attachments == 0 {
		close(p.settled)
	}
}
