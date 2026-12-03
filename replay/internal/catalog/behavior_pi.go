package catalog

import "github.com/zoumo/agent-sdk-go/internal/replay/tool"

// These Pi captures cover each selected phase within a strict replay of the
// whole original interaction. Qualification remains attached to the old case.
func piAdoptedBehavior(selected BehaviorSelection, plan tool.Object, actual BehaviorMaterialIdentity) bool {
	baseline := selected.Binding.BaselineMaterial
	if selected.Provider != "pi" || !selected.Admission || baseline == nil ||
		baseline.Verification != "passed" || baseline.Adoption != "admitted" ||
		actual.PlanSHA256 != baseline.PlanSHA256 || actual.ManifestSHA256 != baseline.ManifestSHA256 ||
		actual.RecordingSHA256 != baseline.RecordingSHA256 {
		return false
	}
	switch selected.Case {
	case "conversation.append-during-execution", "config.select-effort-at-open", "config.switch-effort-between-turns":
		return true
	case "session.close-and-release", "session.stop-core", "config.append-system-instruction-at-open", "config.replace-system-instruction-at-resume":
		return plan["piAdmission"] == true
	default:
		return false
	}
}
