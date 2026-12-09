package pi

import (
	"context"
	"errors"
	"os"

	"github.com/zoumo/agent-sdk-go/internal/queue"
)

// ErrOutputAbandoned means CloseAndDiscard discarded accepted native output.
var ErrOutputAbandoned = errors.New("pi: accepted output was abandoned")

var errProcessExitUnconfirmed = errors.New("pi: process exit could not be confirmed")

// LocalProcess observes the process owned by one native Session.
type LocalProcess struct{ session *Session }

// ProcessExit is the owner's process wait result, independent of stream EOF.
type ProcessExit struct {
	Expected bool
	WaitErr  error
}

// LocalProcess is available for Open, not for Attach.
func (s *Session) LocalProcess() (*LocalProcess, bool) {
	if s.process == nil {
		return nil, false
	}
	return &LocalProcess{session: s}, true
}

// WaitExit observes the original process wait result. Canceling the wait does
// not affect the process or other observers.
func (p *LocalProcess) WaitExit(ctx context.Context) (ProcessExit, error) {
	if err := waitProcessSignal(ctx, p.session.process.exited); err != nil {
		return ProcessExit{}, err
	}
	if err := p.session.process.evidenceErr; err != nil {
		return ProcessExit{}, err
	}
	return p.session.process.exit, nil
}

// WaitRelease waits for owned resource cleanup and settlement of accepted
// native output. It does not read the event stream.
func (p *LocalProcess) WaitRelease(ctx context.Context) error {
	if err := waitProcessSignal(ctx, p.session.outputDone); err != nil {
		return err
	}
	return p.session.releaseErr
}

func (s *Session) settleOutputLocked() {
	if s.process == nil || s.outputSettled {
		return
	}
	select {
	case <-s.done:
	default:
		return
	}
	if s.events.Stats().Items == 0 {
		s.outputSettled = true
		close(s.outputDone)
	}
}

func waitProcessSignal(ctx context.Context, done <-chan struct{}) error {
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

func closeError(err error) error {
	if errors.Is(err, os.ErrClosed) {
		return nil
	}
	return err
}
