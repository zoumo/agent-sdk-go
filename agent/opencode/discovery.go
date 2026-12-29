package agentopencode

import (
	"context"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/discovery"
)

// Discover locates OpenCode on PATH without starting its server.
func Discover(ctx context.Context, opts agent.DiscoverOptions) (agent.Installation, error) {
	return discovery.Probe{
		Command: "opencode",
		ParseVersion: func(output string) (string, error) {
			return discovery.StableVersion(output, "", nil)
		},
	}.Discover(ctx, opts)
}
