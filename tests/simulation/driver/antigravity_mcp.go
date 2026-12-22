package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/mcp"
)

const (
	antigravityMCPTool           = "mcp_fixture_read_marker"
	antigravityMCPNonce          = "orchid-7"
	antigravityMCPMarker         = "saffron 327"
	antigravityModernMCPProtocol = "2026-07-28"
)

type mcpScenario struct {
	approvalRequired bool
	transport        mcp.Transport
}

func antigravityMCPScenario(caseID string) *mcpScenario {
	switch caseID {
	case "SDK-CASE-007":
		return &mcpScenario{}
	case "SDK-CASE-039":
		return &mcpScenario{approvalRequired: true}
	case "SDK-CASE-046":
		return &mcpScenario{transport: mcp.TransportStdio}
	case "SDK-CASE-047":
		return &mcpScenario{transport: mcp.TransportHTTP}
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

func (s *mcpScenario) servers(project, root string) ([]mcp.Server, error) {
	if s.transport == mcp.TransportHTTP {
		address, err := recordedAntigravityMCPURL(root)
		if err != nil {
			return nil, err
		}
		return []mcp.Server{{Name: "fixture", Transport: mcp.TransportHTTP, URL: address}}, nil
	}
	args := []string{filepath.Join(project, ".replay-mcp-fixture.mjs"), filepath.Join(project, ".replay-mcp-audit.json")}
	if s.transport == mcp.TransportStdio {
		args = append(args, "replay-token")
	}
	return []mcp.Server{{Name: "fixture", Transport: mcp.TransportStdio, Command: "node", Args: args}}, nil
}

// Replay must send the sealed URL. Only the live driver listens on it.
func recordedAntigravityMCPURL(root string) (string, error) {
	var address string
	err := readAntigravityRecording(root, func(frame antigravityRecordingFrame) error {
		if frame.Direction != "c2s" || frame.Wire.Method != "session/new" {
			return nil
		}
		var params struct {
			Servers []struct {
				Name string
				Type string
				URL  string
			} `json:"mcpServers"`
		}
		if err := json.Unmarshal(frame.Wire.Params, &params); err != nil {
			return err
		}
		if address != "" || len(params.Servers) != 1 || params.Servers[0].Name != "fixture" || params.Servers[0].Type != "http" {
			return errors.New("antigravity MCP: expected one HTTP fixture configuration")
		}
		address = params.Servers[0].URL
		return nil
	})
	if err != nil {
		return "", err
	}
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" ||
		u.Path != "/mcp" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("antigravity MCP: invalid recorded loopback fixture URL")
	}
	return address, nil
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
	if receipt.Result != agent.InputApplied || receipt.Acceptance.Sent == nil || !*receipt.Acceptance.Sent {
		return errors.New("antigravity MCP: did not send the prompt")
	}

	var text, resultText strings.Builder
	var toolID string
	var provider agent.ToolProvider
	var mcpRequest json.RawMessage
	var mcpEvidence json.RawMessage
	var approvalOption string
	var toolName string
	marker := antigravityMCPMarker
	name := antigravityMCPTool
	fixtureTool := "read_marker"
	if s.transport != "" {
		name = "mcp_fixture_replay_token"
		fixtureTool = "replay_token"
	}
	for {
		event, err := stream.Next(ctx)
		if err != nil {
			return err
		}
		if event.SessionID != session.ID() {
			return errors.New("antigravity MCP: event has the wrong session identity")
		}
		if s.transport != "" && (event.Type() == agent.EventAgentToolCall || event.Type() == agent.EventAgentToolResult) {
			if err := json.NewEncoder(out).Encode(event); err != nil {
				return err
			}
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
			identityMatches := payload.ToolName == name
			if payload.ToolName == "call_mcp_tool" {
				identityMatches = payload.Provider == agent.ToolProvider("mcp:fixture") &&
					input["ServerName"] == "fixture" && input["ToolName"] == fixtureTool
				input, _ = input["Arguments"].(map[string]any)
				identityMatches = identityMatches && input != nil
			}
			if !first || mcpRequest != nil || !identityMatches || payload.ToolCallID == "" ||
				event.ItemID == "" || !s.matchesCall(input) ||
				(toolID != "" && (payload.ToolCallID != toolID || payload.ToolName != toolName || payload.Provider != provider)) {
				return errors.New("antigravity MCP: unexpected tool call")
			}
			toolID, toolName, provider = payload.ToolCallID, payload.ToolName, payload.Provider
		case agent.InteractionRequestedPayload:
			if !first || toolID == "" || approvalOption != "" || mcpRequest != nil || payload.Request.ToolCallID != toolID {
				return errors.New("antigravity MCP: permission does not identify the pending root tool call")
			}
			approvalOption, err = approveAntigravityMCP(ctx, session, payload)
			if err != nil {
				return err
			}
		case agent.ToolResultPayload:
			if !first || toolID == "" || mcpRequest != nil || payload.ToolCallID != toolID || event.ItemID == "" ||
				payload.ToolName != toolName || payload.Provider != provider || payload.Status != "completed" {
				return errors.New("antigravity MCP: unexpected tool result")
			}
			mcpRequest, marker, mcpEvidence, err = s.toolReceipt(payload)
			if err != nil {
				return err
			}
		case agent.StateUpdatePayload:
			if payload.State != agent.StateIdle {
				continue
			}
			answer := strings.TrimSpace(resultText.String())
			markerReturned := answer == marker
			if s.transport != "" {
				markerReturned = strings.Contains(answer, marker) && !strings.Contains(prompt, marker)
			}
			if payload.Error != nil || payload.StopReason != "end_turn" || !markerReturned {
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
			if err := json.NewEncoder(out).Encode(map[string]any{
				"sessionId": session.ID(), "stopReason": payload.StopReason, "text": text.String(),
				"toolCallId": toolID, "observedToolProvider": provider, "mcpRequest": mcpRequest, "approvalRequestId": approvalID,
				"mcpTransport": s.transport, "mcpEvidence": mcpEvidence,
			}); err != nil {
				return err
			}
			if s.transport != "" {
				return writeAntigravityChecks(out, "tool-call", "tool-result", "execution-result")
			}
			if first {
				if s.approvalRequired {
					return writeAntigravityChecks(out, "origin", "answer", "result")
				}
				return writeAntigravityChecks(out, "native-request", "answer", "outcome")
			}
			return nil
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

var replayTokenPattern = regexp.MustCompile(`^REPLAY_[0-9a-f]{32}$`)

func (s *mcpScenario) matchesCall(input map[string]any) bool {
	if s.transport != "" {
		// ACP can add its display summary even when the MCP arguments are empty.
		_, summary := input["toolSummary"].(string)
		return len(input) == 0 || (len(input) == 1 && summary)
	}
	return input["nonce"] == antigravityMCPNonce
}

func (s *mcpScenario) toolReceipt(payload agent.ToolResultPayload) (json.RawMessage, string, json.RawMessage, error) {
	if payload.RawOutput == nil {
		return nil, "", nil, errors.New("antigravity MCP: missing tool output")
	}
	output, _ := (*payload.RawOutput).(string)
	var receipt struct {
		Request   json.RawMessage
		Marker    string
		Transport mcp.Transport
		Evidence  *struct {
			ProtocolVersion      string        `json:"protocolVersion"`
			Transport            mcp.Transport `json:"transport"`
			FirstMethod          string        `json:"firstMethod"`
			FirstProtocolVersion string        `json:"firstProtocolVersion"`
			CallProtocolVersion  string        `json:"callProtocolVersion"`
			Marker               string        `json:"marker"`
		}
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
	if err := json.Unmarshal([]byte(output), &receipt); err != nil {
		return nil, "", nil, errors.New("antigravity MCP: missing fixture receipt")
	}
	toolName := "read_marker"
	if s.transport != "" {
		toolName = "replay_token"
		if receipt.Transport != s.transport || !replayTokenPattern.MatchString(receipt.Marker) {
			return nil, "", nil, errors.New("antigravity MCP: fixture receipt has the wrong token or transport")
		}
	} else if receipt.Marker != antigravityMCPMarker {
		return nil, "", nil, errors.New("antigravity MCP: fixture receipt has the wrong marker")
	}
	if err := json.Unmarshal(receipt.Request, &request); err != nil || !antigravityRPCID(request.ID) ||
		request.JSONRPC != "2.0" || request.Method != "tools/call" || request.Params.Name != toolName {
		return nil, "", nil, errors.New("antigravity MCP: fixture receipt omitted the original tools/call")
	}
	args := request.Params.Arguments
	if (s.transport != "" && len(args) != 0) ||
		(s.transport == "" && (len(args) != 1 || args["nonce"] != antigravityMCPNonce)) {
		return nil, "", nil, errors.New("antigravity MCP: fixture receipt omitted the original tools/call")
	}
	var evidence json.RawMessage
	if receipt.Evidence != nil {
		if receipt.Evidence.ProtocolVersion != antigravityModernMCPProtocol ||
			receipt.Evidence.Transport != receipt.Transport || receipt.Evidence.Marker != receipt.Marker ||
			receipt.Evidence.FirstMethod == "" || receipt.Evidence.FirstMethod == "initialize" ||
			receipt.Evidence.FirstProtocolVersion != antigravityModernMCPProtocol ||
			receipt.Evidence.CallProtocolVersion != antigravityModernMCPProtocol {
			return nil, "", nil, errors.New("antigravity MCP: fixture receipt evidence is not a modern protocol call")
		}
		var err error
		evidence, err = json.Marshal(receipt.Evidence)
		if err != nil {
			return nil, "", nil, err
		}
	}
	for _, block := range payload.Content {
		if block.Text != nil && block.Text.Text == output {
			return receipt.Request, receipt.Marker, evidence, nil
		}
	}
	return nil, "", nil, errors.New("antigravity MCP: tool content omitted the matching MCP receipt")
}

func antigravityRPCID(id json.RawMessage) bool {
	var number int64
	var text string
	return (json.Unmarshal(id, &text) == nil && text != "") ||
		(string(id) != "null" && json.Unmarshal(id, &number) == nil)
}
