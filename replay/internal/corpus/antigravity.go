package corpus

import "github.com/zoumo/agent-sdk-go/internal/replay/tool"

// AntigravityTwoConnections identifies the ACP profiles that use a fresh probe
// in the same recording execution. Continuation also covers frozen materials
// that predate the recordingConnections field.
func AntigravityTwoConnections(plan tool.Object) bool {
	if plan["provider"] != "antigravity" {
		return false
	}
	switch plan["driverProfile"] {
	case "mcp-tool-approval":
		return plan["caseId"] == "SDK-CASE-040" && plan["childHistoryConnection"] == "probe"
	case "continuation", "main-history-read", "ordinary-resume", "additional-system-prompt":
		return true
	default:
		return false
	}
}
