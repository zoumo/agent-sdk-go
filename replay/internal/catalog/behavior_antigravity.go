package catalog

// These Antigravity drivers verify the full historical flow. Each selected
// behavior still needs independent observations from a complete execution.
func antigravityCompleteHistoricalFlow(selected BehaviorSelection) bool {
	if selected.Provider != "antigravity" {
		return false
	}
	switch selected.Binding.MaterialID {
	case "SDK-CASE-005":
		return selected.Case == "conversation.append-during-execution"
	case "SDK-CASE-027":
		return selected.Case == "config.select-effort-at-open" || selected.Case == "config.switch-effort-between-turns"
	case "SDK-CASE-031":
		return selected.Case == "session.close-and-release" || selected.Case == "session.stop-core"
	case "SDK-CASE-045":
		return selected.Case == "config.append-system-instruction-at-open" || selected.Case == "config.replace-system-instruction-at-resume"
	}
	return false
}
