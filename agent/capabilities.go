package agent

import (
	"bytes"
	"context"
	"encoding/json"
)

// Capability identifies one optional capability by its stable dotted path.
// Text input, the base AdditionalSystemPrompt and base MCP servers are universal
// baseline and are not declared here.
type Capability string

// Optional capabilities. Each constant mirrors one boolean in Capabilities.
const (
	CapabilityPromptImage        Capability = "prompt.image"
	CapabilityPromptAudio        Capability = "prompt.audio"
	CapabilityPromptResource     Capability = "prompt.resource"
	CapabilityPromptResourceLink Capability = "prompt.resourceLink"

	CapabilityPermissionApprovalRequest    Capability = "permissions.approvalRequest"
	CapabilityPermissionPresetFullAccess   Capability = "permissions.presets.fullAccess"
	CapabilityPermissionPresetManualReview Capability = "permissions.presets.manualReview"
	CapabilityPermissionPresetAutoReview   Capability = "permissions.presets.autoReview"

	CapabilityElicitationForm Capability = "elicitation.form"
	CapabilityElicitationURL  Capability = "elicitation.url"

	CapabilityToolElicitation   Capability = "tools.elicitation"
	CapabilityToolRestrictLocal Capability = "tools.restrictLocal"
	CapabilityToolDynamicTools  Capability = "tools.dynamicTools"

	CapabilityInjectEnvProcess Capability = "injectEnv.process"
	CapabilityInjectEnvShell   Capability = "injectEnv.shell"

	CapabilityWorkspaceAdditionalDirs Capability = "workspace.additionalDirs"

	CapabilityTracePrompt Capability = "trace.prompt"
)

// Capabilities describes optional support using seven MCP-style domains.
// A nil subobject and a false field both mean unsupported. JSON encoding omits
// false fields and domains whose fields are all unsupported; JSON decoding
// normalizes empty or all-false domains to nil. Core.Start reports the known
// Core-level upper bound, and Session.Capabilities reports the narrower set
// available to that attachment.
//
//nolint:recvcheck // JSON decoding mutates capabilities; reads and encoding accept values.
type Capabilities struct {
	Prompt      *PromptCapabilities      `json:"prompt,omitempty"`
	Permissions *PermissionCapabilities  `json:"permissions,omitempty"`
	Elicitation *ElicitationCapabilities `json:"elicitation,omitempty"`
	Tools       *ToolCapabilities        `json:"tools,omitempty"`
	InjectEnv   *InjectEnvCapabilities   `json:"injectEnv,omitempty"`
	Workspace   *WorkspaceCapabilities   `json:"workspace,omitempty"`
	Trace       *TraceCapabilities       `json:"trace,omitempty"`
}

// PromptCapabilities describes optional prompt content support.
type PromptCapabilities struct {
	Image        bool `json:"image,omitempty"`
	Audio        bool `json:"audio,omitempty"`
	Resource     bool `json:"resource,omitempty"`
	ResourceLink bool `json:"resourceLink,omitempty"`
}

// PermissionCapabilities describes optional permission request support.
type PermissionCapabilities struct {
	ApprovalRequest bool                          `json:"approvalRequest,omitempty"`
	Presets         *PermissionPresetCapabilities `json:"presets,omitempty"`
}

// PermissionPresetCapabilities describes supported permission presets.
type PermissionPresetCapabilities struct {
	FullAccess   bool `json:"fullAccess,omitempty"`
	ManualReview bool `json:"manualReview,omitempty"`
	AutoReview   bool `json:"autoReview,omitempty"`
}

// ElicitationCapabilities describes optional elicitation interaction support.
type ElicitationCapabilities struct {
	Form bool `json:"form,omitempty"`
	URL  bool `json:"url,omitempty"`
}

// ToolCapabilities describes optional built-in and caller-registered tool support.
type ToolCapabilities struct {
	Elicitation   bool `json:"elicitation,omitempty"`
	RestrictLocal bool `json:"restrictLocal,omitempty"`
	DynamicTools  bool `json:"dynamicTools,omitempty"`
}

// InjectEnvCapabilities describes optional environment injection scopes.
type InjectEnvCapabilities struct {
	Process bool `json:"process,omitempty"`
	Shell   bool `json:"shell,omitempty"`
}

// WorkspaceCapabilities describes optional workspace configuration support.
type WorkspaceCapabilities struct {
	AdditionalDirs bool `json:"additionalDirs,omitempty"`
}

// TraceCapabilities describes optional prompt trace propagation support.
type TraceCapabilities struct {
	Prompt bool `json:"prompt,omitempty"`
}

// Supports reports whether one declared capability is explicitly true.
// Unknown capabilities and the zero value return false.
func (c Capabilities) Supports(capability Capability) bool {
	switch capability {
	case CapabilityPromptImage:
		return c.Prompt != nil && c.Prompt.Image
	case CapabilityPromptAudio:
		return c.Prompt != nil && c.Prompt.Audio
	case CapabilityPromptResource:
		return c.Prompt != nil && c.Prompt.Resource
	case CapabilityPromptResourceLink:
		return c.Prompt != nil && c.Prompt.ResourceLink
	case CapabilityPermissionApprovalRequest:
		return c.Permissions != nil && c.Permissions.ApprovalRequest
	case CapabilityPermissionPresetFullAccess:
		return c.Permissions != nil && c.Permissions.Presets != nil &&
			c.Permissions.Presets.FullAccess
	case CapabilityPermissionPresetManualReview:
		return c.Permissions != nil && c.Permissions.Presets != nil &&
			c.Permissions.Presets.ManualReview
	case CapabilityPermissionPresetAutoReview:
		return c.Permissions != nil && c.Permissions.Presets != nil &&
			c.Permissions.Presets.AutoReview
	case CapabilityElicitationForm:
		return c.Elicitation != nil && c.Elicitation.Form
	case CapabilityElicitationURL:
		return c.Elicitation != nil && c.Elicitation.URL
	case CapabilityToolElicitation:
		return c.Tools != nil && c.Tools.Elicitation
	case CapabilityToolRestrictLocal:
		return c.Tools != nil && c.Tools.RestrictLocal
	case CapabilityToolDynamicTools:
		return c.Tools != nil && c.Tools.DynamicTools
	case CapabilityInjectEnvProcess:
		return c.InjectEnv != nil && c.InjectEnv.Process
	case CapabilityInjectEnvShell:
		return c.InjectEnv != nil && c.InjectEnv.Shell
	case CapabilityWorkspaceAdditionalDirs:
		return c.Workspace != nil && c.Workspace.AdditionalDirs
	case CapabilityTracePrompt:
		return c.Trace != nil && c.Trace.Prompt
	default:
		return false
	}
}

// Clone returns a deep copy so callers cannot mutate a stored snapshot through
// a shared subobject pointer.
func (c Capabilities) Clone() Capabilities {
	return Capabilities{
		Prompt:      cloneStruct(c.Prompt),
		Permissions: clonePermissionCapabilities(c.Permissions),
		Elicitation: cloneStruct(c.Elicitation),
		Tools:       cloneStruct(c.Tools),
		InjectEnv:   cloneStruct(c.InjectEnv),
		Workspace:   cloneStruct(c.Workspace),
		Trace:       cloneStruct(c.Trace),
	}
}

// MarshalJSON encodes c while omitting false fields and domains whose fields are
// all unsupported.
func (c Capabilities) MarshalJSON() ([]byte, error) {
	type capabilitiesJSON Capabilities
	return json.Marshal(capabilitiesJSON(c.compact()))
}

// UnmarshalJSON decodes c and normalizes empty or all-false domains to nil.
func (c *Capabilities) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return nil
	}
	type capabilitiesJSON Capabilities
	var decoded capabilitiesJSON
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*c = Capabilities(decoded).compact()
	return nil
}

func (c Capabilities) compact() Capabilities {
	if c.Prompt != nil && (*c.Prompt == PromptCapabilities{}) {
		c.Prompt = nil
	}
	if c.Permissions != nil {
		permissions := *c.Permissions
		if permissions.Presets != nil && (*permissions.Presets == PermissionPresetCapabilities{}) {
			permissions.Presets = nil
		}
		if !permissions.ApprovalRequest && permissions.Presets == nil {
			c.Permissions = nil
		} else {
			c.Permissions = &permissions
		}
	}
	if c.Elicitation != nil && (*c.Elicitation == ElicitationCapabilities{}) {
		c.Elicitation = nil
	}
	if c.Tools != nil && (*c.Tools == ToolCapabilities{}) {
		c.Tools = nil
	}
	if c.InjectEnv != nil && (*c.InjectEnv == InjectEnvCapabilities{}) {
		c.InjectEnv = nil
	}
	if c.Workspace != nil && (*c.Workspace == WorkspaceCapabilities{}) {
		c.Workspace = nil
	}
	if c.Trace != nil && (*c.Trace == TraceCapabilities{}) {
		c.Trace = nil
	}
	return c
}

func cloneStruct[T any](value *T) *T {
	if value == nil {
		return nil
	}
	copied := *value
	return &copied
}

func clonePermissionCapabilities(value *PermissionCapabilities) *PermissionCapabilities {
	if value == nil {
		return nil
	}
	copied := *value
	copied.Presets = cloneStruct(value.Presets)
	return &copied
}

// ActionReceipt records the acceptance observed for an adapter-specific action.
type ActionReceipt struct {
	Acceptance Acceptance
}

// SessionArchiver manages stored main sessions by ID on a started Core.
// A successful no-op reports Sent=false and leaves NativeAccepted unset.
type SessionArchiver interface {
	IsSessionArchived(ctx context.Context, sessionID string) (bool, error)
	ArchiveSession(ctx context.Context, sessionID string) (ActionReceipt, error)
	UnarchiveSession(ctx context.Context, sessionID string) (ActionReceipt, error)
}

// Archiver is implemented only by sessions that can archive and unarchive
// their native main session.
type Archiver interface {
	Archive(ctx context.Context) (ActionReceipt, error)
	Unarchive(ctx context.Context) (ActionReceipt, error)
}
