package lifecycle

import (
	"os"
	"path/filepath"
	"strconv"

	"github.com/zoumo/agent-sdk-go/internal/codexconfig"
	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
)

var codexAgentProfile = agentProfile{
	configKey: codexconfig.ConfigEnv,
	authFiles: []string{codexconfig.AuthFile},
	environment: func(root string) map[string]string {
		return codexconfig.ProcessDefaults(filepath.Join(root, "config"))
	},
	writeConfig: func(root string, plan tool.Object) error {
		config, err := resetMockConfig(root)
		if err != nil {
			return err
		}
		line := ""
		if model := planModel(plan); model != "" {
			line = "model = " + strconv.Quote(model) + "\n"
		}
		return os.WriteFile(filepath.Join(config, "config.toml"), []byte(line), 0o600)
	},
	protocolCWD: func(plan tool.Object, workspace string) string {
		if project := tool.Str(plan["project"]); project != "" {
			return project
		}
		return workspace
	},
}
