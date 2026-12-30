package agentclaude

import (
	"context"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/claude"
	"github.com/zoumo/agent-sdk-go/internal/queue"
)

type localProcess struct {
	native  *claude.LocalProcess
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

type releaseWaiter interface {
	WaitRelease(context.Context) error
}

// waitRelease detaches release waiting from the open context: caller
// cancellation or deadline cannot end cleanup before native teardown settles.
func waitRelease(ctx context.Context, process releaseWaiter) error {
	return process.WaitRelease(context.WithoutCancel(ctx))
}

func (p localProcess) WaitRelease(ctx context.Context) error {
	if ctx == nil {
		return queue.ErrNilContext
	}
	select {
	case <-p.session.stream.Done():
		return p.session.releaseErr
	default:
	}
	select {
	case <-p.session.stream.Done():
		return p.session.releaseErr
	case <-ctx.Done():
		return ctx.Err()
	}
}
