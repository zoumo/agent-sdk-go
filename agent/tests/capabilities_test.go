package agent_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

func TestAgentDefaultPermissionCapabilitiesAcrossProviders(t *testing.T) {
	forEachAgentExecutionProvider(t, func(t *testing.T, providerName string, ctx context.Context) {
		provider := newAgentExecutionProvider(t, providerName, agentExecutionPermissions, "")
		t.Cleanup(func() { assert.NoError(t, provider.Stop(context.Background())) })
		coreCaps, err := provider.Start(ctx)
		require.NoError(t, err)
		s, err := provider.Open(ctx, agent.OpenOptions{Cwd: t.TempDir()})
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, s.Close(context.Background())) })

		attachmentCaps := s.Capabilities()
		for _, cap := range []agent.Capability{
			agent.CapabilityPermissionApprovalRequest,
			agent.CapabilityPermissionPresetFullAccess,
			agent.CapabilityPermissionPresetManualReview,
			agent.CapabilityPermissionPresetAutoReview,
		} {
			assert.True(t, coreCaps.Supports(cap), cap)
			assert.True(t, attachmentCaps.Supports(cap), cap)
		}
	})
}

func TestAgentAntigravityReviewPresetsReachCLI(t *testing.T) {
	for _, tc := range []struct {
		preset agent.PermissionPreset
		mode   string
	}{
		{agent.PermissionPresetManualReview, "default"},
		{agent.PermissionPresetAutoReview, "auto"},
	} {
		t.Run(string(tc.preset), func(t *testing.T) {
			path := agentExecutionTracePath(t)
			provider := newAgentExecutionProvider(t, "antigravity", agentExecutionPermissions, "")
			t.Cleanup(func() { assert.NoError(t, provider.Stop(context.Background())) })
			_, err := provider.Start(t.Context())
			require.NoError(t, err)
			s, err := provider.Open(t.Context(), agent.OpenOptions{Cwd: t.TempDir(), PermissionPreset: tc.preset})
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, s.Close(context.Background())) })

			trace := readAgentExecutionTrace(t, path)
			argv := agentExecutionTraceArgv(t, trace)
			assert.Equal(t, []string{"acp", "--sandbox"}, argv)
			frames := agentExecutionTraceFrames(t, trace)
			require.Len(t, frames, 3)
			assert.Equal(t, "session/set_mode", frames[2].frame.Method)
			var mode struct {
				ModeID string `json:"modeId"`
			}
			require.NoError(t, json.Unmarshal(frames[2].frame.Params, &mode))
			assert.Equal(t, tc.mode, mode.ModeID)
		})
	}
}
