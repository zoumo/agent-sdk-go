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
	exited     chan struct{}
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

// WaitExit returns the retained process result. A nil WaitErr means zero exit
// status, regardless of whether shutdown was expected.
func (p *LocalProcess) WaitExit(ctx context.Context) (ProcessExit, error) {
	if err := waitForProcessResult(ctx, p.exited); err != nil {
		return ProcessExit{}, err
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
	return &LocalProcess{exited: make(chan struct{}), released: make(chan struct{})}
}

func (p *LocalProcess) expectExit() {
	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-p.exited:
	default:
		p.exit.Expected = true
	}
}

func (p *LocalProcess) recordExit(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.exit.WaitErr = err
	close(p.exited)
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
