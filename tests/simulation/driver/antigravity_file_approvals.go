package main

import (
	"errors"
	"path/filepath"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
)

func antigravityPermissionCase(caseID string) bool {
	switch caseID {
	case "SDK-CASE-008", "SDK-CASE-009", "SDK-CASE-010", "SDK-CASE-011", "SDK-CASE-012":
		return true
	default:
		return false
	}
}

type antigravityFileApproval struct {
	target  string
	content string
	allow   bool

	callID    string
	requested bool
	terminal  bool
}

func newAntigravityFileApproval(caseID, project string) *antigravityFileApproval {
	switch caseID {
	case "SDK-CASE-008":
		return &antigravityFileApproval{target: filepath.Join(project, "denied.txt"), content: "denied"}
	case "SDK-CASE-009":
		return &antigravityFileApproval{target: filepath.Join(project, "approved.txt"), content: "SYNTHETIC_APPROVED", allow: true}
	default:
		return nil
	}
}

func (a *antigravityFileApproval) observe(payload agent.Payload) error {
	if a == nil {
		return nil
	}
	switch event := payload.(type) {
	case agent.ToolCallPayload:
		if event.ToolName != "write_file" || event.Kind != agent.ToolKindEdit || event.Provider != agent.ToolProviderAgent ||
			event.ID == "" || (a.callID != "" && event.ID != a.callID) {
			return errors.New("antigravity: unexpected tool call during file approval")
		}
		input, _ := event.RawInput.(map[string]any)
		path, _ := input["Path"].(string)
		if path == "" {
			return errors.New("antigravity: native file tool omitted the target")
		}
		if !antigravityPathMatches(path, a.target) || input["Content"] != a.content || input["Overwrite"] != false {
			return errors.New("antigravity: file tool did not request the expected target and bytes")
		}
		a.callID = event.ID
	case agent.InteractionRequestedPayload:
		if a.requested || a.callID == "" || event.Interaction == "" || event.Request.Kind != agent.InteractionPermission || event.Request.ToolCallID != a.callID {
			return errors.New("antigravity: file approval does not reference the original native call")
		}
		a.requested = true
	case agent.ToolResultPayload:
		if !a.requested || a.terminal || event.ID != a.callID || event.ToolName != "write_file" {
			return errors.New("antigravity: file result does not reference the approved or rejected tool call")
		}
		if !a.resultMatchesDecision(event) {
			return errors.New("antigravity: unexpected terminal result after the file permission decision")
		}
		a.terminal = true
	}
	return nil
}

func (a *antigravityFileApproval) resultMatchesDecision(event agent.ToolResultPayload) bool {
	if a.allow {
		return event.Status == "completed"
	}
	if event.Status == "declined" {
		return true
	}
	if event.Status != "failed" || event.RawOutput == nil {
		return false
	}
	message, _ := (*event.RawOutput).(string)
	return strings.Contains(message, "user denied permission")
}

func (a *antigravityFileApproval) complete() error {
	if a != nil && (!a.requested || !a.terminal) {
		return errors.New("antigravity: file approval or its terminal tool result was missing")
	}
	return nil
}

func antigravityPathMatches(path, target string) bool {
	if !filepath.IsAbs(path) {
		path = filepath.Join(filepath.Dir(target), path)
	}
	return filepath.Clean(path) == target
}
