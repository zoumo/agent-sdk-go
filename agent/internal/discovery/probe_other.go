//go:build !darwin && !linux

package discovery

import (
	"context"

	"github.com/zoumo/agent-sdk-go/agent"
)

func (probe Probe) Discover(ctx context.Context, opts agent.DiscoverOptions) (agent.Installation, error) {
	if ctx == nil {
		return agent.Installation{}, failure(agent.ErrorInvalidArgument, "discovery_nil_context")
	}
	if err := ctx.Err(); err != nil {
		return agent.Installation{}, err
	}
	return agent.Installation{}, failure(agent.ErrorUnsupported, "discovery_unsupported_platform")
}
