package agentpi

import (
	"context"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/discovery"
)

var minimumDiscoveryVersion = discovery.MinimumVersion("1.10.0")

// Discover locates Pi on PATH without starting its RPC mode.
func Discover(ctx context.Context, opts agent.DiscoverOptions) (agent.Installation, error) {
	return discovery.Probe{
		Command: "pi",
		ParseVersion: func(output string) (string, error) {
			return discovery.StableVersion(output, "", minimumDiscoveryVersion)
		},
	}.Discover(ctx, opts)
}
