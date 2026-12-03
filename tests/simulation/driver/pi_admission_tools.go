package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
)

var piMCPToken = regexp.MustCompile("^replay-[a-f0-9]{32}$")

const piMCPTokenTool = "mcp__fixture__replay_token"

type piTurn struct {
	calls   []agent.ToolCallPayload
	results []agent.ToolResultPayload
}

func (f piAdmissionFlow) runMain(code string, session agent.Session, stream agent.EventStream) error {
	prompts := f.plan.Prompts[:1]
	if code == "043" {
		prompts = f.plan.Prompts
	}
	for index, prompt := range prompts {
		turn := piTurn{}
		reply, err := f.turn(session, stream, prompt, func(event agent.Event) error {
			return turn.observeTool(event)
		})
		if err != nil {
			return err
		}
		switch code {
		case "006":
			content := "total=18\n"
			if exact := f.plan.Scenario.Parameters.FileContent; exact != nil {
				content = *exact
			}
			if err := turn.files(content); err != nil {
				return err
			}
		case "043":
			if strings.TrimSpace(reply) != []string{"quartz", "indigo"}[index] {
				return errors.New("Pi reply differed from the saved-history stimulus")
			}
		case "044":
			if ack := strings.TrimSpace(reply); ack != "Ready" && ack != "Ready." {
				return errors.New("Pi did not acknowledge the continuation stimulus")
			}
		case "045":
			if strings.TrimSpace(reply) != "CEDAR_OPEN_045" {
				return errors.New("Pi open turn did not use the appended instruction")
			}
		case "046", "047":
			if err := turn.mcp(prompt, reply); err != nil {
				return err
			}
		}
	}
	return nil
}

func (f piAdmissionFlow) turn(session agent.Session, stream agent.EventStream, prompt string, observe func(agent.Event) error) (string, error) {
	if err := piBegin(f.ctx, session, prompt); err != nil {
		return "", err
	}
	reply := ""
	for {
		event, err := stream.Next(f.ctx)
		if err != nil {
			return "", err
		}
		if event.SessionID != session.ID() {
			return "", errors.New("Pi event identifies a different session")
		}
		if err := f.output.Encode(event); err != nil {
			return "", err
		}
		if observe != nil {
			if err := observe(event); err != nil {
				return "", err
			}
		}
		switch payload := event.Payload.(type) {
		case agent.AgentMessage:
			reply = piText(payload.Content)
		case agent.SessionErrorPayload:
			return "", fmt.Errorf("Pi execution reported %s", payload.Reason)
		case agent.StateUpdatePayload:
			if payload.State != nil && *payload.State == agent.StateIdle {
				if payload.Error != nil || payload.StopReason != "stop" || strings.TrimSpace(reply) == "" {
					return "", errors.New("Pi task did not complete with an assistant reply")
				}
				return reply, nil
			}
		}
	}
}

func (t *piTurn) observeTool(event agent.Event) error {
	switch payload := event.Payload.(type) {
	case agent.ToolCallPayload:
		t.calls = append(t.calls, payload)
	case agent.ToolResultPayload:
		t.results = append(t.results, payload)
	case agent.InteractionRequestedPayload:
		return errors.New("Pi requested an unexpected interaction")
	}
	return nil
}

func toolInput(call agent.ToolCallPayload, expected map[string]string) bool {
	raw, ok := call.RawInput.(json.RawMessage)
	if !ok {
		return false
	}
	var args map[string]string
	if json.Unmarshal(raw, &args) != nil || len(args) != len(expected) {
		return false
	}
	for key, value := range expected {
		if args[key] != value {
			return false
		}
	}
	return true
}

func (t piTurn) matched(index int, tool string, provider agent.ToolProvider, status string) bool {
	call, result := t.calls[index], t.results[index]
	return call.ID != "" && result.ID == call.ID && call.Provider == provider && result.Provider == provider &&
		call.ToolName == tool && result.ToolName == tool && result.Status == status
}

func (t piTurn) files(content string) error {
	if len(t.calls) != 2 || len(t.results) != 2 || !t.matched(0, "read", agent.ToolProviderAgent, "completed") ||
		!t.matched(1, "write", agent.ToolProviderAgent, "completed") || t.calls[0].ID == t.calls[1].ID ||
		!toolInput(t.calls[0], map[string]string{"path": "numbers.txt"}) ||
		!toolInput(t.calls[1], map[string]string{"path": "summary.txt", "content": content}) {
		return errors.New("Pi did not complete and match the two file tool calls")
	}
	return nil
}

func piToolResultText(result agent.ToolResultPayload) string {
	if result.RawOutput == nil {
		return ""
	}
	raw, ok := (*result.RawOutput).(json.RawMessage)
	if !ok {
		return ""
	}
	var output struct {
		Content []struct{ Type, Text string }
	}
	if json.Unmarshal(raw, &output) != nil {
		return ""
	}
	var text strings.Builder
	for _, block := range output.Content {
		if block.Type == "text" {
			text.WriteString(block.Text)
		}
	}
	return text.String()
}

func (t piTurn) mcp(prompt, reply string) error {
	if len(t.calls) != 1 || len(t.results) != 1 || !t.matched(0, piMCPTokenTool, agent.ToolProviderMCP, "completed") ||
		!toolInput(t.calls[0], map[string]string{}) {
		return errors.New("Pi did not observe the matching external MCP call and result")
	}
	token := strings.TrimSpace(piToolResultText(t.results[0]))
	if !piMCPToken.MatchString(token) || strings.Contains(prompt, token) || !strings.Contains(reply, token) {
		return errors.New("Pi task result did not use the controlled MCP result")
	}
	return nil
}
