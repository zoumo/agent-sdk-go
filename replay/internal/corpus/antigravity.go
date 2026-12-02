package corpus

import "github.com/zoumo/agent-sdk-go/internal/replay/tool"

// AntigravityContinuation records a new session and resumes it through a fresh ACP process.
func AntigravityContinuation(plan tool.Object) bool {
	return plan["provider"] == "antigravity" && plan["driverProfile"] == "continuation"
}
