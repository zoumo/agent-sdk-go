package codex

import (
	"context"
	"sync"

	"github.com/zoumo/agent-sdk-go/internal/queue"
)

// LocalProcess observes the app-server owned by one stdio Client.
type LocalProcess struct {
	mu         sync.Mutex
	exit       ProcessExit
	exitErr    error
	waitDone   chan struct{}
	releaseErr error
	released   chan struct{}
}

// ProcessExit is the result of the owner's only Wait. Expected means explicit
// shutdown was accepted before the owner recorded exit.
type ProcessExit struct {
	Expected bool
	WaitErr  error
}

// LocalProcess returns no handle for remote or caller-owned stream connections.
func (c *Client) LocalProcess() (*LocalProcess, bool) {
	transport, ok := c.transport.(*stdioFrameTransport)
	if !ok {
		return nil, false
	}
	return transport.process, true
}

// WaitExit returns the retained process result or an error if Wait could not
// confirm exit. A result with a nil WaitErr means zero exit status.
func (p *LocalProcess) WaitExit(ctx context.Context) (ProcessExit, error) {
	if err := waitForProcessResult(ctx, p.waitDone); err != nil {
		return ProcessExit{}, err
	}
	if p.exitErr != nil {
		return ProcessExit{}, p.exitErr
	}
	return p.exit, nil
}

// WaitRelease reports connection teardown independently of the process status.
// Accepted Session facts remain available from their existing streams.
func (p *LocalProcess) WaitRelease(ctx context.Context) error {
	if err := waitForProcessResult(ctx, p.released); err != nil {
		return err
	}
	return p.releaseErr
}

func newLocalProcess() *LocalProcess {
	return &LocalProcess{waitDone: make(chan struct{}), released: make(chan struct{})}
}

func (p *LocalProcess) expectExit() {
	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-p.waitDone:
	default:
		p.exit.Expected = true
	}
}

func (p *LocalProcess) recordWait(waitErr, exitErr error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.exit.WaitErr = waitErr
	p.exitErr = exitErr
	close(p.waitDone)
}

func (p *LocalProcess) recordRelease(err error) {
	p.releaseErr = err
	close(p.released)
}

func waitForProcessResult(ctx context.Context, done <-chan struct{}) error {
	if ctx == nil {
		return queue.ErrNilContext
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
