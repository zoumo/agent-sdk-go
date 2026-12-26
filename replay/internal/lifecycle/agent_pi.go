package lifecycle

import (
	"path/filepath"

	"github.com/zoumo/agent-sdk-go/internal/piconfig"
	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
)

var piAgentProfile = agentProfile{
	configKey:     piconfig.ConfigEnv,
	authFiles:     piconfig.PrivateFiles(),
	copyAuthFiles: true,
	environment: func(root string) map[string]string {
		return map[string]string{piconfig.ConfigEnv: filepath.Join(root, "config"), "PI_OFFLINE": "1"}
	},
	writeConfig: func(root string, _ tool.Object) error {
		_, err := resetMockConfig(root)
		return err
	},
	protocolCWD: func(_ tool.Object, workspace string) string { return workspace },
}
