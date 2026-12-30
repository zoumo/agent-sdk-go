package antigravity

import (
	"context"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/discovery"
)

var minimumDiscoveryVersion = discovery.MinimumVersion("1.6.1")

// Discover locates Antigravity on PATH without starting ACP.
func Discover(ctx context.Context, opts agent.DiscoverOptions) (agent.Installation, error) {
	return discovery.Probe{
		Command:  "agy",
		Platform: "darwin/arm64",
		ParseVersion: func(output string) (string, error) {
			return discovery.StableVersion(output, "", minimumDiscoveryVersion)
		},
	}.Discover(ctx, opts)
}
