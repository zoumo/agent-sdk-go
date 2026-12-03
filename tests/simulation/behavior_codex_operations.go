package simulate

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/zoumo/agent-sdk-go/replay"
)

func (facts codexFacts) observeFileTool(thread string, turn codexTurnFacts, observe codexObservation) {
	read := facts.find("item/tool/call", func(f codexFact) bool {
		return f.sameTurn(thread, turn.id) && f.params["tool"] == "fixture_read" &&
			filepath.Base(codexString(codexObject(f.params["arguments"])["path"])) == "numbers.txt"
	})
	write := facts.find("item/tool/call", func(f codexFact) bool {
		return f.sameTurn(thread, turn.id) && f.params["tool"] == "fixture_write" && f.ordinal > read.ordinal &&
			filepath.Base(codexString(codexObject(f.params["arguments"])["path"])) == "summary.txt" &&
			strings.TrimSuffix(codexString(codexObject(f.params["arguments"])["text"]), "\n") == "sum=42"
	})
	observe("tool-call", read, write)
	readResult := facts.completedItem(thread, turn.id, codexString(read.params["callId"]), read.ordinal)
	writeResult := facts.completedItem(thread, turn.id, codexString(write.params["callId"]), write.ordinal)
	if readResult.item()["success"] == true && writeResult.item()["success"] == true {
		observe("tool-result", readResult, writeResult)
		if strings.Contains(turn.answer(), "42") && writeResult.ordinal < turn.result.ordinal {
			observe("task-result", writeResult, turn.message, turn.result)
		}
	}
}

func (facts codexFacts) completedItem(thread, turn, item string, after int) codexFact {
	return facts.find("item/completed", func(f codexFact) bool {
		return f.sameTurn(thread, turn) && item != "" && f.ordinal > after && f.item()["id"] == item
	})
}

func (facts codexFacts) observeApproval(key, thread string, start codexFact, turn codexTurnFacts, observe codexObservation) {
	kind, name, content := "commandExecution", "", ""
	allowed := strings.Contains(key, ".allow-")
	if strings.HasSuffix(key, "-file-write") {
		kind, name, content = "fileChange", "denied.txt", "denied\n"
		if allowed {
			name, content = "approved.txt", "SYNTHETIC_APPROVED\n"
		}
	}
	request := facts.find("item/"+kind+"/requestApproval", func(f codexFact) bool {
		return f.sameTurn(thread, turn.id) && f.id != "" && f.direction == "s2c" && f.ordinal > turn.started.ordinal
	})
	item := codexString(request.params["itemId"])
	started := facts.find("item/started", func(f codexFact) bool {
		return f.sameTurn(thread, turn.id) && item != "" && f.item()["id"] == item && f.ordinal < request.ordinal
	})
	if kind == "commandExecution" {
		if request.params["cwd"] != start.params["cwd"] ||
			!strings.Contains(codexString(request.params["command"]), "printf SYNTHETIC_COMMAND") {
			return
		}
	} else if !codexFileChange(started, name, content) {
		return
	}
	waiting := facts.find("thread/status/changed", func(f codexFact) bool {
		if f.thread() != thread || f.ordinal <= turn.started.ordinal || f.ordinal >= request.ordinal {
			return false
		}
		for _, flag := range codexArray(codexObject(f.params["status"])["activeFlags"]) {
			if flag == "waitingOnApproval" {
				return true
			}
		}
		return false
	})
	observe("request", started, waiting, request)
	answer := facts.response(request, "c2s")
	decision, status := "decline", "declined"
	if allowed {
		decision, status = "accept", "completed"
	}
	if answer.result["decision"] != decision {
		return
	}
	if kind == "commandExecution" && !allowed && !slices.Contains(codexArray(request.params["availableDecisions"]), any(decision)) {
		return
	}
	resolved := facts.find("serverRequest/resolved", func(f codexFact) bool {
		id, _ := json.Marshal(f.params["requestId"])
		return string(id) == request.id && f.thread() == thread && f.ordinal > answer.ordinal
	})
	decisionCheck := "decision"
	if kind == "commandExecution" {
		decisionCheck = "deny"
		if allowed {
			decisionCheck = "allow"
		}
	}
	observe(decisionCheck, answer, resolved)
	completed := facts.completedItem(thread, turn.id, item, answer.ordinal)
	if completed.item()["status"] != status || completed.ordinal >= turn.result.ordinal {
		return
	}
	if kind == "fileChange" {
		if codexFileChange(completed, name, content) {
			observe("side-effect", completed, turn.message, turn.result)
		}
	} else if allowed {
		if completed.item()["exitCode"] == float64(0) && completed.item()["aggregatedOutput"] == "SYNTHETIC_COMMAND" {
			observe("command-result", completed)
			observe("task-result", completed, turn.message, turn.result)
		}
	} else if completed.item()["exitCode"] == nil && completed.item()["aggregatedOutput"] == nil {
		observe("outcome", completed, turn.message, turn.result)
	}
}

func codexFileChange(event codexFact, name, content string) bool {
	changes := codexArray(event.item()["changes"])
	if len(changes) != 1 {
		return false
	}
	change := codexObject(changes[0])
	return filepath.Base(codexString(change["path"])) == name && change["diff"] == content && codexObject(change["kind"])["type"] == "add"
}

func (facts codexFacts) observeCommandCancellation(thread string, start codexFact, prompts []string, observe codexObservation) {
	if len(prompts) != 2 {
		return
	}
	first := facts.execution(thread, start.ordinal, "interrupted")
	if !first.inputMatches(prompts[0]) {
		return
	}
	request := facts.find("item/commandExecution/requestApproval", func(f codexFact) bool {
		return f.direction == "s2c" && f.id != "" && f.sameTurn(thread, first.id) &&
			f.ordinal > first.started.ordinal && f.params["kind"] == "command" &&
			f.params["cwd"] == start.params["cwd"] &&
			strings.Contains(codexString(f.params["command"]), "printf SYNTHETIC_CANCEL > ../sdk-command-cancel-marker.txt") &&
			slices.Contains(codexArray(f.params["availableDecisions"]), any("cancel"))
	})
	itemID := codexString(request.params["itemId"])
	started := facts.find("item/started", func(f codexFact) bool {
		return itemID != "" && f.sameTurn(thread, first.id) && f.ordinal < request.ordinal && f.item()["id"] == itemID
	})
	observe("request", first.started, started, request)
	if started.ordinal == 0 {
		return
	}
	reply := facts.response(request, "c2s")
	if reply.result["decision"] != "cancel" {
		return
	}
	resolved := facts.find("serverRequest/resolved", func(f codexFact) bool {
		id, _ := json.Marshal(f.params["requestId"])
		return f.thread() == thread && string(id) == request.id && f.ordinal > reply.ordinal
	})
	observe("cancel", request, reply, resolved)
	completed := facts.completedItem(thread, first.id, itemID, resolved.ordinal)
	if resolved.ordinal == 0 || completed.item()["status"] != "declined" || completed.item()["exitCode"] != nil ||
		completed.item()["aggregatedOutput"] != nil || completed.ordinal >= first.result.ordinal {
		return
	}
	observe("outcome", completed, first.result)
	second := facts.execution(thread, first.result.ordinal, "completed")
	if second.id != first.id && second.inputMatches(prompts[1]) && second.answer() == "SYNTHETIC_CANCEL_FOLLOWUP" {
		observe("next-turn", first.result, second.request, second.response, second.message, second.result)
	}
}

func (facts codexFacts) settings(thread, field, value string) (codexFact, codexFact, codexFact) {
	update := facts.find("thread/settings/update", func(f codexFact) bool { return f.thread() == thread && f.params[field] == value })
	ack := facts.response(update, "s2c")
	observed := facts.find("thread/settings/updated", func(f codexFact) bool {
		return f.thread() == thread && f.ordinal > update.ordinal && codexObject(f.params["threadSettings"])[field] == value
	})
	return update, ack, observed
}

func (facts codexFacts) observeModelUpdate(key, thread, target, effort string, first, second codexTurnFacts, observe codexObservation) {
	update, ack, observed := facts.settings(thread, "model", target)
	if first.result.ordinal == 0 || second.result.ordinal == 0 || first.id == second.id || ack.ordinal == 0 {
		return
	}
	if key == "config.switch-model-before-input" && ack.ordinal < first.request.ordinal && effort != "" {
		effortUpdate, effortAck, _ := facts.settings(thread, "effort", effort)
		if effortAck.ordinal >= first.request.ordinal {
			return
		}
		observe("before-input", update, ack, effortUpdate, effortAck, first.request)
		// The native process emits the setting notification before accepting
		// the first turn, even if the request is already in its input pipe.
		applied := facts.find("thread/settings/updated", func(f codexFact) bool {
			settings := codexObject(f.params["threadSettings"])
			return f.thread() == thread && f.ordinal > effortUpdate.ordinal && f.ordinal < first.response.ordinal &&
				settings["model"] == target && settings["effort"] == effort
		})
		observe("effective-model", applied, first.response, first.started)
		observe("result", first.result, second.result)
	}
	if key == "config.switch-model-between-turns" && first.result.ordinal < update.ordinal && ack.ordinal < second.request.ordinal {
		observe("between-turns", first.result, update, ack, second.request)
		if observed.ordinal < second.result.ordinal {
			observe("effective-model", observed, second.result)
		}
		observe("turn-results", first.result, second.result)
	}
}

func (facts codexFacts) observeEffort(key, thread string, start, opened codexFact, first, second codexTurnFacts, observe codexObservation) {
	initial := codexString(codexObject(start.params["config"])["model_reasoning_effort"])
	if initial == "" || opened.result["reasoningEffort"] != initial || first.answer() != "Ready" {
		return
	}
	if key == "config.select-effort-at-open" {
		observe("creation-effort", start, opened, first.message, first.result)
		return
	}
	update := facts.find("thread/settings/update", func(f codexFact) bool { return f.thread() == thread && codexString(f.params["effort"]) != "" })
	target := codexString(update.params["effort"])
	_, ack, observed := facts.settings(thread, "effort", target)
	if target != initial && first.result.ordinal < update.ordinal && ack.ordinal < second.request.ordinal &&
		observed.ordinal < second.request.ordinal && first.id != second.id && second.answer() == "Done" {
		observe("runtime-effort", opened, first.result, update, ack, observed, second.request, second.message, second.result)
	}
}

func (facts codexFacts) observeInterrupt(thread string, start codexFact, observe codexObservation) {
	turn := facts.execution(thread, start.ordinal, "interrupted")
	call := facts.find("turn/interrupt", func(f codexFact) bool { return f.sameTurn(thread, turn.id) })
	progress := facts.progress(thread, turn, call.ordinal)
	if progress.ordinal > 0 && call.ordinal < turn.result.ordinal {
		observe("progress", turn.started, progress, call)
		observe("interrupt", call, facts.response(call, "s2c"), turn.result)
	}
}

func (facts codexFacts) observeHistory(thread string, first, second codexTurnFacts, observe codexObservation) {
	detached := facts.find("thread/unsubscribe", func(f codexFact) bool { return f.thread() == thread && f.ordinal > second.result.ordinal })
	read := facts.find("thread/read", func(f codexFact) bool { return f.thread() == thread && f.ordinal > detached.ordinal })
	readBack := facts.response(read, "s2c")
	items := facts.find("thread/items/list", func(f codexFact) bool { return f.thread() == thread && f.ordinal > readBack.ordinal })
	results := facts.response(items, "s2c")
	if first.id == second.id || codexObject(readBack.result["thread"])["id"] != thread {
		return
	}
	observe("saved-session", first.message, first.result, second.message, second.result, detached, readBack)
	// AcceptAdmission compares the public items list to the four live messages.
	observe("ordered-messages", items, results)
	if facts.find("turn/start", func(f codexFact) bool { return f.ordinal > detached.ordinal }).ordinal == 0 {
		observe("read-only", detached, read, items, results)
	}
}

func (facts codexFacts) observeResume(key, thread string, start codexFact, first, second codexTurnFacts, observe codexObservation) {
	newInstructions := "WILLOW_RESUME_045"
	if key == "config.append-system-instruction-at-open" {
		marker := "CEDAR_OPEN_045"
		if strings.Contains(codexString(start.params["developerInstructions"]), marker) &&
			!strings.Contains(first.request.inputText(), marker) && first.answer() == marker {
			observe("open-instruction", start, first.request, first.message, first.result)
		}
		return
	}
	resumed := facts.find("thread/resume", func(f codexFact) bool {
		return f.thread() == thread && f.ordinal > first.result.ordinal && f.ordinal < second.request.ordinal
	})
	response := facts.response(resumed, "s2c")
	closed := facts.find("thread/unsubscribe", func(f codexFact) bool {
		return f.thread() == thread && first.result.ordinal > 0 && first.result.ordinal < f.ordinal && f.ordinal < resumed.ordinal
	})
	if first.id == second.id || codexObject(response.result["thread"])["id"] != thread || closed.ordinal == 0 {
		return
	}
	observe("same-session", start, closed, resumed, response)
	if key == "session.resume-with-context" {
		marker := "marble-river-617"
		if strings.Contains(first.request.inputText(), marker) && !strings.Contains(second.request.inputText(), marker) && second.answer() == marker {
			observe("continuation-result", first.request, second.request, second.message, second.result)
		}
	} else if first.answer() == "CEDAR_OPEN_045" && !strings.Contains(second.request.inputText(), newInstructions) &&
		strings.Contains(codexString(resumed.params["developerInstructions"]), newInstructions) && second.answer() == newInstructions {
		observe("resume-instruction", resumed, response, second.request, second.message, second.result)
	}
}

func codexCloseAssertions(key string, run runResult) ([]replay.BehaviorAssertion, error) {
	file, err := os.Open(filepath.Join(run.Output, "sdk", "deliveries.jsonl"))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	checks := map[string]string{"session-close": "sessionClosed"}
	if key == "session.stop-core" {
		checks = map[string]string{"core-stop": "coreResourcesReleasedOnce", "stop-once": "coreResourcesReleasedOnce", "post-stop-rejection": "postStopRejected"}
	}
	var assertions []replay.BehaviorAssertion
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 4096), 4<<20)
	for line := 1; scanner.Scan(); line++ {
		var receipt map[string]json.RawMessage
		if err := json.Unmarshal(scanner.Bytes(), &receipt); err != nil {
			return nil, err
		}
		for check, field := range checks {
			if string(receipt[field]) == "true" {
				assertions = append(assertions, replay.BehaviorAssertion{ID: check, ExecutionID: run.RunID, Observation: "sdk/deliveries.jsonl#" + strconv.Itoa(line) + "/" + field})
			}
		}
	}
	return assertions, scanner.Err()
}
