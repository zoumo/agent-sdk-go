package agentcodex

import (
	"context"

	"github.com/zoumo/agent-sdk-go/client/codex"
	"github.com/zoumo/agent-sdk-go/internal/codexbridge"
)

func init() {
	codexbridge.NewCore = func(config Config, open func(context.Context, codex.StdioOptions) (*codex.Client, error)) *Core {
		core := New(config)
		options := core.config.(codex.StdioOptions)
		core.dial = func(ctx context.Context) (*codex.Client, error) { return open(ctx, options) }
		return core
	}
}
