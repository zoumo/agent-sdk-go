package codex

import "github.com/zoumo/agent-sdk-go/internal/codexconfig"

// PrepareIndependentConfigHome imports Codex model routing and file credentials
// into a new private CODEX_HOME. It does not change the process environment.
// The caller removes the returned directory when it is no longer needed.
func PrepareIndependentConfigHome() (string, error) {
	home, _, err := codexconfig.Prepare(nil)
	return home, err
}
