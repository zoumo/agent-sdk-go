package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
)

const antigravityApprovalCommand = "printf 'ACP_CMD_%s' 'APPROVED_06'"

func antigravityAllowCommand(ctx context.Context, w antigravityWorkflow) error {
	return antigravityCommandTurn(ctx, w, agent.PermissionAllow, "approved.txt")
}

func antigravityDenyCommand(ctx context.Context, w antigravityWorkflow) error {
	return antigravityCommandTurn(ctx, w, agent.PermissionReject, "denied.txt")
}

func antigravityCommandTurn(ctx context.Context, w antigravityWorkflow, decision agent.PermissionOptionKind, target string) error {
	if err := w.submit(ctx, 0); err != nil {
		return err
	}
	var answer strings.Builder
	var callID, command, optionID string
	var request agent.InteractionRef
	var receipt json.RawMessage
	var result *agent.ToolResultPayload
	for {
		event, err := w.next(ctx)
		if err != nil {
			return err
		}
		switch payload := event.Payload.(type) {
		case agent.ToolCallPayload:
			input, _ := payload.RawInput.(map[string]any)
			requested, _ := input["CommandLine"].(string)
			if payload.Kind != agent.ToolKindExecute || payload.ToolName != "run_command" ||
				payload.ToolCallID == "" || event.ItemID == "" || result != nil ||
				(callID != "" && (callID != payload.ToolCallID || command != requested)) {
				return errors.New("antigravity: unexpected command tool call")
			}
			if w.commandMarker != "" && requested != antigravityApprovalCommand ||
				w.commandMarker == "" && !strings.Contains(requested, target) {
				return errors.New("antigravity: native tool did not request the expected command")
			}
			callID, command = payload.ToolCallID, requested
		case agent.InteractionRequestedPayload:
			if request != "" || callID == "" || payload.Request.ToolCallID != callID ||
				!payload.Blocking || payload.Request.Kind != agent.InteractionPermission || payload.Interaction == "" {
				return errors.New("antigravity: permission does not refer to the pending command")
			}
			request = payload.Interaction
			optionID, err = answerAntigravityPermission(ctx, w.session, payload, decision)
			if err != nil {
				return err
			}
			receipt, err = recordedAntigravityApproval(w.root, callID, optionID)
			if err != nil {
				return err
			}
		case agent.ToolResultPayload:
			if request == "" || result != nil || payload.ToolCallID != callID || event.ItemID == "" ||
				payload.ToolName != "run_command" || payload.Kind != agent.ToolKindExecute {
				return errors.New("antigravity: terminal tool result does not refer to the approved or denied command")
			}
			if err := checkAntigravityCommandResult(payload, decision, w.commandMarker); err != nil {
				return err
			}
			result = &payload
			answer.Reset()
		case agent.MessageChunk:
			appendAntigravityText(&answer, payload.Content)
		case agent.StateUpdatePayload:
			if payload.State == nil || *payload.State != agent.StateIdle {
				continue
			}
			text := strings.TrimSpace(answer.String())
			if payload.Error != nil || payload.StopReason != "end_turn" || result == nil {
				return errors.New("antigravity: task ended without a matching permission and command result")
			}
			if decision == agent.PermissionAllow {
				expected := w.commandMarker
				if expected == "" {
					expected = "APPROVED"
				}
				if strings.Contains(w.prompts[0], expected) && w.commandMarker != "" || text != expected {
					return fmt.Errorf("antigravity: task result does not use the command output: %q", text)
				}
			}
			if err := json.NewEncoder(w.out).Encode(map[string]any{
				"commandApproval": map[string]any{
					"command": command, "cwd": w.project, "toolCallId": callID, "sessionId": w.session.ID(),
					"interaction": request, "approvalRequestId": receipt, "optionId": optionID, "decision": decision,
					"status": result.Status, "output": result.RawOutput, "marker": w.commandMarker,
					"text": text, "stopReason": payload.StopReason,
				},
			}); err != nil {
				return err
			}
			if decision == agent.PermissionReject {
				return writeAntigravityChecks(w.out, "request", "deny", "outcome")
			}
			if w.commandMarker != "" {
				return writeAntigravityChecks(w.out, "request", "allow", "command-result", "task-result")
			}
			return nil
		}
	}
}

func answerAntigravityPermission(ctx context.Context, session agent.Session, payload agent.InteractionRequestedPayload, decision agent.PermissionOptionKind) (string, error) {
	for _, option := range payload.Request.Options {
		if option.Kind != decision || option.Scope != agent.PermissionScopeOnce {
			continue
		}
		receipt, err := session.Answer(ctx, payload.Interaction, agent.PermissionAnswer{
			Outcome: agent.PermissionSelected, OptionID: option.OptionID,
		})
		if err != nil {
			return "", err
		}
		if receipt.Acceptance.Sent != nil && *receipt.Acceptance.Sent {
			return option.OptionID, nil
		}
		return "", errors.New("antigravity: permission answer was not sent")
	}
	return "", errors.New("antigravity: permission request omitted the expected once option")
}

func checkAntigravityCommandResult(result agent.ToolResultPayload, decision agent.PermissionOptionKind, marker string) error {
	if result.RawOutput == nil {
		return errors.New("antigravity: command tool omitted its native result")
	}
	if decision == agent.PermissionReject {
		if (result.Status == "declined" || result.Status == "failed") &&
			strings.Contains(fileToolText(result.RawOutput), "user denied permission to run command") {
			return nil
		}
		return errors.New("antigravity: native result did not confirm command denial")
	}
	raw, err := json.Marshal(*result.RawOutput)
	if err != nil {
		return err
	}
	var output struct {
		ExitCode *int `json:"exit_code"`
		Output   string
	}
	if err := json.Unmarshal(raw, &output); err != nil {
		return err
	}
	if result.Status != "completed" || output.ExitCode == nil || *output.ExitCode != 0 ||
		marker != "" && !strings.Contains(output.Output, marker) {
		return errors.New("antigravity: approved command did not return a successful result with the expected output")
	}
	return nil
}
