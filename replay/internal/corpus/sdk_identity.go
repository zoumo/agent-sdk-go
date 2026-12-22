package corpus

import (
	"reflect"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
)

const (
	claudeTypeScriptSDK        = "@anthropic-ai/claude-agent-sdk"
	claudeTypeScriptSDKVersion = "0.3.293"
	codexRustSDK               = "codex-app-server-remote-client"
	codexRustSDKRevision       = "108730843ae4303ae79e9b6b936343f0b7c483bb"
)

// RecordedSDKIdentity validates SDK identities in persisted capture, replay,
// and publication evidence.
func RecordedSDKIdentity(provider, caseID string, sdk tool.Object) bool {
	if provider == "antigravity" {
		switch caseID {
		case "SDK-CASE-001", "SDK-CASE-002", "SDK-CASE-003", "SDK-CASE-004", "SDK-CASE-005",
			"SDK-CASE-006", "SDK-CASE-007", "SDK-CASE-008", "SDK-CASE-009", "SDK-CASE-010",
			"SDK-CASE-011", "SDK-CASE-012", "SDK-CASE-013", "SDK-CASE-014", "SDK-CASE-015",
			"SDK-CASE-021", "SDK-CASE-022", "SDK-CASE-023", "SDK-CASE-024", "SDK-CASE-027",
			"SDK-CASE-030", "SDK-CASE-031", "SDK-CASE-039", "SDK-CASE-040",
			"SDK-CASE-043", "SDK-CASE-044", "SDK-CASE-045", "SDK-CASE-046", "SDK-CASE-047",
			"SDK-CASE-052", "SDK-CASE-063", "SDK-CASE-064":
			return len(sdk) == 3 && sdk["package"] == "agent-client-protocol" && sdk["version"] == "1.35.0" && sdk["revision"] == "6b84c6da9430a1e4aba9c87c0b45f8b43a6aea9a"
		default:
			return false
		}
	}
	if provider == "codex" {
		return sdk["package"] == codexRustSDK && codexRustCase(caseID) && len(sdk) == 3 &&
			sdk["version"] == "0.0.0" && sdk["revision"] == codexRustSDKRevision
	}
	if provider == "claude" && sdk["package"] == claudeTypeScriptSDK {
		return sdk["version"] == claudeTypeScriptSDKVersion
	}
	if provider == "pi" {
		if IsPiExtensionCase(provider, caseID) {
			return recordedPiExtension(sdk)
		}
		switch caseID {
		case "SDK-CASE-043", "SDK-CASE-044", "SDK-CASE-045", "SDK-CASE-065":
			return piStdioIdentity(sdk)
		case "SDK-CASE-005", "SDK-CASE-006", "SDK-CASE-031":
			return piStdioIdentity(sdk) || (len(sdk) == 2 && sdk["package"] == piPackage && recordedPiVersion(sdk["version"]))
		}
		switch caseID {
		case "SDK-CASE-001", "SDK-CASE-002",
			"SDK-CASE-021", "SDK-CASE-022", "SDK-CASE-023", "SDK-CASE-024", "SDK-CASE-027",
			"SDK-CASE-030", "SDK-CASE-033", "SDK-CASE-036":
			return len(sdk) == 2 && sdk["package"] == piPackage && recordedPiVersion(sdk["version"])
		default:
			return false
		}
	}
	if provider == "claude" {
		switch caseID {
		case "SDK-CASE-042", "SDK-CASE-043", "SDK-CASE-044", "SDK-CASE-045", "SDK-CASE-046", "SDK-CASE-047", "SDK-CASE-065":
			return false
		}
	}
	return provider == "claude" && sdk["package"] == "claude-agent-sdk" && tool.Str(sdk["version"]) != ""
}

// DriverSDKIdentity validates a new official invocation's business report.
func DriverSDKIdentity(provider, caseID string, sdk tool.Object) bool {
	if provider == "claude" && sdk["package"] != claudeTypeScriptSDK {
		return false
	}
	return RecordedSDKIdentity(provider, caseID, sdk)
}

// SDKOutcomeMatches binds driver result identity to the business report.
// Historical Python results may omit their SDK identity.
func SDKOutcomeMatches(sdk, outcome tool.Object) bool {
	reported, present := outcome["sdk"]
	if !present {
		return sdk["package"] == "claude-agent-sdk"
	}
	return reflect.DeepEqual(sdk, tool.Obj(reported))
}

func codexRustCase(caseID string) bool {
	switch caseID {
	case "SDK-CASE-001", "SDK-CASE-002", "SDK-CASE-004", "SDK-CASE-005",
		"SDK-CASE-006", "SDK-CASE-007", "SDK-CASE-008", "SDK-CASE-009",
		"SDK-CASE-010", "SDK-CASE-011", "SDK-CASE-012", "SDK-CASE-013", "SDK-CASE-014",
		"SDK-CASE-015", "SDK-CASE-016", "SDK-CASE-017", "SDK-CASE-018",
		"SDK-CASE-019", "SDK-CASE-020", "SDK-CASE-021", "SDK-CASE-022",
		"SDK-CASE-023", "SDK-CASE-024", "SDK-CASE-027", "SDK-CASE-028",
		"SDK-CASE-029", "SDK-CASE-030", "SDK-CASE-031", "SDK-CASE-032",
		"SDK-CASE-033", "SDK-CASE-034", "SDK-CASE-035", "SDK-CASE-036",
		"SDK-CASE-037", "SDK-CASE-038", "SDK-CASE-039", "SDK-CASE-040", "SDK-CASE-041", "SDK-CASE-042",
		"SDK-CASE-043", "SDK-CASE-044", "SDK-CASE-045", "SDK-CASE-046", "SDK-CASE-047", "SDK-CASE-062", "SDK-CASE-065":
		return true
	default:
		return false
	}
}

func piStdioIdentity(sdk tool.Object) bool {
	return len(sdk) == 3 && sdk["package"] == piPackage && recordedPiVersion(sdk["version"]) && sdk["client"] == "native-stdio"
}
