package agent

import "context"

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

	CapabilityInjectEnvProcess Capability = "injectEnv.process"
	CapabilityInjectEnvShell   Capability = "injectEnv.shell"

	CapabilityWorkspaceAdditionalDirs Capability = "workspace.additionalDirs"

	CapabilityTracePrompt Capability = "trace.prompt"
)

// Capabilities describes optional support using seven MCP-style domains.
// A nil subobject, a nil field, and a false field all mean unsupported; adapters
// omit a domain whose fields are all unsupported. Core.Start reports the known
// Core-level upper bound, and Session.Capabilities reports the narrower set
// available to that attachment.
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
	Image        *bool `json:"image,omitempty"`
	Audio        *bool `json:"audio,omitempty"`
	Resource     *bool `json:"resource,omitempty"`
	ResourceLink *bool `json:"resourceLink,omitempty"`
}

// PermissionCapabilities describes optional permission request support.
type PermissionCapabilities struct {
	ApprovalRequest *bool                         `json:"approvalRequest,omitempty"`
	Presets         *PermissionPresetCapabilities `json:"presets,omitempty"`
}

// PermissionPresetCapabilities describes supported permission presets.
type PermissionPresetCapabilities struct {
	FullAccess   *bool `json:"fullAccess,omitempty"`
	ManualReview *bool `json:"manualReview,omitempty"`
	AutoReview   *bool `json:"autoReview,omitempty"`
}

// ElicitationCapabilities describes optional elicitation interaction support.
type ElicitationCapabilities struct {
	Form *bool `json:"form,omitempty"`
	URL  *bool `json:"url,omitempty"`
}

// ToolCapabilities describes optional built-in tool support.
type ToolCapabilities struct {
	Elicitation   *bool `json:"elicitation,omitempty"`
	RestrictLocal *bool `json:"restrictLocal,omitempty"`
}

// InjectEnvCapabilities describes optional environment injection scopes.
type InjectEnvCapabilities struct {
	Process *bool `json:"process,omitempty"`
	Shell   *bool `json:"shell,omitempty"`
}

// WorkspaceCapabilities describes optional workspace configuration support.
type WorkspaceCapabilities struct {
	AdditionalDirs *bool `json:"additionalDirs,omitempty"`
}

// TraceCapabilities describes optional prompt trace propagation support.
type TraceCapabilities struct {
	Prompt *bool `json:"prompt,omitempty"`
}

// Supports reports whether one declared capability is explicitly true.
// Unknown capabilities and the zero value return false.
func (c Capabilities) Supports(capability Capability) bool {
	switch capability {
	case CapabilityPromptImage:
		return c.Prompt != nil && enabled(c.Prompt.Image)
	case CapabilityPromptAudio:
		return c.Prompt != nil && enabled(c.Prompt.Audio)
	case CapabilityPromptResource:
		return c.Prompt != nil && enabled(c.Prompt.Resource)
	case CapabilityPromptResourceLink:
		return c.Prompt != nil && enabled(c.Prompt.ResourceLink)
	case CapabilityPermissionApprovalRequest:
		return c.Permissions != nil && enabled(c.Permissions.ApprovalRequest)
	case CapabilityPermissionPresetFullAccess:
		return c.Permissions != nil && c.Permissions.Presets != nil &&
			enabled(c.Permissions.Presets.FullAccess)
	case CapabilityPermissionPresetManualReview:
		return c.Permissions != nil && c.Permissions.Presets != nil &&
			enabled(c.Permissions.Presets.ManualReview)
	case CapabilityPermissionPresetAutoReview:
		return c.Permissions != nil && c.Permissions.Presets != nil &&
			enabled(c.Permissions.Presets.AutoReview)
	case CapabilityElicitationForm:
		return c.Elicitation != nil && enabled(c.Elicitation.Form)
	case CapabilityElicitationURL:
		return c.Elicitation != nil && enabled(c.Elicitation.URL)
	case CapabilityToolElicitation:
		return c.Tools != nil && enabled(c.Tools.Elicitation)
	case CapabilityToolRestrictLocal:
		return c.Tools != nil && enabled(c.Tools.RestrictLocal)
	case CapabilityInjectEnvProcess:
		return c.InjectEnv != nil && enabled(c.InjectEnv.Process)
	case CapabilityInjectEnvShell:
		return c.InjectEnv != nil && enabled(c.InjectEnv.Shell)
	case CapabilityWorkspaceAdditionalDirs:
		return c.Workspace != nil && enabled(c.Workspace.AdditionalDirs)
	case CapabilityTracePrompt:
		return c.Trace != nil && enabled(c.Trace.Prompt)
	default:
		return false
	}
}

// SupportsPermissionPreset reports whether preset is declared as supported.
func (c Capabilities) SupportsPermissionPreset(preset PermissionPreset) bool {
	switch preset {
	case PermissionPresetFullAccess:
		return c.Supports(CapabilityPermissionPresetFullAccess)
	case PermissionPresetManualReview:
		return c.Supports(CapabilityPermissionPresetManualReview)
	case PermissionPresetAutoReview:
		return c.Supports(CapabilityPermissionPresetAutoReview)
	default:
		return false
	}
}

// SupportedPermissionPresets returns supported presets in the fixed order
// fullAccess, manualReview, autoReview.
func (c Capabilities) SupportedPermissionPresets() []PermissionPreset {
	presets := make([]PermissionPreset, 0, 3)
	for _, preset := range [...]PermissionPreset{
		PermissionPresetFullAccess,
		PermissionPresetManualReview,
		PermissionPresetAutoReview,
	} {
		if c.SupportsPermissionPreset(preset) {
			presets = append(presets, preset)
		}
	}
	return presets
}

// SupportsInteraction reports whether the capability behind an interaction kind
// is declared as supported. Unknown kinds return false.
func (c Capabilities) SupportsInteraction(kind InteractionKind) bool {
	switch kind {
	case InteractionPermission:
		return c.Supports(CapabilityPermissionApprovalRequest)
	case InteractionForm:
		return c.Supports(CapabilityElicitationForm)
	case InteractionURL:
		return c.Supports(CapabilityElicitationURL)
	default:
		return false
	}
}

// Clone returns a deep copy so callers cannot mutate a stored snapshot through
// a shared subobject or boolean pointer.
func (c Capabilities) Clone() Capabilities {
	return Capabilities{
		Prompt:      clonePromptCapabilities(c.Prompt),
		Permissions: clonePermissionCapabilities(c.Permissions),
		Elicitation: cloneElicitationCapabilities(c.Elicitation),
		Tools:       cloneToolCapabilities(c.Tools),
		InjectEnv:   cloneInjectEnvCapabilities(c.InjectEnv),
		Workspace:   cloneWorkspaceCapabilities(c.Workspace),
		Trace:       cloneTraceCapabilities(c.Trace),
	}
}

func enabled(value *bool) bool {
	return value != nil && *value
}

func cloneBool(value *bool) *bool {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}

func clonePromptCapabilities(value *PromptCapabilities) *PromptCapabilities {
	if value == nil {
		return nil
	}
	return &PromptCapabilities{
		Image:        cloneBool(value.Image),
		Audio:        cloneBool(value.Audio),
		Resource:     cloneBool(value.Resource),
		ResourceLink: cloneBool(value.ResourceLink),
	}
}

func clonePermissionCapabilities(value *PermissionCapabilities) *PermissionCapabilities {
	if value == nil {
		return nil
	}
	return &PermissionCapabilities{
		ApprovalRequest: cloneBool(value.ApprovalRequest),
		Presets:         clonePermissionPresetCapabilities(value.Presets),
	}
}

func clonePermissionPresetCapabilities(value *PermissionPresetCapabilities) *PermissionPresetCapabilities {
	if value == nil {
		return nil
	}
	return &PermissionPresetCapabilities{
		FullAccess:   cloneBool(value.FullAccess),
		ManualReview: cloneBool(value.ManualReview),
		AutoReview:   cloneBool(value.AutoReview),
	}
}

func cloneElicitationCapabilities(value *ElicitationCapabilities) *ElicitationCapabilities {
	if value == nil {
		return nil
	}
	return &ElicitationCapabilities{
		Form: cloneBool(value.Form),
		URL:  cloneBool(value.URL),
	}
}

func cloneToolCapabilities(value *ToolCapabilities) *ToolCapabilities {
	if value == nil {
		return nil
	}
	return &ToolCapabilities{
		Elicitation:   cloneBool(value.Elicitation),
		RestrictLocal: cloneBool(value.RestrictLocal),
	}
}

func cloneInjectEnvCapabilities(value *InjectEnvCapabilities) *InjectEnvCapabilities {
	if value == nil {
		return nil
	}
	return &InjectEnvCapabilities{
		Process: cloneBool(value.Process),
		Shell:   cloneBool(value.Shell),
	}
}

func cloneWorkspaceCapabilities(value *WorkspaceCapabilities) *WorkspaceCapabilities {
	if value == nil {
		return nil
	}
	return &WorkspaceCapabilities{AdditionalDirs: cloneBool(value.AdditionalDirs)}
}

func cloneTraceCapabilities(value *TraceCapabilities) *TraceCapabilities {
	if value == nil {
		return nil
	}
	return &TraceCapabilities{Prompt: cloneBool(value.Prompt)}
}

// ActionReceipt records the acceptance observed for an adapter-specific action.
type ActionReceipt struct {
	Acceptance Acceptance
}

// Archiver is implemented only by sessions that can archive and unarchive
// their native main session.
type Archiver interface {
	Archive(ctx context.Context) (ActionReceipt, error)
	Unarchive(ctx context.Context) (ActionReceipt, error)
}
