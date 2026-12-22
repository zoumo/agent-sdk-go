package official

import (
	"errors"
	"fmt"
	"strings"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/catalog"
)

func claudeBehaviorAssertions(selected catalog.BehaviorSelection, report tool.Object, executionID string) ([]catalog.BehaviorAssertion, error) {
	var assertions []catalog.BehaviorAssertion
	var missing []string
	add := func(id, observation string) {
		assertions = append(assertions, catalog.BehaviorAssertion{
			ID: id, ExecutionID: executionID, Observation: "replay-report.json#" + observation,
		})
	}
	receipt := func(key string, match func(tool.Object) bool, ids ...string) {
		for i, value := range tool.Array(report["receipts"]) {
			body := tool.Obj(tool.Obj(value)[key])
			if len(body) == 0 || (match != nil && !match(body)) {
				continue
			}
			for _, id := range ids {
				add(id, fmt.Sprintf("/receipts/%d/%s", i, key))
			}
			return
		}
		missing = append(missing, key)
	}
	config := tool.Obj(report["configurationEvidence"])
	switch selected.Case {
	case "conversation.follow-up":
		receipt("result", func(body tool.Object) bool { return strings.TrimSuffix(tool.Str(body["result"]), ".") == "Ready" }, "first-result")
		receipt("result", func(body tool.Object) bool { return strings.TrimSuffix(tool.Str(body["result"]), ".") == "Done" }, "second-result")
	case "conversation.append-during-execution":
		if active := tool.Obj(report["activeInput"]); (tool.Str(active["sessionId"]) != "" || tool.Str(active["outcome"]) != "") && active["nativeInputOrdinal"] != nil {
			add("progress-before-send", "/activeInput")
			add("complete-native-write", "/activeInput/nativeInputOrdinal")
		}
	case "tools.use-file-tool":
		receipt("tool-decision", func(body tool.Object) bool { return body["name"] == "Write" }, "tool-call")
		receipt("fixture-file-result", nil, "tool-result")
		receipt("result", nil, "task-result")
	case "config.select-effort-at-open":
		if tool.Str(config["initialEffort"]) != "" && config["initialEffort"] == config["preflightEffort"] {
			add("creation-effort", "/configurationEvidence/preflightEffort")
		}
	case "config.switch-effort-between-turns":
		if tool.Str(config["targetEffort"]) != "" && config["targetEffort"] == config["observedEffort"] {
			add("runtime-effort", "/configurationEvidence/observedEffort")
		}
	case "config.select-model-at-open":
		if tool.Str(config["observedModel"]) != "" && config["requestedModel"] == config["observedModel"] {
			add("request", "/configurationEvidence/requestedModel")
			add("observed", "/configurationEvidence/observedModel")
			receipt("result", nil, "result")
		}
	case "config.switch-model-before-input", "config.switch-model-between-turns":
		if config["effectiveScope"] == "assistant-message model after change" && len(tool.Array(config["requests"])) == 1 {
			boundary, terminal := "between-turns", "turn-results"
			if selected.Case == "config.switch-model-before-input" {
				boundary, terminal = "before-input", "result"
			}
			add(boundary, "/configurationEvidence/requests/0")
			add("effective-model", "/configurationEvidence/observedModels")
			receipt("result", nil, terminal)
		}
	case "config.append-system-instruction-at-open":
		receipt("open-instruction", nil, "open-instruction")
	case "config.replace-system-instruction-at-resume":
		receipt("resume-instruction", nil, "resume-instruction")
		receipt("ordinary-resume", nil, "same-session")
	case "session.resume-with-context":
		receipt("ordinary-resume", nil, "same-session", "continuation-result")
	case "history.read-main-messages":
		receipt("saved-main-history", nil, "saved-session", "ordered-messages", "read-only")
	case "tools.call-external-mcp":
		transport := selected.Variant
		if transport == "streamable-http" {
			transport = "http"
		}
		receipt("external-mcp", func(body tool.Object) bool { return body["transport"] == transport },
			"tool-call", "tool-result", "execution-result")
	case "decision.allow-command", "decision.deny-command", "decision.allow-file-write", "decision.deny-file-write":
		allowed := strings.HasPrefix(selected.Case, "decision.allow")
		toolName, decision := "Bash", "deny"
		if allowed {
			decision = "allow"
		}
		ids := []string{"request", decision, "outcome"}
		if allowed {
			ids = []string{"request", decision, "command-result", "task-result"}
		}
		if strings.HasSuffix(selected.Case, "file-write") {
			toolName, ids = "Write", []string{"request", "decision", "side-effect"}
		}
		receipt("tool-decision", func(body tool.Object) bool {
			return body["name"] == toolName && body["behavior"] == decision &&
				tool.Str(body["requestId"]) != "" && tool.Str(body["toolUseId"]) != ""
		}, ids...)
	case "session.close-and-release":
		if tool.Obj(report["sessionClose"])["processClosed"] == true {
			add("session-close", "/sessionClose/processClosed")
		}
	case "session.execution-failure":
		// The native result qualifies the recording. Only simulation can
		// prove that the unified SDK delivered the error and terminal event.
		return nil, validateClaudeExecutionFailure(report)
	case "session.interrupt-after-progress":
		if tool.Obj(report["interruptClose"])["processClosed"] == true {
			add("progress", "/interruptClose")
			receipt("interrupted-result", nil, "interrupt")
		}
	default:
		// Claude's TypeScript SDK has no Go Core lifecycle. The Go
		// simulation supplies those assertions separately.
		return nil, nil
	}
	if len(missing) > 0 {
		return assertions, fmt.Errorf("claude: official evidence for %s lacks receipts %v", selected.BehaviorRef, missing)
	}
	if len(assertions) == 0 {
		return nil, fmt.Errorf("claude: missing official evidence for %s", selected.BehaviorRef)
	}
	return assertions, nil
}

func validateClaudeExecutionFailure(report tool.Object) error {
	if report["inputs"] != float64(1) || report["results"] != float64(1) {
		return errors.New("claude: expected one input and one execution failure result")
	}
	var failure tool.Object
	for _, entry := range tool.Array(report["receipts"]) {
		value, ok := tool.Obj(entry)["execution-failure"]
		if !ok {
			continue
		}
		if failure != nil {
			return errors.New("claude: duplicate execution-failure receipt")
		}
		failure = tool.Obj(value)
	}
	if failure["subtype"] != "error_max_turns" || failure["terminalReason"] != "max_turns" || failure["isError"] != true {
		return errors.New("claude: missing native max-turns failure")
	}
	for _, key := range []string{"sessionId", "submission", "toolUseId", "resultId"} {
		if strings.TrimSpace(tool.Str(failure[key])) == "" {
			return fmt.Errorf("claude: execution-failure lacks %s", key)
		}
	}
	return nil
}
