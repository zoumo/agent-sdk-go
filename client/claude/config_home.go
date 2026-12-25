package claude

import "github.com/zoumo/agent-sdk-go/internal/claudeconfig"

// PrepareIndependentConfigHome imports model and authentication configuration
// into a new private Claude config directory. Set CLAUDE_CONFIG_DIR on the child
// process to use it and remove the directory with os.RemoveAll when finished.
func PrepareIndependentConfigHome() (string, error) {
	dir, _, err := claudeconfig.Prepare(claudeconfig.DiskOnly)
	return dir, err
}
