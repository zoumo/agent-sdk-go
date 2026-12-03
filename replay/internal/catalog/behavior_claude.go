package catalog

import (
	"slices"
	"strings"
)

// These Claude captures contain complete executions for the selected
// behavior. Replay retains the original plan and verifies the selected
// assertions separately. The effort-switch capture has only a preflight
// observation, so it needs a different recording.
func reuseClaudeBaseline(selected BehaviorSelection, frozen *BehaviorIdentity, descriptorSHA256 string) bool {
	material := selected.Binding.BaselineMaterial
	if selected.Provider != "claude" || material == nil || descriptorSHA256 == "" ||
		material.DescriptorSHA256 != descriptorSHA256 || material.Verification != "passed" ||
		material.Adoption != "admitted" {
		return false
	}
	if frozen != nil {
		// The adopted switch capture proves both setup and subsequent change.
		// Admit only the exact sibling identity, backed by the same descriptor.
		sibling := selected.BehaviorIdentity
		sibling.Case = "config.switch-effort-between-turns"
		return selected.Case == "config.select-effort-at-open" && *frozen == sibling
	}
	switch selected.Case {
	case "conversation.append-during-execution",
		"history.discover-session-metadata",
		"config.select-effort-at-open",
		"session.close-and-release", "session.stop-core",
		"config.append-system-instruction-at-open", "config.replace-system-instruction-at-resume":
		return true
	default:
		return false
	}
}

// The baseline driver exercised the public native client when Claude exposed
// a provider-specific operation. Advertise the actual provider entry point.
func claudeBehaviorPath(legacy string, defaultPath []string) []string {
	switch legacy {
	case "SDK-CASE-001", "SDK-CASE-005", "SDK-CASE-006":
		return []string{"claude.Open", "claude.Session.Submit", "claude.Session.Receive"}
	case "SDK-CASE-008", "SDK-CASE-011":
		return []string{"claude.Session.Receive", "claude.IncomingRequest.Deny"}
	case "SDK-CASE-009", "SDK-CASE-010":
		return []string{"claude.Session.Receive", "claude.IncomingRequest.Approve"}
	case "SDK-CASE-021":
		return []string{"claude.Open", "claude.SessionOptions.Model", "claude.Session.Receive"}
	case "SDK-CASE-022", "SDK-CASE-023":
		return []string{"claude.Session.SetModel", "claude.Session.Submit", "claude.Session.Receive"}
	case "SDK-CASE-027":
		return []string{"claude.SessionOptions.Effort", "claude.Session.SetEffort", "claude.Session.GetSettings"}
	case "SDK-CASE-030":
		return []string{"claude.Session.Receive", "claude.Session.Interrupt"}
	case "SDK-CASE-033":
		return []string{"claude.ListSessions", "claude.GetSessionInfo"}
	case "SDK-CASE-043":
		return []string{"claude.GetSessionMessages"}
	case "SDK-CASE-045":
		if slices.Contains(defaultPath, "agent.Core.Resume") {
			return defaultPath
		}
		return []string{"claude.SessionOptions.AppendSystemPrompt", "claude.Open", "claude.Session.Submit"}
	case "SDK-CASE-046", "SDK-CASE-047":
		return []string{"claude.SessionOptions.MCPServers", "claude.Open", "claude.Session.Receive"}
	default:
		return defaultPath
	}
}

func reviseClaudeBehaviorBinding(legacy string, path []string, binding *BehaviorBinding) {
	binding.PublicPath = claudeBehaviorPath(legacy, path)
	if material := binding.BaselineMaterial; material != nil && material.Verification == "passed" && material.Adoption == "admitted" {
		binding.Reason = strings.TrimSuffix(binding.Reason, " 本 case 缺少已验证并采用的官方录制。")
	}
}
