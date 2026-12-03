package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/mcp"
)

const (
	antigravityMCPTool   = "mcp_fixture_read_marker"
	antigravityMCPNonce  = "orchid-7"
	antigravityMCPMarker = "saffron 327"
)

type mcpScenario struct {
	approvalRequired bool
}

func antigravityMCPScenario(caseID string) *mcpScenario {
	switch caseID {
	case "SDK-CASE-007":
		return &mcpScenario{}
	case "SDK-CASE-039":
		return &mcpScenario{approvalRequired: true}
	default:
		return nil
	}
}

func (s *mcpScenario) expectedText() []string {
	if s.approvalRequired {
		return []string{antigravityMCPMarker, antigravityMCPMarker}
	}
	return []string{antigravityMCPMarker}
}

func (*mcpScenario) servers(project string) []mcp.Server {
	return []mcp.Server{{
		Name: "fixture", Transport: mcp.TransportStdio, Command: "node",
		Args: []string{filepath.Join(project, ".replay-mcp-fixture.mjs"), filepath.Join(project, ".replay-mcp-audit.json")},
	}}
}

func (s *mcpScenario) run(ctx context.Context, session agent.Session, stream agent.EventStream, out io.Writer, root string, prompts []string) error {
	for index, prompt := range prompts {
		first := index == 0
		if err := s.turn(ctx, session, stream, out, root, prompt, first); err != nil {
			return err
		}
	}
	return nil
}

func (s *mcpScenario) turn(ctx context.Context, session agent.Session, stream agent.EventStream, out io.Writer, root, prompt string, first bool) error {
	receipt, err := session.StartOrSteer(ctx, agent.Input{
		Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: prompt}}},
	})
	if err != nil {
		return err
	}
	if receipt.Result != agent.InputAppliedBestEffort || receipt.Acceptance.Sent == nil || !*receipt.Acceptance.Sent {
		return errors.New("antigravity MCP: did not send the prompt")
	}

	var text, resultText strings.Builder
	var toolID string
	var provider agent.ToolProvider
	var mcpRequest json.RawMessage
	var approvalOption string
	for {
		event, err := stream.Next(ctx)
		if err != nil {
			return err
		}
		if event.SessionID != session.ID() {
			return errors.New("antigravity MCP: event has the wrong session identity")
		}
		switch payload := event.Payload.(type) {
		case agent.MessageChunk:
			for _, block := range payload.Content {
				if block.Text != nil {
					text.WriteString(block.Text.Text)
					if !first || mcpRequest != nil {
						resultText.WriteString(block.Text.Text)
					}
				}
			}
		case agent.ToolCallPayload:
			input, _ := payload.RawInput.(map[string]any)
			if !first || mcpRequest != nil || payload.ToolName != antigravityMCPTool || payload.ID == "" ||
				event.ItemID != payload.ID || input["nonce"] != antigravityMCPNonce ||
				(toolID != "" && (payload.ID != toolID || payload.Provider != provider)) {
				return errors.New("antigravity MCP: unexpected tool call")
			}
			toolID, provider = payload.ID, payload.Provider
		case agent.InteractionRequestedPayload:
			if !first || toolID == "" || approvalOption != "" || mcpRequest != nil || payload.Request.ToolCallID != toolID {
				return errors.New("antigravity MCP: permission does not identify the pending root tool call")
			}
			approvalOption, err = approveAntigravityMCP(ctx, session, payload)
			if err != nil {
				return err
			}
		case agent.ToolResultPayload:
			if !first || toolID == "" || mcpRequest != nil || payload.ID != toolID || event.ItemID != toolID ||
				payload.ToolName != antigravityMCPTool || payload.Provider != provider || payload.Status != "completed" {
				return errors.New("antigravity MCP: unexpected tool result")
			}
			mcpRequest, err = antigravityMCPRequest(payload)
			if err != nil {
				return err
			}
		case agent.StateUpdatePayload:
			if payload.State == nil || *payload.State != agent.StateIdle {
				continue
			}
			if payload.Error != nil || payload.StopReason != "end_turn" || strings.TrimSpace(resultText.String()) != antigravityMCPMarker {
				return fmt.Errorf("antigravity MCP: unexpected prompt result %q (%s)", text.String(), payload.StopReason)
			}
			if first && (mcpRequest == nil || (s.approvalRequired && approvalOption == "")) {
				return errors.New("antigravity MCP: missing tool result or root approval")
			}
			var approvalID json.RawMessage
			if approvalOption != "" {
				approvalID, err = recordedAntigravityApproval(root, toolID, approvalOption)
				if err != nil {
					return err
				}
			}
			return json.NewEncoder(out).Encode(map[string]any{
				"sessionId": session.ID(), "stopReason": payload.StopReason, "text": text.String(),
				"toolCallId": toolID, "observedToolProvider": provider, "mcpRequest": mcpRequest, "approvalRequestId": approvalID,
			})
		}
	}
}

func approveAntigravityMCP(ctx context.Context, session agent.Session, payload agent.InteractionRequestedPayload) (string, error) {
	if payload.Request.ToolCallID == "" || !payload.Blocking || payload.Request.Kind != agent.InteractionPermission {
		return "", errors.New("antigravity MCP: expected a blocking permission request")
	}
	for _, option := range payload.Request.Options {
		if option.Kind != agent.PermissionAllow || option.Scope != agent.PermissionScopeOnce {
			continue
		}
		receipt, err := session.Answer(ctx, payload.Interaction, agent.PermissionAnswer{
			Outcome: agent.PermissionSelected, OptionID: option.OptionID,
		})
		if err != nil {
			return "", err
		}
		if receipt.Acceptance.Sent == nil || !*receipt.Acceptance.Sent {
			return "", errors.New("antigravity MCP: did not send the permission answer")
		}
		return option.OptionID, nil
	}
	return "", errors.New("antigravity MCP: request has no allow-once option")
}

func antigravityMCPRequest(payload agent.ToolResultPayload) (json.RawMessage, error) {
	if payload.RawOutput == nil {
		return nil, errors.New("antigravity MCP: missing tool output")
	}
	output, _ := (*payload.RawOutput).(string)
	var receipt struct {
		Request json.RawMessage
		Marker  string
	}
	var request struct {
		JSONRPC string
		ID      json.RawMessage
		Method  string
		Params  struct {
			Name      string
			Arguments map[string]any
		}
	}
	if err := json.Unmarshal([]byte(output), &receipt); err != nil || receipt.Marker != antigravityMCPMarker {
		return nil, errors.New("antigravity MCP: tool output omitted the fixture receipt")
	}
	if err := json.Unmarshal(receipt.Request, &request); err != nil || !antigravityRPCID(request.ID) ||
		request.JSONRPC != "2.0" || request.Method != "tools/call" || request.Params.Name != "read_marker" ||
		len(request.Params.Arguments) != 1 || request.Params.Arguments["nonce"] != antigravityMCPNonce {
		return nil, errors.New("antigravity MCP: fixture receipt omitted the original tools/call")
	}
	for _, block := range payload.Content {
		if block.Text != nil && block.Text.Text == output {
			return receipt.Request, nil
		}
	}
	return nil, errors.New("antigravity MCP: tool content omitted the matching MCP receipt")
}

func antigravityRPCID(id json.RawMessage) bool {
	var number int64
	var text string
	return (json.Unmarshal(id, &text) == nil && text != "") ||
		(string(id) != "null" && json.Unmarshal(id, &number) == nil)
}
