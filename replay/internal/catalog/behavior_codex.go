package catalog

import "github.com/zoumo/agent-sdk-go/internal/replay/tool"

// A complete capture can cover a separately selected action when its driver
// executes the entire sequence. The verifier still checks the selected action
// against the full execution.
func codexSharedBehaviorCapture(selected BehaviorSelection, frozen BehaviorIdentity) bool {
	if selected.Provider != "codex" {
		return false
	}
	identity := selected.BehaviorIdentity
	switch selected.Case {
	case "config.select-effort-at-open":
		identity.Case = "config.switch-effort-between-turns"
	case "config.append-system-instruction-at-open":
		identity.Case = "config.replace-system-instruction-at-resume"
	case "session.close-and-release":
		identity.Case = "session.stop-core"
	case "decision.grant-extra-permissions", "decision.deny-extra-permissions":
		// The 041 driver exercises both grants and the denial in order.
		identity.Case = "decision.grant-extra-permissions"
		identity.Variant = "turn"
	case "decision.decline-elicitation", "decision.cancel-elicitation":
		if identity.Variant != "form" {
			return false
		}
		// The 042 driver exercises accept, decline, and cancel on one form flow.
		identity.Case = "decision.accept-elicitation"
	default:
		return false
	}
	selected.BehaviorIdentity = identity
	return selected.MatchesRecordedBehavior(frozen)
}

func codexFrozenSplitCandidate(selected BehaviorSelection, plan tool.Object) bool {
	if selected.Provider != "codex" {
		return false
	}
	switch selected.Case {
	case "config.select-effort-at-open":
		return true
	case "session.close-and-release", "session.stop-core":
		return tool.Obj(tool.Obj(plan["scenario"])["parameters"])["coreStop"] == true
	default:
		return false
	}
}
