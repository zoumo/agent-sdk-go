package catalog

// These Antigravity drivers replay the whole two-phase flow for each selected
// successor. The exact binding is still required. Each run produces separate
// observations for the selected phase before its result can qualify.
func antigravityCompleteSplit(selected BehaviorSelection) bool {
	if selected.Provider != "antigravity" {
		return false
	}
	switch selected.LegacyCase {
	case "SDK-CASE-027":
		return selected.Case == "config.select-effort-at-open" || selected.Case == "config.switch-effort-between-turns"
	case "SDK-CASE-031":
		return selected.Case == "session.close-and-release" || selected.Case == "session.stop-core"
	case "SDK-CASE-045":
		return selected.Case == "config.append-system-instruction-at-open" || selected.Case == "config.replace-system-instruction-at-resume"
	}
	return false
}
