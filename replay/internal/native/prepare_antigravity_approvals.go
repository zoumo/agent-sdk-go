package native

import (
	"os"
	"path/filepath"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
)

func prepareAntigravityFileApproval(root, caseID string) error {
	ask := []string{"write_file(*)", "command(*)"}
	switch caseID {
	case "SDK-CASE-008", "SDK-CASE-009", "SDK-CASE-010", "SDK-CASE-011":
	case "SDK-CASE-012":
		ask = append(ask, "read_file(*)")
	default:
		return nil
	}
	gemini := filepath.Join(root, "home", ".gemini")
	cli := filepath.Join(gemini, "antigravity-cli")
	if err := os.MkdirAll(cli, 0o700); err != nil {
		return err
	}
	settings := tool.Object{
		"toolPermission": "strict",
		"permissions":    tool.Object{"ask": ask},
	}
	// ACP reads Gemini and CLI settings from the isolated HOME.
	for _, dir := range []string{gemini, cli} {
		if err := tool.WriteJSON(filepath.Join(dir, "settings.json"), settings); err != nil {
			return err
		}
	}
	return nil
}
