package corpus

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"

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
	if !recordedPiVersion(sdk["version"]) || plan["cliVersion"] != sdk["version"] {
		return false
	}
	if IsPiExtensionCase("pi", tool.Str(plan["caseId"])) {
		return recordedPiExtension(sdk)
	}
	return piStdioIdentity(sdk)
}

// piProbeArgs binds the second invocation to the sealed history and, for 045,
// to the resume-specific instruction path in the same private directory.
func piProbeArgs(plan tool.Object) ([]string, error) {
	args := tool.Strings(plan["args"])
	sessionDir := slices.Index(args, "--session-dir")
	if sessionDir < 0 || sessionDir+1 >= len(args) || !filepath.IsAbs(args[sessionDir+1]) || slices.Contains(args, "--session") {
		return nil, errors.New("pi: main phase lacks a dedicated session directory")
	}
	var file string
	for _, item := range tool.Array(plan["historyBindings"]) {
		binding := tool.Obj(item)
		if binding["role"] != "runtime" {
			continue
		}
		target := tool.Str(binding["nativeTarget"])
		id := tool.Str(binding["sessionId"])
		base := filepath.Base(target)
		if file != "" || id == "" || target != "config/sessions/admission/"+base || !strings.HasSuffix(base, "_"+id+".jsonl") {
			return nil, errors.New("pi: continuation does not bind one saved main history")
		}
		file = filepath.Join(args[sessionDir+1], base)
	}
	if file == "" {
		return nil, errors.New("pi: continuation omitted its saved main history")
	}
	if plan["caseId"] == "SDK-CASE-045" {
		index := slices.Index(args, "--append-system-prompt")
		if index < 0 || index+1 >= len(args) || filepath.Base(args[index+1]) != "pi-system-prompt-open.txt" {
			return nil, errors.New("pi: continuation omitted its Open instruction")
		}
		resume := filepath.Join(filepath.Dir(args[index+1]), "pi-system-prompt-resume.txt")
		args = append(slices.Delete(args, index, index+2), "--append-system-prompt", resume)
	}
	return append(args, "--session", file), nil
}
