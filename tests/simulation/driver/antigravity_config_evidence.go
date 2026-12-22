package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

type antigravityConfigStep struct {
	ID            string `json:"id"`
	Value         string `json:"value"`
	FinishedTurns int    `json:"finishedTurns"`
	Model         string `json:"model,omitempty"`
}

func checkAntigravityConfigRecording(root string, plan antigravityPlan, sessionID string, out io.Writer, turns int) error {
	var checks []string
	var steps []antigravityConfigStep
	switch plan.CaseID {
	case "SDK-CASE-024":
		return writeAntigravityChecks(out, "active-request", "outcome", "current-result")
	case "SDK-CASE-021":
		steps = []antigravityConfigStep{{ID: "model", Value: plan.Model}}
		checks = []string{"request", "observed", "result"}
	case "SDK-CASE-022", "SDK-CASE-023":
		steps = []antigravityConfigStep{{ID: "model", Value: plan.InitialModel}, {ID: "model", Value: plan.Model}}
		if plan.CaseID == "SDK-CASE-022" {
			checks = []string{"before-input", "effective-model", "result"}
		} else {
			steps[1].FinishedTurns = 1
			checks = []string{"between-turns", "effective-model", "turn-results"}
		}
	case "SDK-CASE-027":
		steps = []antigravityConfigStep{
			{ID: "model", Value: plan.Model},
			{ID: "thought_level", Value: plan.Scenario.Parameters.Effort, Model: plan.Model},
			{ID: "thought_level", Value: plan.Scenario.Parameters.TargetEffort, Model: plan.Model, FinishedTurns: 1},
		}
		checks = []string{"creation-effort", "runtime-effort"}
	default:
		return nil
	}
	var pendingConfig, pendingPrompt string
	applied, finished := 0, 0
	receipts := make([]string, 0, len(steps))
	err := readAntigravityRecording(root, func(frame antigravityRecordingFrame) error {
		id := string(frame.Wire.ID)
		if frame.Direction == "c2s" {
			switch frame.Wire.Method {
			case "session/set_config_option":
				var req struct{ SessionID, ConfigID, Value string }
				if err := json.Unmarshal(frame.Wire.Params, &req); err != nil {
					return err
				}
				if pendingConfig != "" || pendingPrompt != "" || applied >= len(steps) || req.SessionID != sessionID {
					return errors.New("antigravity: configuration write is outside the expected session phase")
				}
				step := steps[applied]
				if req.ConfigID != step.ID || req.Value != step.Value || step.FinishedTurns != finished {
					return fmt.Errorf("antigravity: unexpected configuration before turn %d", finished+1)
				}
				pendingConfig = id
			case "session/prompt":
				if pendingConfig != "" || pendingPrompt != "" ||
					(applied < len(steps) && steps[applied].FinishedTurns == finished) {
					return errors.New("antigravity: prompt preceded configuration acknowledgement")
				}
				pendingPrompt = id
			}
			return nil
		}
		if frame.Direction != "s2c" || frame.Wire.Method != "" || id == "" || frame.Wire.Result == nil {
			return nil
		}
		switch id {
		case pendingConfig:
			step := steps[applied]
			options := make(map[string]string)
			for _, option := range frame.Wire.Result.ConfigOptions {
				options[option.ID] = option.CurrentValue
			}
			if options[step.ID] != step.Value || step.Model != "" && options["model"] != step.Model {
				return fmt.Errorf("antigravity: native reply did not confirm %s=%s", step.ID, step.Value)
			}
			receipts = append(receipts, id)
			applied++
			pendingConfig = ""
		case pendingPrompt:
			if frame.Wire.Result.StopReason != "end_turn" {
				return errors.New("antigravity: unexpected native task terminal result")
			}
			finished++
			pendingPrompt = ""
		}
		return nil
	})
	if err != nil {
		return err
	}
	if applied != len(steps) || finished != turns || pendingConfig != "" || pendingPrompt != "" {
		return errors.New("antigravity: incomplete configuration or turn evidence")
	}
	if err := json.NewEncoder(out).Encode(map[string]any{
		"nativeConfigSteps": steps, "nativeConfigReplyIds": receipts, "nativeConfigSessionId": sessionID,
	}); err != nil {
		return err
	}
	return writeAntigravityChecks(out, checks...)
}
