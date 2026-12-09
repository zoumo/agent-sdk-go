package agentcodex

import (
	"context"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/codex"
)

type localProcess struct {
	native *codex.LocalProcess
}

// LocalProcess returns the Core's shared app-server evidence after a local
// start. The retained evidence remains available after Stop.
func (p *Core) LocalProcess() (agent.LocalProcess, bool) {
	process := p.process.Load()
	if process == nil {
		return nil, false
	}
	return localProcess{native: process}, true
}

func (p localProcess) WaitExit(ctx context.Context) (agent.ProcessExit, error) {
	exit, err := p.native.WaitExit(ctx)
	return agent.ProcessExit{Expected: exit.Expected, WaitErr: exit.WaitErr}, err
}

func (p localProcess) WaitRelease(ctx context.Context) error {
	return p.native.WaitRelease(ctx)
}
