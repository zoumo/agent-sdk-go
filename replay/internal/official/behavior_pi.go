package official

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/catalog"
)

var piOfficialObservations = map[string]map[string]string{
	"conversation.follow-up":                      {"first-result": "/receipts/0", "second-result": "/receipts/1"},
	"tools.use-file-tool":                         {"tool-call": "/files/calls", "tool-result": "/files/results", "task-result": "/receipts/0"},
	"decision.allow-file-write":                   {"request": "/piExtension/approvalId", "decision": "/piExtension/approved", "side-effect": "/piExtension/output"},
	"decision.deny-file-write":                    {"request": "/piExtension/approvalId", "decision": "/piExtension/approved", "side-effect": "/piExtension/output"},
	"decision.allow-command":                      {"request": "/piExtension/approvalId", "allow": "/piExtension/approved", "command-result": "/piExtension/exitCode", "task-result": "/receipts/0"},
	"decision.deny-command":                       {"request": "/piExtension/approvalId", "deny": "/piExtension/approved", "outcome": "/receipts/0"},
	"config.select-model-at-open":                 {"request": "/launchConfiguration/model", "observed": "/piConfiguration/0", "result": "/receipts/0"},
	"config.switch-model-before-input":            {"before-input": "/piConfiguration/1", "effective-model": "/piConfiguration/1/observed", "result": "/receipts"},
	"config.switch-model-between-turns":           {"between-turns": "/piConfiguration/1", "effective-model": "/piConfiguration/1/observed", "turn-results": "/receipts"},
	"config.select-effort-at-open":                {"creation-effort": "/piConfiguration/0"},
	"config.switch-effort-between-turns":          {"runtime-effort": "/piConfiguration/1"},
	"session.interrupt-after-progress":            {"progress": "/receipts/0/disposition", "interrupt": "/receipts/0/stopReason"},
	"session.close-and-release":                   {"session-close": "/sessionClose/processClosed"},
	"history.read-main-messages":                  {"saved-session": "/savedHistory/sessionId", "ordered-messages": "/savedHistory/messages", "read-only": "/savedHistory/readAfterClose"},
	"session.resume-with-context":                 {"same-session": "/resume/sessionId", "continuation-result": "/receipts/1"},
	"config.append-system-instruction-at-open":    {"open-instruction": "/additionalSystemPrompt/open"},
	"config.replace-system-instruction-at-resume": {"resume-instruction": "/additionalSystemPrompt/resume", "same-session": "/additionalSystemPrompt/sessionId"},
	"tools.call-external-mcp":                     {"tool-call": "/mcp/call", "tool-result": "/mcp/token", "execution-result": "/receipts/0"},
}

func piOfficialAssertions(selected *catalog.BehaviorSelection, report tool.Object, executionID string) ([]catalog.BehaviorAssertion, error) {
	locations := piOfficialObservations[selected.Case]
	if selected.Case == "conversation.append-during-execution" {
		// Older recordings use the RpcClient steer command; newer recordings
		// use a prompt with the native steer option.
		locations = map[string]string{"progress-before-send": "/receipts/0/disposition", "complete-native-write": "/receipts/0/disposition"}
		if report["activeInput"] != nil {
			locations = map[string]string{"progress-before-send": "/activeInput/afterProgress", "complete-native-write": "/activeInput/text"}
		}
	}
	if len(locations) == 0 {
		return nil, nil
	}
	if selected.Case == "tools.call-external-mcp" {
		transport := tool.Obj(report["mcp"])["transport"]
		if (selected.Variant == "stdio" && transport != "stdio") ||
			(selected.Variant == "streamable-http" && transport != "http") {
			return nil, fmt.Errorf("official Pi MCP evidence used the wrong transport for %s", selected.BehaviorRef)
		}
	}
	ids := make([]string, 0, len(locations))
	for id := range locations {
		if selected.Assertions[id] != "" {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	var assertions []catalog.BehaviorAssertion
	for _, id := range ids {
		location := locations[id]
		if value := piReportValue(report, location); value == nil || value == "" {
			return assertions, fmt.Errorf("official Pi evidence lacks %s at %s", id, location)
		}
		assertions = append(assertions, catalog.BehaviorAssertion{
			ID: id, ExecutionID: executionID, Observation: "replay-report.json#" + location,
		})
	}
	return assertions, nil
}

func piReportValue(report tool.Object, pointer string) any {
	var value any = report
	for field := range strings.SplitSeq(strings.TrimPrefix(pointer, "/"), "/") {
		if entries := tool.Array(value); entries != nil {
			index, err := strconv.Atoi(field)
			if err != nil || index < 0 || index >= len(entries) {
				return nil
			}
			value = entries[index]
		} else {
			value = tool.Obj(value)[field]
		}
	}
	return value
}
