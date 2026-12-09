package claude

import (
	"context"
	"errors"

	"github.com/zoumo/agent-sdk-go/internal/queue"
)

var errProcessExitUnconfirmed = errors.New("claude: process wait did not confirm child exit")

// LocalProcess observes the process owned by one native Session.
type LocalProcess struct {
	session *Session
	client  *interaction
}

// ProcessExit is the single process wait result, independent of stream EOF.
type ProcessExit struct {
	Expected bool
	WaitErr  error
}

// LocalProcess is available for Open, not for OpenStreams, even if the latter
// provides a transport Wait callback.
func (s *Session) LocalProcess() (*LocalProcess, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client == nil || s.client.streamMode {
		return nil, false
	}
	return &LocalProcess{session: s, client: s.client}, true
}

// WaitExit observes the owner's original process wait result. Canceling a
// wait does not affect the process or other observers.
func (p *LocalProcess) WaitExit(ctx context.Context) (ProcessExit, error) {
	if err := waitForProcessResult(ctx, p.client.processDone); err != nil {
		return ProcessExit{}, err
	}
	if p.client.processEvidenceErr != nil {
		return ProcessExit{}, p.client.processEvidenceErr
	}
	return ProcessExit{Expected: p.client.processExpected, WaitErr: p.client.processErr}, nil
}

// WaitRelease waits for native teardown and for accepted output to leave the
// native FIFO. It reports cleanup failures separately from the process or
// session termination cause. It does not read the FIFO.
func (p *LocalProcess) WaitRelease(ctx context.Context) error {
	if err := waitForProcessResult(ctx, p.client.cleaned); err != nil {
		return err
	}
	if p.client.cleanupErr != nil {
		return p.client.cleanupErr
	}
	if p.client.processEvidenceErr != nil {
		return p.client.processEvidenceErr
	}
	if err := waitForProcessResult(ctx, p.session.outputDone); err != nil {
		return err
	}
	return p.session.outputErr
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
