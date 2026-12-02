package native

import (
	"os"
	"path/filepath"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
)

func prepareAntigravityFileApproval(root, caseID string) error {
	if caseID != "SDK-CASE-008" && caseID != "SDK-CASE-009" {
		return nil
	}
	gemini := filepath.Join(root, "home", ".gemini")
	cli := filepath.Join(gemini, "antigravity-cli")
	if err := os.MkdirAll(cli, 0o700); err != nil {
		return err
	}
	settings := tool.Object{
		"toolPermission": "strict",
		"permissions":    tool.Object{"ask": []string{"write_file(*)", "command(*)"}},
	}
	// ACP reads Gemini and CLI settings from the isolated HOME.
	for _, dir := range []string{gemini, cli} {
		if err := tool.WriteJSON(filepath.Join(dir, "settings.json"), settings); err != nil {
			return err
		}
	}
	return nil
}
