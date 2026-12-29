package discovery

import (
	"strings"

	"github.com/Masterminds/semver/v3"

	"github.com/zoumo/agent-sdk-go/agent"
)

type Probe struct {
	Command      string
	Platform     string
	ParseVersion func(string) (string, error)
}

func failure(code agent.ErrorCode, reason string) error {
	return &agent.Error{Code: code, Reason: reason}
}

func StableVersion(output, prefix string, minimum *semver.Version) (string, error) {
	value := strings.TrimSpace(output)
	value, ok := strings.CutPrefix(value, prefix)
	if !ok {
		return "", failure(agent.ErrorUnavailable, "discovery_invalid_version")
	}
	version, err := semver.StrictNewVersion(strings.TrimPrefix(value, "v"))
	if err != nil {
		return "", failure(agent.ErrorUnavailable, "discovery_invalid_version")
	}
	if version.Prerelease() != "" || (minimum != nil && version.LessThan(minimum)) {
		return "", failure(agent.ErrorUnsupported, "discovery_unsupported_version")
	}
	return version.String(), nil
}

func MinimumVersion(value string) *semver.Version {
	return semver.MustParse(value)
}
