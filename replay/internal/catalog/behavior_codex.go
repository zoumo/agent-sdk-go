package catalog

import "github.com/zoumo/agent-sdk-go/internal/replay/tool"

// The complete branch can also prove its independently selected setup
// assertion. The reverse is insufficient. The verifier must still read that
// assertion from the full execution.
func codexSharedBehaviorCapture(selected BehaviorSelection, frozen BehaviorIdentity) bool {
	if selected.Provider != "codex" {
		return false
	}
	var primary string
	switch selected.Case {
	case "config.select-effort-at-open":
		primary = "config.switch-effort-between-turns"
	case "config.append-system-instruction-at-open":
		primary = "config.replace-system-instruction-at-resume"
	case "session.close-and-release":
		primary = "session.stop-core"
	default:
		return false
	}
	identity := selected.BehaviorIdentity
	identity.Case = primary
	return identity == frozen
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
