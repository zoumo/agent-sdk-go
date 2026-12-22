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

func init() { registerBehaviorObserver("codex", observeCodexBehavior) }

func observeCodexBehavior(selected replay.BehaviorSelection, run runResult) ([]replay.BehaviorAssertion, error) {
	if !businessPassed(run.Business) || !run.Replay.passed(run.RunID) {
		return nil, nil
	}
	if selected.Case != "tools.call-external-mcp" {
		return readCodexBehaviorAssertions(selected, run)
	}
	file, err := os.Open(filepath.Join(run.Output, "sdk", "deliveries.jsonl"))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var plan struct{ Prompts []string }
	if err := readJSON(filepath.Join(run.Output, "sdk", "plan.json"), &plan); err != nil {
		return nil, err
	}
	return readMCPAssertions(file, run.RunID, strings.Join(plan.Prompts, "\n"))
}

func readMCPAssertions(events io.Reader, executionID, user string) ([]replay.BehaviorAssertion, error) {
	var assertions []replay.BehaviorAssertion
	observe := func(id, eventID string) {
		assertions = append(assertions, replay.BehaviorAssertion{
			ID: id, ExecutionID: executionID, Observation: "sdk/deliveries.jsonl#eventId=" + eventID,
		})
	}
	decoder := json.NewDecoder(events)
	var call, token, sessionID, turnID string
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
		if tool, ok := event.Payload.(agent.ToolCallPayload); ok && tool.Provider == "mcp:admission_fixture" && tool.ToolName == "replay_token" && sessionID == "" {
			sessionID, turnID = event.SessionID, turn
		}
		if event.SessionID != sessionID || turn != turnID {
			continue
		}
		switch payload := event.Payload.(type) {
		case agent.ToolCallPayload:
			if call == "" && payload.ToolCallID != "" && payload.Provider == "mcp:admission_fixture" && payload.ToolName == "replay_token" {
				call = payload.ToolCallID
				observe("tool-call", event.EventID)
			}
		case agent.ToolResultPayload:
			if call == "" || token != "" || payload.ToolCallID != call || payload.Provider != "mcp:admission_fixture" ||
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
