package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
	adapter "github.com/zoumo/agent-sdk-go/agent/antigravity"
	native "github.com/zoumo/agent-sdk-go/client/antigravity"
)

type antigravityPlan struct {
	CaseID                 string
	AuthMode               string `json:"authMode,omitempty"`
	Model                  string
	InitialModel           string
	ReasoningEffort        string
	Project                string
	Prompts                []string
	Scenario               antigravityContentAndForms
	ChildHistoryConnection string
}

func (plan antigravityPlan) authMethod() (string, error) {
	switch plan.AuthMode {
	case "":
		return "gemini-api-key", nil
	case "official-login":
		if plan.CaseID != "SDK-CASE-044" {
			return "", fmt.Errorf("antigravity: official-login authMode is unavailable for %q", plan.CaseID)
		}
		if plan.Model != "gemini-helium" {
			return "", fmt.Errorf("antigravity: official-login requires model %q, got %q", "gemini-helium", plan.Model)
		}
		return "", nil
	default:
		return "", fmt.Errorf("antigravity: unknown authMode %q", plan.AuthMode)
	}
}

func (plan antigravityPlan) coreConfig(limits native.Limits) (adapter.Config, error) {
	authMethod, err := plan.authMethod()
	if err != nil {
		return adapter.Config{}, err
	}
	return adapter.Config{AuthMethod: authMethod, Limits: limits}, nil
}

func antigravityModelResults(caseID string) []string {
	switch caseID {
	case "SDK-CASE-021":
		return []string{"ACP_MODEL_SELECTED"}
	case "SDK-CASE-022", "SDK-CASE-023", "SDK-CASE-027":
		return []string{"Ready", "Done"}
	case "SDK-CASE-024":
		return []string{"ACP_ACTIVE_TURN_DONE"}
	default:
		return nil
	}
}

func (plan antigravityPlan) openConfig() (agent.SessionConfig, error) {
	cfg := agent.SessionConfig{Model: plan.Model}
	switch plan.CaseID {
	case "SDK-CASE-022", "SDK-CASE-023", "SDK-CASE-024":
		if plan.InitialModel == "" || plan.InitialModel == plan.Model {
			return cfg, errors.New("antigravity: model-change case needs distinct initial and target models")
		}
		cfg.Model = plan.InitialModel
	case "SDK-CASE-027":
		cfg.Effort = plan.Scenario.Parameters.Effort
		target := plan.Scenario.Parameters.TargetEffort
		if cfg.Effort == "" || target == "" || cfg.Effort == target {
			return cfg, errors.New("antigravity: effort case needs distinct initial and target effort")
		}
	}
	return cfg, nil
}

func (plan antigravityPlan) transportLimits() native.Limits {
	if plan.CaseID == "SDK-CASE-024" {
		// Strict Replay delivers updates without the recorded delays. Leave room
		// for both bursts of the active turn while keeping the byte limit.
		return native.Limits{MaxPendingFrames: 512}
	}
	return native.Limits{}
}

func antigravityConfigTurns(
	ctx context.Context, plan antigravityPlan, session agent.Session, stream agent.EventStream, out io.Writer, root string, want []string,
) error {
	controller, ok := session.(agent.ConfigController)
	if !ok {
		return errors.New("antigravity: session lacks the configuration controller")
	}

	modelChange := agent.ConfigChange{ID: agent.ConfigModel, Value: plan.Model}
	for i, expected := range want {
		var onProgress func() error
		switch {
		case plan.CaseID == "SDK-CASE-022" && i == 0:
			if err := setAntigravityConfig(ctx, controller, out, "before-first-input", modelChange); err != nil {
				return err
			}
		case plan.CaseID == "SDK-CASE-023" && i == 1:
			if err := setAntigravityConfig(ctx, controller, out, "between-inputs", modelChange); err != nil {
				return err
			}
		case plan.CaseID == "SDK-CASE-024":
			onProgress = func() error {
				return setAntigravityConfig(ctx, controller, out, "after-progress-before-prompt-result", modelChange)
			}
		case plan.CaseID == "SDK-CASE-027" && i == 1:
			effortChange := agent.ConfigChange{ID: agent.ConfigEffort, Value: plan.Scenario.Parameters.TargetEffort}
			if err := setAntigravityConfig(ctx, controller, out, "between-inputs", effortChange); err != nil {
				return err
			}
		}
		if err := antigravityTurn(ctx, session, stream, out, plan.CaseID, plan.Project, plan.Prompts[i], expected, antigravityContentAndForms{}, onProgress, root); err != nil {
			return err
		}
	}
	return checkAntigravityConfigRecording(root, plan, session.ID(), out, len(want))
}

func setAntigravityConfig(
	ctx context.Context, controller agent.ConfigController, out io.Writer, phase string, change agent.ConfigChange,
) error {
	receipt, err := controller.SetConfig(ctx, change)
	accepted := receipt.Acceptance.NativeAccepted
	if receipt.Change != change || receipt.Acceptance.Sent == nil || !*receipt.Acceptance.Sent || accepted == nil {
		return errors.Join(errors.New("antigravity: config change lacks a native receipt"), err)
	}
	var rejection *native.RPCError
	if *accepted && err == nil {
		return json.NewEncoder(out).Encode(map[string]any{
			"configurationPhase": phase, "change": change, "nativeAccepted": true,
		})
	}
	if !*accepted && phase == "after-progress-before-prompt-result" &&
		agent.CodeOf(err) == agent.ErrorNativeRejected && errors.As(err, &rejection) {
		return json.NewEncoder(out).Encode(map[string]any{
			"configurationPhase": phase, "change": change, "nativeAccepted": false, "nativeErrorCode": rejection.Code,
		})
	}
	return errors.Join(errors.New("antigravity: config change was not accepted"), err)
}

func checkAntigravityActiveModelTurn(stopReason, text, expected string, appliedDuringTurn bool) error {
	if !appliedDuringTurn {
		return errors.New("antigravity: no prompt progress before the terminal result")
	}
	switch stopReason {
	case "end_turn":
		if parts := strings.Fields(text); len(parts) != 0 && parts[len(parts)-1] == expected {
			return nil
		}
		return fmt.Errorf("unexpected Antigravity turn text %q", text)
	case "max_tokens", "max_turn_requests", "refusal", cancelledStopReason:
		return nil
	default:
		return fmt.Errorf("unexpected Antigravity active model turn stop reason %q", stopReason)
	}
}
