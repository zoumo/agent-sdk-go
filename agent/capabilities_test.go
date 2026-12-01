package agent_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

func TestCapabilitiesSupportEveryDeclaredCapability(t *testing.T) {
	tests := []struct {
		name         string
		capability   agent.Capability
		path         string
		capabilities agent.Capabilities
	}{
		{
			name:       "prompt image",
			capability: agent.CapabilityPromptImage,
			path:       "prompt.image",
			capabilities: agent.Capabilities{
				Prompt: &agent.PromptCapabilities{Image: ptr(true)},
			},
		},
		{
			name:       "prompt audio",
			capability: agent.CapabilityPromptAudio,
			path:       "prompt.audio",
			capabilities: agent.Capabilities{
				Prompt: &agent.PromptCapabilities{Audio: ptr(true)},
			},
		},
		{
			name:       "prompt resource",
			capability: agent.CapabilityPromptResource,
			path:       "prompt.resource",
			capabilities: agent.Capabilities{
				Prompt: &agent.PromptCapabilities{Resource: ptr(true)},
			},
		},
		{
			name:       "prompt resource link",
			capability: agent.CapabilityPromptResourceLink,
			path:       "prompt.resourceLink",
			capabilities: agent.Capabilities{
				Prompt: &agent.PromptCapabilities{ResourceLink: ptr(true)},
			},
		},
		{
			name:       "permission approval request",
			capability: agent.CapabilityPermissionApprovalRequest,
			path:       "permissions.approvalRequest",
			capabilities: agent.Capabilities{
				Permissions: &agent.PermissionCapabilities{ApprovalRequest: ptr(true)},
			},
		},
		{
			name:       "permission preset full access",
			capability: agent.CapabilityPermissionPresetFullAccess,
			path:       "permissions.presets.fullAccess",
			capabilities: agent.Capabilities{
				Permissions: &agent.PermissionCapabilities{
					Presets: &agent.PermissionPresetCapabilities{FullAccess: ptr(true)},
				},
			},
		},
		{
			name:       "permission preset manual review",
			capability: agent.CapabilityPermissionPresetManualReview,
			path:       "permissions.presets.manualReview",
			capabilities: agent.Capabilities{
				Permissions: &agent.PermissionCapabilities{
					Presets: &agent.PermissionPresetCapabilities{ManualReview: ptr(true)},
				},
			},
		},
		{
			name:       "permission preset auto review",
			capability: agent.CapabilityPermissionPresetAutoReview,
			path:       "permissions.presets.autoReview",
			capabilities: agent.Capabilities{
				Permissions: &agent.PermissionCapabilities{
					Presets: &agent.PermissionPresetCapabilities{AutoReview: ptr(true)},
				},
			},
		},
		{
			name:       "elicitation form",
			capability: agent.CapabilityElicitationForm,
			path:       "elicitation.form",
			capabilities: agent.Capabilities{
				Elicitation: &agent.ElicitationCapabilities{Form: ptr(true)},
			},
		},
		{
			name:       "elicitation URL",
			capability: agent.CapabilityElicitationURL,
			path:       "elicitation.url",
			capabilities: agent.Capabilities{
				Elicitation: &agent.ElicitationCapabilities{URL: ptr(true)},
			},
		},
		{
			name:       "tool elicitation",
			capability: agent.CapabilityToolElicitation,
			path:       "tools.elicitation",
			capabilities: agent.Capabilities{
				Tools: &agent.ToolCapabilities{Elicitation: ptr(true)},
			},
		},
		{
			name:       "tool restrict local",
			capability: agent.CapabilityToolRestrictLocal,
			path:       "tools.restrictLocal",
			capabilities: agent.Capabilities{
				Tools: &agent.ToolCapabilities{RestrictLocal: ptr(true)},
			},
		},
		{
			name:       "inject env process",
			capability: agent.CapabilityInjectEnvProcess,
			path:       "injectEnv.process",
			capabilities: agent.Capabilities{
				InjectEnv: &agent.InjectEnvCapabilities{Process: ptr(true)},
			},
		},
		{
			name:       "inject env shell",
			capability: agent.CapabilityInjectEnvShell,
			path:       "injectEnv.shell",
			capabilities: agent.Capabilities{
				InjectEnv: &agent.InjectEnvCapabilities{Shell: ptr(true)},
			},
		},
		{
			name:       "workspace additional dirs",
			capability: agent.CapabilityWorkspaceAdditionalDirs,
			path:       "workspace.additionalDirs",
			capabilities: agent.Capabilities{
				Workspace: &agent.WorkspaceCapabilities{AdditionalDirs: ptr(true)},
			},
		},
		{
			name:       "trace prompt",
			capability: agent.CapabilityTracePrompt,
			path:       "trace.prompt",
			capabilities: agent.Capabilities{
				Trace: &agent.TraceCapabilities{Prompt: ptr(true)},
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.path, string(test.capability))
			assert.True(t, test.capabilities.Supports(test.capability))
			assert.False(t, (agent.Capabilities{}).Supports(test.capability))
		})
	}
}

func TestCapabilitiesDoNotAssumeMissingOrUnknownSupport(t *testing.T) {
	capabilities := agent.Capabilities{
		Prompt: &agent.PromptCapabilities{Image: ptr(true)},
		Permissions: &agent.PermissionCapabilities{
			ApprovalRequest: ptr(false),
		},
	}

	assert.True(t, capabilities.Supports(agent.CapabilityPromptImage))
	assert.False(t, capabilities.Supports(agent.CapabilityPromptAudio))
	assert.False(t, capabilities.Supports(agent.CapabilityPermissionApprovalRequest))
	assert.False(t, capabilities.Supports("futureCapability"))
}

func TestCapabilitiesZeroValueIsSafe(t *testing.T) {
	var capabilities agent.Capabilities

	for _, capability := range []agent.Capability{
		agent.CapabilityPromptImage,
		agent.CapabilityPromptAudio,
		agent.CapabilityPromptResource,
		agent.CapabilityPromptResourceLink,
		agent.CapabilityPermissionApprovalRequest,
		agent.CapabilityPermissionPresetFullAccess,
		agent.CapabilityPermissionPresetManualReview,
		agent.CapabilityPermissionPresetAutoReview,
		agent.CapabilityElicitationForm,
		agent.CapabilityElicitationURL,
		agent.CapabilityToolElicitation,
		agent.CapabilityToolRestrictLocal,
		agent.CapabilityInjectEnvProcess,
		agent.CapabilityInjectEnvShell,
		agent.CapabilityWorkspaceAdditionalDirs,
		agent.CapabilityTracePrompt,
	} {
		assert.False(t, capabilities.Supports(capability), string(capability))
	}
	for _, preset := range []agent.PermissionPreset{
		agent.PermissionPresetFullAccess,
		agent.PermissionPresetManualReview,
		agent.PermissionPresetAutoReview,
		"futurePreset",
	} {
		assert.False(t, capabilities.SupportsPermissionPreset(preset), string(preset))
	}
	assert.Empty(t, capabilities.SupportedPermissionPresets())
	for _, kind := range []agent.InteractionKind{
		agent.InteractionPermission,
		agent.InteractionForm,
		agent.InteractionURL,
		"futureInteraction",
	} {
		assert.False(t, capabilities.SupportsInteraction(kind), string(kind))
	}
	assert.Equal(t, agent.Capabilities{}, capabilities.Clone())
}

func TestCapabilitiesJSONOmitsEmptyDomains(t *testing.T) {
	empty, err := json.Marshal(agent.Capabilities{})
	require.NoError(t, err)
	assert.JSONEq(t, `{}`, string(empty))

	partial, err := json.Marshal(agent.Capabilities{
		Prompt: &agent.PromptCapabilities{Image: ptr(true)},
		Tools:  &agent.ToolCapabilities{Elicitation: ptr(false)},
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"prompt": {"image": true},
		"tools": {"elicitation": false}
	}`, string(partial))

	full, err := json.Marshal(fullCapabilities())
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"prompt": {
			"image": true,
			"audio": true,
			"resource": true,
			"resourceLink": true
		},
		"permissions": {
			"approvalRequest": true,
			"presets": {
				"fullAccess": true,
				"manualReview": true,
				"autoReview": true
			}
		},
		"elicitation": {"form": true, "url": true},
		"tools": {"elicitation": true, "restrictLocal": true},
		"injectEnv": {"process": true, "shell": true},
		"workspace": {"additionalDirs": true},
		"trace": {"prompt": true}
	}`, string(full))
}

func TestCapabilitiesCloneDeepCopiesEveryDomain(t *testing.T) {
	original := fullCapabilities()
	cloned := original.Clone()

	require.Equal(t, original, cloned)
	assert.NotSame(t, original.Prompt, cloned.Prompt)
	assert.NotSame(t, original.Prompt.Image, cloned.Prompt.Image)
	assert.NotSame(t, original.Permissions, cloned.Permissions)
	assert.NotSame(t, original.Permissions.Presets, cloned.Permissions.Presets)
	assert.NotSame(t, original.Elicitation, cloned.Elicitation)
	assert.NotSame(t, original.Tools, cloned.Tools)
	assert.NotSame(t, original.InjectEnv, cloned.InjectEnv)
	assert.NotSame(t, original.Workspace, cloned.Workspace)
	assert.NotSame(t, original.Trace, cloned.Trace)

	*cloned.Prompt.Image = false
	*cloned.Permissions.Presets.FullAccess = false
	cloned.Tools = nil
	assert.True(t, original.Supports(agent.CapabilityPromptImage))
	assert.True(t, original.Supports(agent.CapabilityPermissionPresetFullAccess))
	assert.True(t, original.Supports(agent.CapabilityToolElicitation))

	*original.Elicitation.Form = false
	*original.Workspace.AdditionalDirs = false
	assert.True(t, cloned.Supports(agent.CapabilityElicitationForm))
	assert.True(t, cloned.Supports(agent.CapabilityWorkspaceAdditionalDirs))
}

func TestSupportedPermissionPresetsUseFixedOrder(t *testing.T) {
	assert.Equal(t, []agent.PermissionPreset{
		agent.PermissionPresetFullAccess,
		agent.PermissionPresetManualReview,
		agent.PermissionPresetAutoReview,
	}, fullCapabilities().SupportedPermissionPresets())

	assert.Equal(t, []agent.PermissionPreset{
		agent.PermissionPresetFullAccess,
		agent.PermissionPresetAutoReview,
	}, (agent.Capabilities{
		Permissions: &agent.PermissionCapabilities{
			Presets: &agent.PermissionPresetCapabilities{
				FullAccess: ptr(true),
				AutoReview: ptr(true),
			},
		},
	}).SupportedPermissionPresets())

	assert.Equal(t, []agent.PermissionPreset{
		agent.PermissionPresetAutoReview,
	}, (agent.Capabilities{
		Permissions: &agent.PermissionCapabilities{
			Presets: &agent.PermissionPresetCapabilities{AutoReview: ptr(true)},
		},
	}).SupportedPermissionPresets())

	assert.Empty(t, (agent.Capabilities{}).SupportedPermissionPresets())
}

func TestCapabilitiesMapInteractionKindsToCapabilities(t *testing.T) {
	capabilities := agent.Capabilities{
		Permissions: &agent.PermissionCapabilities{ApprovalRequest: ptr(true)},
		Elicitation: &agent.ElicitationCapabilities{
			Form: ptr(true),
			URL:  ptr(true),
		},
	}

	assert.True(t, capabilities.SupportsInteraction(agent.InteractionPermission))
	assert.True(t, capabilities.SupportsInteraction(agent.InteractionForm))
	assert.True(t, capabilities.SupportsInteraction(agent.InteractionURL))
	assert.False(t, capabilities.SupportsInteraction("futureInteraction"))

	assert.False(t, (agent.Capabilities{
		Permissions: &agent.PermissionCapabilities{
			Presets: &agent.PermissionPresetCapabilities{FullAccess: ptr(true)},
		},
	}).SupportsInteraction(agent.InteractionPermission))
	assert.False(t, (agent.Capabilities{
		Elicitation: &agent.ElicitationCapabilities{URL: ptr(true)},
	}).SupportsInteraction(agent.InteractionForm))
}

func TestToolOptionsElicitationDefaultAndExplicitValues(t *testing.T) {
	disabled := false
	enabled := true

	assert.True(t, (agent.ToolOptions{}).ElicitationEnabled())
	assert.False(t, (agent.ToolOptions{Elicitation: &disabled}).ElicitationEnabled())
	assert.True(t, (agent.ToolOptions{Elicitation: &enabled}).ElicitationEnabled())
	assert.False(t, (agent.ToolOptions{}).RestrictLocal)
}

func fullCapabilities() agent.Capabilities {
	return agent.Capabilities{
		Prompt: &agent.PromptCapabilities{
			Image:        ptr(true),
			Audio:        ptr(true),
			Resource:     ptr(true),
			ResourceLink: ptr(true),
		},
		Permissions: &agent.PermissionCapabilities{
			ApprovalRequest: ptr(true),
			Presets: &agent.PermissionPresetCapabilities{
				FullAccess:   ptr(true),
				ManualReview: ptr(true),
				AutoReview:   ptr(true),
			},
		},
		Elicitation: &agent.ElicitationCapabilities{
			Form: ptr(true),
			URL:  ptr(true),
		},
		Tools: &agent.ToolCapabilities{
			Elicitation:   ptr(true),
			RestrictLocal: ptr(true),
		},
		InjectEnv: &agent.InjectEnvCapabilities{
			Process: ptr(true),
			Shell:   ptr(true),
		},
		Workspace: &agent.WorkspaceCapabilities{AdditionalDirs: ptr(true)},
		Trace:     &agent.TraceCapabilities{Prompt: ptr(true)},
	}
}
