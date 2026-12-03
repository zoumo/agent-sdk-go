package corpus

import (
	"reflect"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
)

// PiContinuation uses a second native process to reopen the session saved by main.
func PiContinuation(plan tool.Object) bool {
	return plan["provider"] == "pi" && ((plan["caseId"] == "SDK-CASE-044" && plan["driverProfile"] == "ordinary-resume") ||
		(plan["caseId"] == "SDK-CASE-045" && plan["driverProfile"] == "additional-system-prompt"))
}

// PiMCPTransport selects the transport that the case must exercise.
func PiMCPTransport(caseID string) string {
	switch caseID {
	case "SDK-CASE-046":
		return "stdio"
	case "SDK-CASE-047":
		return "http"
	default:
		return ""
	}
}

// PiAdmissionSDKIdentity binds a new admission report to native stdio and its
// pinned Pi version. Frozen recordings keep their original identity rules.
func PiAdmissionSDKIdentity(plan, sdk tool.Object) bool {
	if plan["provider"] != "pi" || plan["piAdmission"] != true {
		return true
	}
	if plan["cliVersion"] != PiVersion {
		return false
	}
	if IsPiExtensionCase("pi", tool.Str(plan["caseId"])) {
		return reflect.DeepEqual(sdk, PiExtensionIdentity())
	}
	return piStdioIdentity(sdk)
}
