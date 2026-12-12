package codexstream

import (
	"context"

	"github.com/zoumo/agent-sdk-go/agent/codex"
	"github.com/zoumo/agent-sdk-go/client/codex"
	"github.com/zoumo/agent-sdk-go/client/codex/types"
	"github.com/zoumo/agent-sdk-go/internal/codexbridge"
	"github.com/zoumo/agent-sdk-go/processenv"
)

type Transport = codexbridge.Transport

type Options struct {
	Args       []string
	Env        []string
	Dir        string
	Initialize types.InitializeParams
	Limits     codex.Limits
}

var (
	openClient = codexbridge.NewClient.(func(context.Context, codex.StdioOptions, Transport) (*codex.Client, error))
	newCore    = codexbridge.NewCore.(func(agentcodex.Config, func(context.Context, codex.StdioOptions) (*codex.Client, error)) *agentcodex.Core)
)

func NewClient(ctx context.Context, options Options, transport Transport) (*codex.Client, error) {
	return openClient(ctx, codex.StdioOptions{
		Args: options.Args, Env: processenv.Complete(options.Env), Dir: options.Dir,
		Initialize: options.Initialize, Limits: options.Limits,
	}, transport)
}

func NewCore(config agentcodex.Config, transport Transport, started func(*codex.Client)) *agentcodex.Core {
	if config.Connection == nil {
		config.Connection = codex.StdioOptions{}
	}
	return newCore(config, func(ctx context.Context, options codex.StdioOptions) (*codex.Client, error) {
		client, err := openClient(ctx, options, transport)
		if err == nil && started != nil {
			started(client)
		}
		return client, err
	})
}
