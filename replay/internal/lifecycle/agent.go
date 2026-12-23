package lifecycle

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
)

type agentProfile struct {
	configKey                string
	authFiles                []string
	copyAuthFiles            bool
	macOSLoginKeychainBridge bool
	environment              func(root string) map[string]string
	writeConfig              func(root string, plan tool.Object) error
	protocolCWD              func(plan tool.Object, workspace string) string
}

var agentProfiles = map[string]agentProfile{
	"codex":       codexAgentProfile,
	"claude":      claudeAgentProfile,
	"pi":          piAgentProfile,
	"antigravity": antigravityAgentProfile,
}

func agentProfileFor(agentType string) (agentProfile, error) {
	profile, ok := agentProfiles[agentType]
	if !ok {
		return agentProfile{}, fmt.Errorf("unsupported agent type %q", agentType)
	}
	return profile, nil
}

func AgentTypes() []string {
	types := make([]string, 0, len(agentProfiles))
	for name := range agentProfiles {
		types = append(types, name)
	}
	slices.Sort(types)
	return types
}

func resetMockConfig(root string) (string, error) {
	config := filepath.Join(root, "config")
	if err := os.RemoveAll(config); err != nil {
		return "", err
	}
	if err := os.MkdirAll(config, 0o700); err != nil {
		return "", err
	}
	return config, nil
}

func isolationEnvironmentEvidence(provider string, values map[string]string) tool.Object {
	result := tool.Object{}
	names := []string{"HOME", "TMPDIR", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME"}
	if profile, ok := agentProfiles[provider]; ok {
		names = append(names, profile.configKey)
	}
	for _, name := range names {
		if value, ok := values[name]; ok {
			result[name] = value
		}
	}
	return result
}
