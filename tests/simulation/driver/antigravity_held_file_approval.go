package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
)

func antigravityHeldFileApprovalTurn(ctx context.Context, session agent.Session, stream agent.EventStream, out io.Writer, project, prompt string) error {
	controller, ok := session.(agent.ConfigController)
	if !ok {
		return errors.New("antigravity: SDK config controller is unavailable")
	}
	if err := startAntigravityTurn(ctx, session, antigravityInput(prompt)); err != nil {
		return err
	}

	target := filepath.Join(project, "numbers.txt")
	var callID string
	var approval *agent.InteractionRequestedPayload
	var controlAccepted, readComplete bool
	for {
		event, err := stream.Next(ctx)
		if err != nil {
			return err
		}
		if event.SessionID != session.ID() {
			return errors.New("antigravity: event has the wrong session identity")
		}
		switch payload := event.Payload.(type) {
		case agent.ToolCallPayload:
			input, _ := payload.RawInput.(map[string]any)
			path, _ := input["Path"].(string)
			if payload.ToolName != "read_file" || payload.Kind != agent.ToolKindRead || payload.Provider != agent.ToolProviderAgent ||
				payload.ToolCallID == "" || (callID != "" && payload.ToolCallID != callID) || !antigravityPathMatches(path, target) {
				return errors.New("antigravity: unexpected native file read")
			}
			callID = payload.ToolCallID
		case agent.InteractionRequestedPayload:
			if approval != nil || callID == "" || payload.Interaction == "" || !payload.Blocking ||
				payload.Request.Kind != agent.InteractionPermission || payload.Request.ToolCallID != callID {
				return errors.New("antigravity: held approval does not refer to the original native read")
			}
			approval = &payload
			if err := setAntigravityHeldEffort(ctx, controller, "high"); err != nil {
				return err
			}
		case agent.ConfigOptionUpdatePayload:
			if approval == nil || controlAccepted || !slices.ContainsFunc(payload.ConfigOptions, func(option agent.ConfigOption) bool {
				return option.ID == "thought_level" && option.CurrentValue == "high"
			}) {
				continue
			}
			// The event from the first change must arrive before this control request.
			if err := setAntigravityHeldEffort(ctx, controller, "medium"); err != nil {
				return err
			}
			controlAccepted = true
			if err := answerAntigravity(ctx, session, "SDK-CASE-012", *approval, nil); err != nil {
				return err
			}
		case agent.ToolResultPayload:
			if !controlAccepted || readComplete || payload.ToolCallID != callID || payload.ToolName != "read_file" ||
				payload.Status != "completed" || payload.RawOutput == nil {
				return errors.New("antigravity: the original file read did not complete after the answer")
			}
			result, _ := (*payload.RawOutput).(string)
			if !strings.Contains(result, "1: 7\n2: 11") && strings.TrimSpace(result) != "Showing lines 1-2 of 2\n7\n11" {
				return errors.New("antigravity: the file read did not return the two fixture integers")
			}
			readComplete = true
		case agent.StateUpdatePayload:
			if payload.State != agent.StateIdle {
				continue
			}
			if !readComplete || payload.StopReason != "end_turn" || payload.Error != nil {
				return errors.New("antigravity: held approval did not finish normally")
			}
			return json.NewEncoder(out).Encode(map[string]any{
				"sessionId": session.ID(), "stopReason": payload.StopReason, "toolCallId": callID,
				"heldEvent": "thought_level=high", "controlAccepted": "thought_level=medium", "answered": true,
			})
		}
	}
}

func setAntigravityHeldEffort(ctx context.Context, controller agent.ConfigController, value string) error {
	change := agent.ConfigChange{ID: agent.ConfigEffort, Value: value}
	receipt, err := controller.SetConfig(ctx, change)
	if err != nil {
		return err
	}
	if receipt.Change != change || receipt.Acceptance.Sent == nil || !*receipt.Acceptance.Sent ||
		receipt.Acceptance.NativeAccepted == nil || !*receipt.Acceptance.NativeAccepted {
		return errors.New("antigravity: did not observe the corresponding effort control receipt")
	}
	return nil
}
