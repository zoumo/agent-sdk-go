package agentcodex

import (
	"context"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/discovery"
)

var minimumDiscoveryVersion = discovery.MinimumVersion("0.179.0")

// Discover locates Codex on PATH without starting an app-server.
func Discover(ctx context.Context, opts agent.DiscoverOptions) (agent.Installation, error) {
	return discovery.Probe{
		Command: "codex",
		ParseVersion: func(output string) (string, error) {
			return discovery.StableVersion(output, "codex-cli ", minimumDiscoveryVersion)
		},
	}.Discover(ctx, opts)
}
