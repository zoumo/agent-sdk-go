package agentclaude

import (
	"context"
	"errors"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/discovery"
	"github.com/zoumo/agent-sdk-go/client/claude"
)

// Discover locates Claude Code on PATH without starting a Session.
func Discover(ctx context.Context, opts agent.DiscoverOptions) (agent.Installation, error) {
	return discovery.Probe{Command: "claude", ParseVersion: discoveryVersion}.Discover(ctx, opts)
}

func discoveryVersion(output string) (string, error) {
	var versionErr *claude.CLIVersionError
	if err := claude.ValidateCLIVersion(output); err != nil {
		if errors.As(err, &versionErr) && versionErr.Version != "" {
			return "", &agent.Error{Code: agent.ErrorUnsupported, Reason: "discovery_unsupported_version"}
		}
		return "", &agent.Error{Code: agent.ErrorUnavailable, Reason: "discovery_invalid_version"}
	}
	return strings.TrimPrefix(strings.TrimSuffix(strings.TrimSpace(output), " (Claude Code)"), "v"), nil
}
