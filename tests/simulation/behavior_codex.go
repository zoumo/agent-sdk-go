package simulate

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	codexrecording "github.com/zoumo/agent-sdk-go/internal/testsupport/codex/replay"
	"github.com/zoumo/agent-sdk-go/replay"
)

type codexFact struct {
	ordinal        int
	method         string
	id             string
	direction      string
	params, result map[string]any
	failed         bool
}

type codexFacts []codexFact

func codexObject(value any) map[string]any {
	object, _ := value.(map[string]any)
	return object
}

func codexString(value any) string {
	text, _ := value.(string)
	return text
}

func codexArray(value any) []any {
	items, _ := value.([]any)
	return items
}

func (facts codexFacts) find(method string, test func(codexFact) bool) codexFact {
	for _, frame := range facts {
		if frame.method == method && test(frame) {
			return frame
		}
	}
	return codexFact{}
}

func (facts codexFacts) first(method string) codexFact {
	return facts.find(method, func(codexFact) bool { return true })
}

func (facts codexFacts) response(request codexFact, direction string) codexFact {
	return facts.find("", func(f codexFact) bool {
		return request.id != "" && f.id == request.id && f.direction == direction && f.ordinal > request.ordinal && !f.failed
	})
}

func (f codexFact) thread() string { return codexString(f.params["threadId"]) }

func (f codexFact) turn() string {
	if id := codexString(f.params["turnId"]); id != "" {
		return id
	}
	return codexString(codexObject(f.params["turn"])["id"])
}

func (f codexFact) item() map[string]any { return codexObject(f.params["item"]) }

func (f codexFact) inputText() string {
	pieces := codexArray(f.params["input"])
	if len(pieces) != 1 {
		return ""
	}
	return codexString(codexObject(pieces[0])["text"])
}

func (f codexFact) sameTurn(thread, turn string) bool {
	return thread != "" && turn != "" && f.thread() == thread && f.turn() == turn
}

type codexTurnFacts struct {
	request, response, started, result, message codexFact
	id                                          string
}

func (facts codexFacts) execution(thread string, after int, status string) codexTurnFacts {
	start := facts.find("turn/start", func(f codexFact) bool { return f.thread() == thread && f.ordinal > after })
	accepted := facts.response(start, "s2c")
	id := codexString(codexObject(accepted.result["turn"])["id"])
	begun := facts.find("turn/started", func(f codexFact) bool { return f.sameTurn(thread, id) && f.ordinal > start.ordinal })
	result := facts.find("turn/completed", func(f codexFact) bool {
		return f.sameTurn(thread, id) && begun.ordinal > 0 && f.ordinal > begun.ordinal &&
			codexObject(f.params["turn"])["status"] == status && codexObject(f.params["turn"])["error"] == nil
	})
	var message codexFact
	for _, f := range facts {
		if f.method == "item/completed" && f.sameTurn(thread, id) && f.ordinal > begun.ordinal && f.ordinal < result.ordinal &&
			f.item()["type"] == "agentMessage" && strings.TrimSpace(codexString(f.item()["text"])) != "" {
			message = f
		}
	}
	return codexTurnFacts{request: start, response: accepted, started: begun, result: result, message: message, id: id}
}

func (t codexTurnFacts) answer() string {
	return strings.TrimSuffix(strings.TrimSpace(codexString(t.message.item()["text"])), ".")
}

func (facts codexFacts) progress(thread string, turn codexTurnFacts, before int) codexFact {
	return facts.find("item/started", func(f codexFact) bool {
		return f.sameTurn(thread, turn.id) && f.ordinal > turn.started.ordinal && f.ordinal < before &&
			f.item()["type"] != nil && f.item()["type"] != "userMessage"
	})
}

func readCodexFacts(path string) (codexFacts, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	frames, err := codexrecording.Decode(file)
	if err != nil {
		return nil, err
	}
	facts := make(codexFacts, 0, len(frames))
	for _, frame := range frames {
		var wire struct {
			ID             json.RawMessage
			Method         string
			Params, Result map[string]any
			Error          json.RawMessage
		}
		if err := json.Unmarshal(frame.Wire, &wire); err != nil {
			return nil, err
		}
		facts = append(facts, codexFact{frame.Ordinal, wire.Method, string(wire.ID), frame.Direction, wire.Params, wire.Result, len(wire.Error) != 0 && string(wire.Error) != "null"})
	}
	return facts, nil
}

// Match request, receipt, and notification identities on the wire that the SDK
// just consumed. The caller requires a successful SDK run and complete replay.
func readCodexBehaviorAssertions(selected replay.BehaviorSelection, run runResult) ([]replay.BehaviorAssertion, error) {
	facts, err := readCodexFacts(filepath.Join(run.Output, "sdk", "raw", "raw.jsonl"))
	if err != nil {
		return nil, err
	}
	var plan struct {
		Prompts      []string
		Model        string
		InitialModel string
		Scenario     struct {
			Configuration struct {
				Thinking struct{ Effort string }
			}
		}
	}
	if err := readJSON(filepath.Join(run.Output, "sdk", "case.json"), &plan); err != nil {
		return nil, err
	}
	start := facts.first("thread/start")
	opened := facts.response(start, "s2c")
	thread := codexString(codexObject(opened.result["thread"])["id"])
	if thread == "" {
		return nil, errors.New("no native thread opened")
	}
	first := facts.execution(thread, start.ordinal, "completed")
	second := facts.execution(thread, first.request.ordinal, "completed")
	var assertions []replay.BehaviorAssertion
	observe := func(id string, frames ...codexFact) {
		var ordinals []string
		for _, frame := range frames {
			if frame.ordinal == 0 {
				return
			}
			ordinals = append(ordinals, strconv.Itoa(frame.ordinal))
		}
		assertions = append(assertions, replay.BehaviorAssertion{ID: id, ExecutionID: run.RunID, Observation: "sdk/raw/raw.jsonl#ordinals=" + strings.Join(ordinals, ",")})
	}
	switch selected.Case {
	case "conversation.follow-up":
		if len(plan.Prompts) == 2 && first.inputMatches(plan.Prompts[0]) && first.answer() == "Ready" {
			observe("first-result", first.request, first.response, first.message, first.result)
		}
		if len(plan.Prompts) == 2 && second.inputMatches(plan.Prompts[1]) && second.answer() == "Done" &&
			first.id != second.id && first.result.ordinal > 0 && first.result.ordinal < second.request.ordinal {
			observe("second-result", first.result, second.request, second.response, second.message, second.result)
		}
	case "conversation.append-during-execution":
		write := facts.find("turn/start", func(f codexFact) bool { return f.ordinal > first.request.ordinal && f.thread() == thread })
		progress := facts.progress(thread, first, write.ordinal)
		terminal := facts.find("turn/completed", func(f codexFact) bool { return f.sameTurn(thread, first.id) && f.ordinal > first.started.ordinal })
		if first.started.ordinal > 0 && progress.ordinal > 0 && (terminal.ordinal == 0 || write.ordinal < terminal.ordinal) {
			observe("progress-before-send", first.started, progress, write)
			if len(plan.Prompts) == 2 && write.inputText() == plan.Prompts[1] {
				observe("complete-native-write", write)
			}
		}
	case "tools.use-file-tool":
		facts.observeFileTool(thread, first, observe)
	case "decision.deny-file-write", "decision.allow-file-write", "decision.allow-command", "decision.deny-command":
		facts.observeApproval(selected.Case, thread, start, first, observe)
	case "decision.cancel-command":
		facts.observeCommandCancellation(thread, start, plan.Prompts, observe)
	case "config.select-model-at-open":
		if plan.Model != "" && start.params["model"] == plan.Model {
			observe("request", start)
			if opened.result["model"] == plan.Model {
				observe("observed", opened)
				observe("result", first.request, first.response, first.result)
			}
		}
	case "config.switch-model-before-input", "config.switch-model-between-turns":
		if plan.Model != "" && plan.InitialModel != "" && plan.Model != plan.InitialModel &&
			start.params["model"] == plan.InitialModel && opened.result["model"] == plan.InitialModel {
			facts.observeModelUpdate(selected.Case, thread, plan.Model, plan.Scenario.Configuration.Thinking.Effort, first, second, observe)
		}
	case "config.select-effort-at-open", "config.switch-effort-between-turns":
		facts.observeEffort(selected.Case, thread, start, opened, first, second, observe)
	case "session.interrupt-after-progress":
		facts.observeInterrupt(thread, start, observe)
	case "session.close-and-release", "session.stop-core":
		assertions, err = codexCloseAssertions(selected.Case, run)
	case "history.read-main-messages":
		facts.observeHistory(thread, first, second, observe)
	case "session.resume-with-context", "config.append-system-instruction-at-open", "config.replace-system-instruction-at-resume":
		facts.observeResume(selected.Case, thread, start, first, second, observe)
	default:
		extra := observations{runID: run.RunID}
		err = extra.regression(selected, run)
		return extra.assertions, err
	}
	return assertions, err
}

func (t codexTurnFacts) inputMatches(text string) bool {
	return text != "" && t.request.inputText() == text
}

type codexObservation func(string, ...codexFact)
