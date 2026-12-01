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
				Prompt: &agent.PromptCapabilities{Image: true},
			},
		},
		{
			name:       "prompt audio",
			capability: agent.CapabilityPromptAudio,
			path:       "prompt.audio",
			capabilities: agent.Capabilities{
				Prompt: &agent.PromptCapabilities{Audio: true},
			},
		},
		{
			name:       "prompt resource",
			capability: agent.CapabilityPromptResource,
			path:       "prompt.resource",
			capabilities: agent.Capabilities{
				Prompt: &agent.PromptCapabilities{Resource: true},
			},
		},
		{
			name:       "prompt resource link",
			capability: agent.CapabilityPromptResourceLink,
			path:       "prompt.resourceLink",
			capabilities: agent.Capabilities{
				Prompt: &agent.PromptCapabilities{ResourceLink: true},
			},
		},
		{
			name:       "permission approval request",
			capability: agent.CapabilityPermissionApprovalRequest,
			path:       "permissions.approvalRequest",
			capabilities: agent.Capabilities{
				Permissions: &agent.PermissionCapabilities{ApprovalRequest: true},
			},
		},
		{
			name:       "permission preset full access",
			capability: agent.CapabilityPermissionPresetFullAccess,
			path:       "permissions.presets.fullAccess",
			capabilities: agent.Capabilities{
				Permissions: &agent.PermissionCapabilities{
					Presets: &agent.PermissionPresetCapabilities{FullAccess: true},
				},
			},
		},
		{
			name:       "permission preset manual review",
			capability: agent.CapabilityPermissionPresetManualReview,
			path:       "permissions.presets.manualReview",
			capabilities: agent.Capabilities{
				Permissions: &agent.PermissionCapabilities{
					Presets: &agent.PermissionPresetCapabilities{ManualReview: true},
				},
			},
		},
		{
			name:       "permission preset auto review",
			capability: agent.CapabilityPermissionPresetAutoReview,
			path:       "permissions.presets.autoReview",
			capabilities: agent.Capabilities{
				Permissions: &agent.PermissionCapabilities{
					Presets: &agent.PermissionPresetCapabilities{AutoReview: true},
				},
			},
		},
		{
			name:       "elicitation form",
			capability: agent.CapabilityElicitationForm,
			path:       "elicitation.form",
			capabilities: agent.Capabilities{
				Elicitation: &agent.ElicitationCapabilities{Form: true},
			},
		},
		{
			name:       "elicitation URL",
			capability: agent.CapabilityElicitationURL,
			path:       "elicitation.url",
			capabilities: agent.Capabilities{
				Elicitation: &agent.ElicitationCapabilities{URL: true},
			},
		},
		{
			name:       "tool elicitation",
			capability: agent.CapabilityToolElicitation,
			path:       "tools.elicitation",
			capabilities: agent.Capabilities{
				Tools: &agent.ToolCapabilities{Elicitation: true},
			},
		},
		{
			name:       "tool restrict local",
			capability: agent.CapabilityToolRestrictLocal,
			path:       "tools.restrictLocal",
			capabilities: agent.Capabilities{
				Tools: &agent.ToolCapabilities{RestrictLocal: true},
			},
		},
		{
			name:       "dynamic tools",
			capability: agent.CapabilityToolDynamicTools,
			path:       "tools.dynamicTools",
			capabilities: agent.Capabilities{
				Tools: &agent.ToolCapabilities{DynamicTools: true},
			},
		},
		{
			name:       "inject env process",
			capability: agent.CapabilityInjectEnvProcess,
			path:       "injectEnv.process",
			capabilities: agent.Capabilities{
				InjectEnv: &agent.InjectEnvCapabilities{Process: true},
			},
		},
		{
			name:       "inject env shell",
			capability: agent.CapabilityInjectEnvShell,
			path:       "injectEnv.shell",
			capabilities: agent.Capabilities{
				InjectEnv: &agent.InjectEnvCapabilities{Shell: true},
			},
		},
		{
			name:       "workspace additional dirs",
			capability: agent.CapabilityWorkspaceAdditionalDirs,
			path:       "workspace.additionalDirs",
			capabilities: agent.Capabilities{
				Workspace: &agent.WorkspaceCapabilities{AdditionalDirs: true},
			},
		},
		{
			name:       "trace prompt",
			capability: agent.CapabilityTracePrompt,
			path:       "trace.prompt",
			capabilities: agent.Capabilities{
				Trace: &agent.TraceCapabilities{Prompt: true},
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
		Prompt: &agent.PromptCapabilities{Image: true},
		Permissions: &agent.PermissionCapabilities{
			ApprovalRequest: false,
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
		agent.CapabilityToolDynamicTools,
		agent.CapabilityInjectEnvProcess,
		agent.CapabilityInjectEnvShell,
		agent.CapabilityWorkspaceAdditionalDirs,
		agent.CapabilityTracePrompt,
	} {
		assert.False(t, capabilities.Supports(capability), string(capability))
	}
	assert.Equal(t, agent.Capabilities{}, capabilities.Clone())
}

func TestCapabilitiesJSONOmitsEmptyDomains(t *testing.T) {
	empty, err := json.Marshal(agent.Capabilities{})
	require.NoError(t, err)
	assert.JSONEq(t, `{}`, string(empty))

	allFalseDomains := agent.Capabilities{
		Prompt: &agent.PromptCapabilities{},
		Permissions: &agent.PermissionCapabilities{
			Presets: &agent.PermissionPresetCapabilities{},
		},
		Elicitation: &agent.ElicitationCapabilities{},
		Tools:       &agent.ToolCapabilities{Elicitation: false, RestrictLocal: false},
		InjectEnv:   &agent.InjectEnvCapabilities{},
		Workspace:   &agent.WorkspaceCapabilities{},
		Trace:       &agent.TraceCapabilities{},
	}
	encodedAllFalse, err := json.Marshal(allFalseDomains)
	require.NoError(t, err)
	assert.JSONEq(t, `{}`, string(encodedAllFalse))
	assert.NotNil(t, allFalseDomains.Permissions.Presets)

	approvalOnly := agent.Capabilities{
		Prompt: &agent.PromptCapabilities{Image: true, Audio: false},
		Permissions: &agent.PermissionCapabilities{
			ApprovalRequest: true,
			Presets:         &agent.PermissionPresetCapabilities{},
		},
		Tools: &agent.ToolCapabilities{Elicitation: false},
	}
	partial, err := json.Marshal(approvalOnly)
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"prompt": {"image": true},
		"permissions": {"approvalRequest": true}
	}`, string(partial))
	assert.NotNil(t, approvalOnly.Permissions.Presets)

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
		"tools": {"elicitation": true, "restrictLocal": true, "dynamicTools": true},
		"injectEnv": {"process": true, "shell": true},
		"workspace": {"additionalDirs": true},
		"trace": {"prompt": true}
	}`, string(full))
}

func TestCapabilitiesJSONUnmarshalNormalizesEmptyDomains(t *testing.T) {
	var decoded agent.Capabilities
	err := json.Unmarshal([]byte(`{
		"prompt": {"image": false},
		"permissions": {"approvalRequest": false, "presets": {"fullAccess": false}},
		"elicitation": {},
		"tools": {"elicitation": false, "restrictLocal": false, "dynamicTools": false},
		"injectEnv": {},
		"workspace": {"additionalDirs": false},
		"trace": {"prompt": false}
	}`), &decoded)
	require.NoError(t, err)
	assert.Equal(t, agent.Capabilities{}, decoded)

	var partial agent.Capabilities
	err = json.Unmarshal([]byte(`{
		"prompt": {"image": true, "audio": false},
		"permissions": {"approvalRequest": true, "presets": {"fullAccess": false}},
		"tools": {"elicitation": false, "restrictLocal": true},
		"workspace": {}
	}`), &partial)
	require.NoError(t, err)
	assert.Equal(t, agent.Capabilities{
		Prompt:      &agent.PromptCapabilities{Image: true},
		Permissions: &agent.PermissionCapabilities{ApprovalRequest: true},
		Tools:       &agent.ToolCapabilities{RestrictLocal: true},
	}, partial)
	assert.Nil(t, partial.Permissions.Presets)
	assert.Nil(t, partial.Workspace)

	encoded, err := json.Marshal(partial)
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"prompt": {"image": true},
		"permissions": {"approvalRequest": true},
		"tools": {"restrictLocal": true}
	}`, string(encoded))

	var roundTrip agent.Capabilities
	require.NoError(t, json.Unmarshal(encoded, &roundTrip))
	assert.Equal(t, partial, roundTrip)

	fullEncoded, err := json.Marshal(fullCapabilities())
	require.NoError(t, err)
	var fullDecoded agent.Capabilities
	require.NoError(t, json.Unmarshal(fullEncoded, &fullDecoded))
	assert.Equal(t, fullCapabilities(), fullDecoded)

	preserved := partial.Clone()
	require.NoError(t, json.Unmarshal([]byte(`null`), &preserved))
	assert.Equal(t, partial, preserved)

	require.Error(t, json.Unmarshal([]byte(`{"prompt":"invalid"}`), &preserved))
	assert.Equal(t, partial, preserved)
}

func TestCapabilitiesCloneDeepCopiesEveryDomain(t *testing.T) {
	original := fullCapabilities()
	cloned := original.Clone()

	require.Equal(t, original, cloned)
	assert.NotSame(t, original.Prompt, cloned.Prompt)
	assert.NotSame(t, original.Permissions, cloned.Permissions)
	assert.NotSame(t, original.Permissions.Presets, cloned.Permissions.Presets)
	assert.NotSame(t, original.Elicitation, cloned.Elicitation)
	assert.NotSame(t, original.Tools, cloned.Tools)
	assert.NotSame(t, original.InjectEnv, cloned.InjectEnv)
	assert.NotSame(t, original.Workspace, cloned.Workspace)
	assert.NotSame(t, original.Trace, cloned.Trace)

	cloned.Prompt.Image = false
	cloned.Permissions.Presets.FullAccess = false
	cloned.Tools = nil
	assert.True(t, original.Supports(agent.CapabilityPromptImage))
	assert.True(t, original.Supports(agent.CapabilityPermissionPresetFullAccess))
	assert.True(t, original.Supports(agent.CapabilityToolElicitation))

	original.Elicitation.Form = false
	original.Workspace.AdditionalDirs = false
	assert.True(t, cloned.Supports(agent.CapabilityElicitationForm))
	assert.True(t, cloned.Supports(agent.CapabilityWorkspaceAdditionalDirs))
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
			Image:        true,
			Audio:        true,
			Resource:     true,
			ResourceLink: true,
		},
		Permissions: &agent.PermissionCapabilities{
			ApprovalRequest: true,
			Presets: &agent.PermissionPresetCapabilities{
				FullAccess:   true,
				ManualReview: true,
				AutoReview:   true,
			},
		},
		Elicitation: &agent.ElicitationCapabilities{
			Form: true,
			URL:  true,
		},
		Tools: &agent.ToolCapabilities{
			Elicitation:   true,
			RestrictLocal: true,
			DynamicTools:  true,
		},
		InjectEnv: &agent.InjectEnvCapabilities{
			Process: true,
			Shell:   true,
		},
		Workspace: &agent.WorkspaceCapabilities{AdditionalDirs: true},
		Trace:     &agent.TraceCapabilities{Prompt: true},
	}
}
