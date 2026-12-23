package lifecycle

import (
	"path/filepath"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
)

var antigravityAgentProfile = agentProfile{
	configKey:                "AGENT_REPLAY_ANTIGRAVITY_CONFIG",
	macOSLoginKeychainBridge: true,
	environment: func(root string) map[string]string {
		return map[string]string{"AGENT_REPLAY_ANTIGRAVITY_CONFIG": filepath.Join(root, "config")}
	},
	writeConfig: func(root string, _ tool.Object) error {
		_, err := resetMockConfig(root)
		return err
	},
	protocolCWD: func(plan tool.Object, workspace string) string {
		if project := tool.Str(plan["project"]); project != "" {
			return project
		}
		return workspace
	},
}
