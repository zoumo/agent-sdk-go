package official

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/catalog"
)

func antigravityOfficialAssertions(selected catalog.BehaviorSelection, report tool.Object, executionID string) ([]catalog.BehaviorAssertion, error) {
	if !selected.Admission {
		return nil, nil
	}
	if selected.Case == "tools.call-external-mcp" {
		transfer := selected.Variant
		if transfer == "streamable-http" {
			transfer = "http"
		}
		if tool.Obj(report["mcp"])["transport"] != transfer {
			return nil, fmt.Errorf("official Antigravity driver did not observe %s", selected.BehaviorRef)
		}
	}
	paths := antigravityReportPaths(selected.Case)
	if len(paths) == 0 {
		// The ACP driver can release its peer. Core.Stop belongs to the Go SDK.
		return nil, nil
	}
	keys := make([]string, 0, len(selected.Assertions))
	for id := range selected.Assertions {
		keys = append(keys, id)
	}
	slices.Sort(keys)
	assertions := make([]catalog.BehaviorAssertion, 0, len(keys))
	for _, id := range keys {
		path := paths[id]
		if path == "" || antigravityReportValue(report, path) == nil {
			return assertions, fmt.Errorf("official Antigravity report lacks observation for %s", id)
		}
		assertions = append(assertions, catalog.BehaviorAssertion{
			ID: id, ExecutionID: executionID, Observation: "replay-report.json#/" + path,
		})
	}
	return assertions, nil
}

func antigravityReportValue(report tool.Object, path string) any {
	var value any = report
	for _, part := range strings.Split(path, "/") {
		if index, err := strconv.Atoi(part); err == nil {
			items := tool.Array(value)
			if index < 0 || index >= len(items) {
				return nil
			}
			value = items[index]
		} else {
			value = tool.Obj(value)[part]
		}
	}
	return value
}

func antigravityReportPaths(caseKey string) map[string]string {
	switch caseKey {
	case "conversation.follow-up":
		return map[string]string{"first-result": "turns/0", "second-result": "turns/1"}
	case "conversation.append-during-execution":
		return map[string]string{"complete-native-write": "inputEvents/2", "progress-before-send": "inputEvents/1"}
	case "tools.use-file-tool":
		return map[string]string{"tool-call": "toolEvents/0", "tool-result": "toolEvents", "task-result": "turns/0"}
	case "decision.deny-file-write":
		return map[string]string{"request": "fileApproval/requestId", "decision": "fileApproval/optionId", "side-effect": "fileApproval/toolStatus"}
	case "decision.allow-file-write":
		return map[string]string{"request": "fileApproval/requestId", "decision": "fileApproval/optionId", "side-effect": "fileApproval/diff"}
	case "decision.allow-command":
		return map[string]string{"request": "commandApproval/requestId", "allow": "commandApproval/optionId", "command-result": "commandApproval/result", "task-result": "turns/0"}
	case "decision.deny-command":
		return map[string]string{"request": "commandApproval/requestId", "deny": "commandApproval/optionId", "outcome": "commandApproval/result"}
	case "config.select-model-at-open":
		return map[string]string{"request": "configuration/changes/0", "observed": "configuration/changes/0/currentValue", "result": "turns/0"}
	case "config.switch-model-before-input":
		return map[string]string{"before-input": "configuration/changes/1/phase", "effective-model": "configuration/changes/1/currentValue", "result": "turns"}
	case "config.switch-model-between-turns":
		return map[string]string{"between-turns": "configuration/changes/1/phase", "effective-model": "configuration/changes/1/currentValue", "turn-results": "turns"}
	case "config.select-effort-at-open":
		return map[string]string{"creation-effort": "configuration/effortAfterFirstTurn"}
	case "config.switch-effort-between-turns":
		return map[string]string{"runtime-effort": "configuration/effortAfterSecondTurn"}
	case "session.interrupt-after-progress":
		return map[string]string{"progress": "interrupt/progress", "interrupt": "interrupt/stopReason"}
	case "session.close-and-release":
		return map[string]string{"session-close": "sessionClose"}
	case "history.read-main-messages":
		return map[string]string{"ordered-messages": "mainHistory/messages", "saved-session": "mainHistory/sessionId", "read-only": "mainHistory/probeSubmittedInput"}
	case "session.resume-with-context":
		return map[string]string{"same-session": "resumedSessionId", "continuation-result": "turns/1"}
	case "config.append-system-instruction-at-open":
		return map[string]string{"open-instruction": "openInstruction"}
	case "config.replace-system-instruction-at-resume":
		return map[string]string{"resume-instruction": "resumeInstruction", "same-session": "resumedSessionId"}
	case "tools.call-external-mcp":
		return map[string]string{"tool-call": "mcp/request", "tool-result": "mcp/marker", "execution-result": "turns/0"}
	}
	return nil
}
