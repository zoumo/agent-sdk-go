package catalog

import (
	"slices"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
)

// These Pi captures cover each selected phase within a strict replay of the
// whole original interaction. Qualification remains attached to the old case.
func reusePiBaseline(selected BehaviorSelection, plan tool.Object, descriptorSHA256 string) bool {
	baseline := selected.Binding.BaselineMaterial
	if selected.Provider != "pi" || baseline == nil ||
		baseline.Verification != "passed" || baseline.Adoption != "admitted" ||
		descriptorSHA256 == "" || descriptorSHA256 != baseline.DescriptorSHA256 {
		return false
	}
	if selected.Case == "history.discover-session-metadata" {
		// The original transcript covers independent discovery and metadata
		// along with the broader saved-content check.
		return selected.LegacyCase == "SDK-CASE-033"
	}
	if !selected.Admission {
		return false
	}
	switch selected.Case {
	case "conversation.append-during-execution", "config.select-effort-at-open", "config.switch-effort-between-turns":
		return true
	case "session.close-and-release", "session.stop-core", "config.append-system-instruction-at-open",
		"config.replace-system-instruction-at-resume", "history.read-main-messages",
		"session.resume-with-context", "tools.call-external-mcp":
		return plan["piAdmission"] == true
	default:
		return false
	}
}

// Effective Pi paths describe the adapter or native RPC API that the current
// SDK driver exercises. The original binding remains available in Native.
func bindPiBehavior(legacy string, run *BehaviorExecution, binding *BehaviorBinding) {
	if binding.Mode != "live-selected-path" {
		return
	}
	binding.PublicPath = slices.Clone(run.PublicPath)
	switch legacy {
	case "SDK-CASE-001", "SDK-CASE-002":
		binding.PublicPath = []string{"client/pi.Attach", "client/pi.Session.Prompt", "client/pi.Session.Receive"}
	case "SDK-CASE-005":
		binding.PublicPath = []string{"client/pi.Session.Prompt", "client/pi.Session.Receive", "client/pi.Session.Steer"}
	case "SDK-CASE-008", "SDK-CASE-009", "SDK-CASE-010", "SDK-CASE-011":
		binding.PublicPath = []string{"agent/pi.Core.OpenWithOptions", "agent.Session.Events", "agent.Session.Answer"}
	case "SDK-CASE-013", "SDK-CASE-014":
		binding.PublicPath = []string{"client/pi.Session.Receive", "client/pi.Session.RespondUI"}
	case "SDK-CASE-021":
		binding.PublicPath = []string{"client/pi.Open", "client/pi.Session.State", "client/pi.Session.Prompt", "client/pi.Session.Receive"}
	case "SDK-CASE-022", "SDK-CASE-023", "SDK-CASE-024":
		binding.PublicPath = []string{"client/pi.Session.Prompt", "client/pi.Session.SetModel", "client/pi.Session.State", "client/pi.Session.Receive"}
	case "SDK-CASE-027":
		binding.PublicPath = []string{"client/pi.Open", "client/pi.Session.State", "client/pi.Session.SetThinkingLevel", "client/pi.Session.Prompt"}
	case "SDK-CASE-030":
		binding.PublicPath = []string{"client/pi.Session.Prompt", "client/pi.Session.Receive", "client/pi.Session.Abort"}
	case "SDK-CASE-033":
		binding.PublicPath = []string{"client/pi.ListSessions", "client/pi.GetSessionInfo"}
	case "SDK-CASE-036":
		binding.PublicPath = []string{"client/pi.Session.Entries", "client/pi.ReadSessionHistory"}
	case "SDK-CASE-037", "SDK-CASE-038":
		binding.PublicPath = []string{"client/pi.Session.Prompt", "client/pi.Session.Receive", "client/pi.Session.State"}
	case "SDK-CASE-043":
		binding.PublicPath = []string{"agent.Session.Close", "agent/pi.Core.ReadMainHistory"}
	}
}
