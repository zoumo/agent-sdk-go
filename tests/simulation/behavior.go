package simulate

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/replay"
)

type behaviorObserver func(replay.BehaviorSelection, runResult) ([]replay.BehaviorAssertion, error)

var behaviorObservers = map[string]behaviorObserver{}

func init() { registerBehaviorObserver("codex", observeCodexBehavior) }

// A provider can register a collector in its own file. Registration runs
// during package initialization, before concurrent simulations start.
func registerBehaviorObserver(provider string, observe behaviorObserver) {
	if provider == "" || observe == nil || behaviorObservers[provider] != nil {
		panic("invalid or duplicate behavior observer for " + provider)
	}
	behaviorObservers[provider] = observe
}

func observeBehavior(selected replay.BehaviorSelection, revision string, run runResult, complete bool) (replay.BehaviorEvidence, error) {
	evidence := replay.BehaviorEvidence{
		BehaviorIdentity: selected.BehaviorIdentity,
		SDKRevision:      revision, Material: run.Material.identity(), ExecutionID: run.RunID, Complete: complete,
	}
	if run.RunID == "" {
		return evidence, nil
	}
	assertions, err := readDriverAssertions(selected, run)
	if errors.Is(err, os.ErrNotExist) {
		err = nil
		if observe := behaviorObservers[selected.Provider]; observe != nil {
			assertions, err = observe(selected, run)
		}
	}
	evidence.Assertions = assertions
	return evidence, err
}

func readDriverAssertions(selected replay.BehaviorSelection, run runResult) ([]replay.BehaviorAssertion, error) {
	var entries []struct {
		replay.BehaviorRef
		ID          string `json:"id"`
		Observation string `json:"observation"`
	}
	err := readJSON(filepath.Join(run.Output, "sdk", "behavior-assertions.json"), &entries)
	if err != nil {
		return nil, err
	}
	var assertions []replay.BehaviorAssertion
	for _, entry := range entries {
		if entry.BehaviorRef == selected.BehaviorRef {
			assertions = append(assertions, replay.BehaviorAssertion{
				ID: entry.ID, ExecutionID: run.RunID, Observation: entry.Observation,
			})
		}
	}
	return assertions, nil
}

func observeCodexBehavior(selected replay.BehaviorSelection, run runResult) ([]replay.BehaviorAssertion, error) {
	if selected.Case != "tools.call-external-mcp" {
		return nil, nil
	}
	file, err := os.Open(filepath.Join(run.Output, "sdk", "deliveries.jsonl"))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return readMCPAssertions(file, run.RunID)
}

func readMCPAssertions(events io.Reader, executionID string) ([]replay.BehaviorAssertion, error) {
	var assertions []replay.BehaviorAssertion
	observe := func(id, eventID string) {
		assertions = append(assertions, replay.BehaviorAssertion{
			ID: id, ExecutionID: executionID, Observation: "sdk/deliveries.jsonl#eventId=" + eventID,
		})
	}
	decoder := json.NewDecoder(events)
	var user, call, token, sessionID, turnID string
	for {
		var event agent.Event
		if err := decoder.Decode(&event); err != nil {
			if errors.Is(err, io.EOF) {
				return assertions, nil
			}
			return assertions, err
		}
		meta, _ := event.Meta["codex"].(map[string]any)
		turn, _ := meta["turnId"].(string)
		if event.EventID == "" || event.SessionID == "" || turn == "" {
			continue
		}
		if message, ok := event.Payload.(agent.UserMessage); ok && sessionID == "" {
			user, sessionID, turnID = behaviorText(message.Content), event.SessionID, turn
		}
		if event.SessionID != sessionID || turn != turnID {
			continue
		}
		switch payload := event.Payload.(type) {
		case agent.ToolCallPayload:
			if call == "" && payload.ID != "" && payload.Provider == "mcp:admission_fixture" && payload.ToolName == "replay_token" {
				call = payload.ID
				observe("tool-call", event.EventID)
			}
		case agent.ToolResultPayload:
			if call == "" || token != "" || payload.ID != call || payload.Provider != "mcp:admission_fixture" ||
				payload.ToolName != "replay_token" || payload.Status != "completed" || payload.RawOutput == nil {
				continue
			}
			raw, err := json.Marshal(*payload.RawOutput)
			if err != nil {
				return assertions, err
			}
			var result struct{ Content []struct{ Type, Text string } }
			if err := json.Unmarshal(raw, &result); err != nil {
				return assertions, err
			}
			if len(result.Content) > 0 && result.Content[0].Type == "text" {
				value := result.Content[0].Text
				suffix, ok := strings.CutPrefix(value, "REPLAY_MCP_")
				if ok && len(suffix) == 64 && !strings.ContainsFunc(suffix, func(r rune) bool {
					return !strings.ContainsRune("0123456789abcdef", r)
				}) {
					token = value
					observe("tool-result", event.EventID)
				}
			}
		case agent.AgentMessage:
			if token != "" && user != "" && !strings.Contains(user, token) && strings.Contains(behaviorText(payload.Content), token) {
				observe("execution-result", event.EventID)
				return assertions, nil
			}
		}
	}
}

func behaviorText(content []agent.ContentBlock) string {
	var text strings.Builder
	for _, block := range content {
		if block.Text != nil {
			text.WriteString(block.Text.Text)
		}
	}
	return text.String()
}
