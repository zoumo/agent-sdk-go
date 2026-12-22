package official

import (
	"errors"
	"fmt"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/catalog"
)

type codexReceipt struct {
	assertion, name string
	occurrence      int
}

// A receipt here is emitted by a driver which already checked the selected
// case's native result. A legacy or unscoped verification has its own report.
func codexBehaviorAssertions(selected *catalog.BehaviorSelection, report tool.Object, executionID string) ([]catalog.BehaviorAssertion, error) {
	if selected == nil || selected.Provider != "codex" {
		return nil, nil
	}
	var checks []codexReceipt
	switch selected.Case {
	case "tools.call-external-mcp":
		checks = []codexReceipt{{"tool-call", "mcp-tool-call", 0}, {"tool-result", "mcp-tool-result", 0}, {"execution-result", "turn/completed", 0}}
	case "config.select-effort-at-open":
		checks = []codexReceipt{{"creation-effort", "thread/start", 0}}
	case "config.switch-effort-between-turns":
		checks = []codexReceipt{{"runtime-effort", "settings-observed", 0}}
	case "session.close-and-release":
		return codexReportFact(report, executionID, "session-close", "sessionClose")
	case "session.stop-core":
		return codexReportFact(report, executionID, "core-stop", "coreStop")
	case "config.append-system-instruction-at-open":
		checks = []codexReceipt{{"open-instruction", "turn/completed", 0}}
	case "session.resume-with-context":
		if err := validateCodexResume(report); err != nil {
			return nil, err
		}
		checks = []codexReceipt{{"same-session", "thread/resume", 0}, {"continuation-result", "turn/completed", 1}}
	case "config.replace-system-instruction-at-resume":
		checks = []codexReceipt{{"resume-instruction", "turn/completed", 1}, {"same-session", "thread/resume", 0}}
	case "decision.allow-file-write":
		for _, receipt := range tool.Array(report["receipts"]) {
			completed := tool.Obj(tool.Obj(receipt)["tool-item/completed"])
			if tool.Obj(completed["item"])["status"] == "completed" {
				checks = []codexReceipt{{"request", "tool-item/started", 0}, {"decision", "server-request", 0}, {"side-effect", "tool-item/completed", 0}}
			}
		}
		if len(checks) == 0 {
			return nil, errors.New("official evidence lacks a successful approved file write")
		}
	case "decision.cancel-command":
		checks = []codexReceipt{
			{"request", "tool-item/started", 0},
			{"cancel", "serverRequest/resolved", 0},
			{"outcome", "tool-item/completed", 0},
			{"next-turn", "command-cancel-follow-up", 0},
		}
	default:
		return nil, nil
	}
	var assertions []catalog.BehaviorAssertion
	for _, check := range checks {
		position := -1
		remaining := check.occurrence
		for index, receipt := range tool.Array(report["receipts"]) {
			if tool.Obj(receipt)[check.name] != nil {
				if remaining == 0 {
					position = index
					break
				}
				remaining--
			}
		}
		if position < 0 {
			return assertions, fmt.Errorf("official evidence lacks receipt for %s", check.assertion)
		}
		assertions = append(assertions, catalog.BehaviorAssertion{
			ID: check.assertion, ExecutionID: executionID,
			Observation: fmt.Sprintf("replay-report.json#/receipts/%d/%s", position, check.name),
		})
	}
	return assertions, nil
}

func codexReportFact(report tool.Object, executionID, assertion, key string) ([]catalog.BehaviorAssertion, error) {
	if report[key] == nil {
		return nil, fmt.Errorf("official evidence lacks %s", key)
	}
	return []catalog.BehaviorAssertion{{ID: assertion, ExecutionID: executionID, Observation: "replay-report.json#/" + key}}, nil
}

// The native driver checks the answer text. Bind its two completions to the
// saved thread across resume without requiring newer SDK configuration fields.
func validateCodexResume(report tool.Object) error {
	var receipts []tool.Object
	for _, raw := range tool.Array(report["receipts"]) {
		receipt := tool.Obj(raw)
		if receipt["thread/start"] != nil || receipt["turn/completed"] != nil || receipt["thread/resume"] != nil {
			receipts = append(receipts, receipt)
		}
	}
	if len(receipts) != 4 {
		return errors.New("expected Codex start, setup completion, resume and continuation completion")
	}
	threadID := func(rpc tool.Object) string {
		return tool.Str(tool.Obj(tool.Obj(rpc["result"])["thread"])["id"])
	}
	saved := threadID(tool.Obj(receipts[0]["thread/start"]))
	resume := tool.Obj(receipts[2]["thread/resume"])
	if saved == "" || tool.Obj(resume["params"])["threadId"] != saved || threadID(resume) != saved {
		return errors.New("Codex resume does not match the saved thread")
	}
	var previous string
	for _, index := range []int{1, 3} {
		event := tool.Obj(receipts[index]["turn/completed"])
		turn := tool.Obj(event["turn"])
		id := tool.Str(turn["id"])
		if event["threadId"] != saved || id == "" || id == previous || turn["status"] != "completed" || turn["error"] != nil {
			return errors.New("Codex resume requires distinct successful turns on the saved thread")
		}
		previous = id
	}
	return nil
}
