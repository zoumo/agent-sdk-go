package antigravity

import (
	"context"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/internal/queue"
)

type localProcess struct{ session *session }

func (s *session) LocalProcess() (agent.LocalProcess, bool) {
	if s.process == nil {
		return nil, false
	}
	return localProcess{session: s}, true
}

func (p localProcess) WaitExit(ctx context.Context) (agent.ProcessExit, error) {
	exit, err := p.session.process.WaitExit(ctx)
	return agent.ProcessExit{Expected: exit.Expected, WaitErr: exit.WaitErr}, err
}

func (p localProcess) WaitRelease(ctx context.Context) error {
	if ctx == nil {
		return queue.ErrNilContext
	}
	s := p.session
	if err := waitForSessionResult(ctx, s.stream.Done()); err != nil {
		return err
	}
	if s.deliveryErr != nil {
		return s.deliveryErr
	}
	if err := s.process.WaitRelease(ctx); err != nil {
		return err
	}
	return waitForSessionResult(ctx, s.Done())
}

func waitForSessionResult(ctx context.Context, done <-chan struct{}) error {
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
