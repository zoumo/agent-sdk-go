package agentpi

import (
	"context"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/pi"
	"github.com/zoumo/agent-sdk-go/internal/queue"
)

type localProcess struct {
	native  *pi.LocalProcess
	session *session
}

func (s *session) LocalProcess() (agent.LocalProcess, bool) {
	process, ok := s.native.LocalProcess()
	if !ok {
		return nil, false
	}
	return localProcess{native: process, session: s}, true
}

func (p localProcess) WaitExit(ctx context.Context) (agent.ProcessExit, error) {
	exit, err := p.native.WaitExit(ctx)
	return agent.ProcessExit{Expected: exit.Expected, WaitErr: exit.WaitErr}, err
}

func (p localProcess) WaitRelease(ctx context.Context) error {
	if ctx == nil {
		return queue.ErrNilContext
	}
	if err := waitReleaseSignal(ctx, p.session.stream.Done()); err != nil {
		return err
	}
	if p.session.usage != nil {
		if err := waitReleaseSignal(ctx, p.session.usage.done); err != nil {
			return err
		}
	}
	return p.session.releaseErr
}

func waitReleaseSignal(ctx context.Context, done <-chan struct{}) error {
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
