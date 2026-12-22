package corpus

import "github.com/zoumo/agent-sdk-go/internal/replay/tool"

const (
	ModelFailurePrompt = "Reply only TEST065."
	ModelFailureModel  = "group/free-worker"
	ModelFailureMarker = "fixture065_model_rejected"
)

// LoopbackModelFailure selects the local, credential-free native driver cases.
func LoopbackModelFailure(plan tool.Object) bool {
	return plan["caseId"] == "SDK-CASE-065" && plan["driverProfile"] == "execution-failure" &&
		(plan["provider"] == "codex" || plan["provider"] == "pi")
}
