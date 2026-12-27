package lifecycle

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/zoumo/agent-sdk-go/internal/claudeconfig"
	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
)

var claudeAgentProfile = agentProfile{
	configKey:     claudeconfig.ConfigEnv,
	authFiles:     []string{claudeconfig.CredentialsFile},
	copyAuthFiles: true,
	environment: func(root string) map[string]string {
		return claudeconfig.ProcessDefaults(filepath.Join(root, "config"))
	},
	writeConfig: func(root string, plan tool.Object) error {
		config, err := resetMockConfig(root)
		if err != nil {
			return err
		}
		data, err := json.Marshal(map[string]any{"model": planModel(plan)})
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(config, "settings.json"), data, 0o600)
	},
	protocolCWD: func(_ tool.Object, workspace string) string {
		return workspace
	},
}
