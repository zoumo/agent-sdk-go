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

var behaviorObservers = map[string]func(replay.BehaviorSelection, runResult) ([]replay.BehaviorAssertion, error){}

func registerBehaviorObserver(provider string, observer func(replay.BehaviorSelection, runResult) ([]replay.BehaviorAssertion, error)) {
	behaviorObservers[provider] = observer
}

func observeBehavior(selected replay.BehaviorSelection, revision string, run runResult, complete bool) (replay.BehaviorEvidence, error) {
	material := replay.BehaviorMaterialIdentity{
		ID: run.Material.ID, PlanSHA256: run.Material.PlanSHA256,
		ManifestSHA256: run.Material.ManifestSHA256, RecordingSHA256: run.Material.RecordingSHA256,
	}
	evidence := replay.BehaviorEvidence{
		BehaviorIdentity: selected.BehaviorIdentity,
		SDKRevision:      revision, Material: material, ExecutionID: run.RunID, Complete: complete,
	}
	if run.RunID != "" && selected.Provider == "codex" && selected.Case == "tools.call-external-mcp" {
		path := filepath.Join(run.Output, "sdk", "deliveries.jsonl")
		file, err := os.Open(path)
		if err != nil {
			return evidence, err
		}
		defer file.Close()
		evidence.Assertions, err = readMCPAssertions(file, run.RunID)
		if err != nil {
			return evidence, err
		}
	}
	if observe := behaviorObservers[selected.Provider]; observe != nil {
		var err error
		evidence.Assertions, err = observe(selected, run)
		if err != nil {
			return evidence, err
		}
	}
	return evidence, evidence.Check(selected, revision, material)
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
