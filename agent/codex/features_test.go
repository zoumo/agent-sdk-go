package agentcodex_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	codextypes "github.com/zoumo/agent-sdk-go/client/codex/types"
)

func TestAgentQuestionsFeatureControlsNativeThreadConfig(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	frames := append([]string(nil), mockCodexInit...)
	frames = append(frames,
		`>{"id":92,"method":"thread/start","params":{"config":{"tools.experimental_request_user_input.enabled":false},"cwd":"/synthetic"}}`,
		`<{"id":92,"result":`+codexThreadStartResult("root-open")+`}`,
		`>{"id":93,"method":"thread/unsubscribe","params":{"threadId":"root-open"}}`,
		`<{"id":93,"result":{"status":"unsubscribed"}}`,
		`>{"id":94,"method":"thread/resume","params":{"config":{"tools.experimental_request_user_input.enabled":false},"cwd":"/synthetic","excludeTurns":true,"threadId":"root-resume"}}`,
		`<{"id":94,"result":`+codexThreadResumeResult("root-resume")+`}`,
		`>{"id":95,"method":"thread/unsubscribe","params":{"threadId":"root-resume"}}`,
		`<{"id":95,"result":{"status":"unsubscribed"}}`,
	)
	peerSession := prepareCodexPeer(t, frames...)
	provider := newTestProvider(t, peerSession)
	t.Cleanup(func() { assert.NoError(t, provider.Stop(context.Background())) })

	_, err := provider.Start(ctx)
	require.NoError(t, err)
	disabled := false
	tools := agent.ToolOptions{Elicitation: &disabled}

	opened, err := provider.Open(ctx, agent.OpenOptions{
		Cwd:   "/synthetic",
		Tools: tools,
	})
	require.NoError(t, err)
	assert.Equal(t, agent.EffectiveTools{Elicitation: false}, opened.EffectiveTools())
	assert.True(t, opened.Capabilities().Supports(agent.CapabilityElicitationForm))
	assert.True(t, opened.Capabilities().Supports(agent.CapabilityElicitationURL))
	assert.False(t, opened.Capabilities().Supports(agent.CapabilityToolElicitation))
	require.NoError(t, opened.Close(ctx))

	resumed, err := provider.Resume(ctx, agent.ResumeOptions{
		SessionID:   "root-resume",
		OpenOptions: agent.OpenOptions{Cwd: "/synthetic", Tools: tools},
	})
	require.NoError(t, err)
	assert.Equal(t, agent.EffectiveTools{Elicitation: false}, resumed.EffectiveTools())
	assert.False(t, resumed.Capabilities().Supports(agent.CapabilityToolElicitation))
	require.NoError(t, resumed.Close(ctx))
}

func TestProviderPreservesExplicitExperimentalAPIFalse(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	peerSession := prepareCodexPeer(t,
		`>{"id":91,"method":"initialize","params":{"capabilities":{"experimentalApi":false},"clientInfo":{"name":"agent-codex-test","version":"1"}}}`,
		`<{"id":91,"result":{"userAgent":"synthetic","codexHome":"/synthetic","platformFamily":"unix","platformOs":"linux"}}`,
		`>{"method":"initialized"}`,
		`>{"id":92,"method":"thread/start","params":{"config":{"tools.experimental_request_user_input.enabled":false},"cwd":"/synthetic"}}`,
		`<{"id":92,"result":`+codexThreadStartResult("root-a")+`}`,
		`>{"id":93,"method":"thread/unsubscribe","params":{"threadId":"root-a"}}`,
		`<{"id":93,"result":{"status":"unsubscribed"}}`,
	)
	disabled := false
	provider := newTestProviderWithInitialize(t, peerSession, codextypes.InitializeParams{
		ClientInfo: codextypes.ClientInfo{Name: "agent-codex-test", Version: "1"},
		Capabilities: codextypes.Some(codextypes.InitializeCapabilities{
			ExperimentalAPI: codextypes.Some(disabled),
		}),
	})
	t.Cleanup(func() { assert.NoError(t, provider.Stop(context.Background())) })

	capabilities, err := provider.Start(ctx)
	require.NoError(t, err)
	assert.True(t, capabilities.Supports(agent.CapabilityPromptImage))
	assert.True(t, capabilities.Supports(agent.CapabilityPermissionApprovalRequest))
	assert.True(t, capabilities.Supports(agent.CapabilityElicitationForm))
	assert.False(t, capabilities.Supports(agent.CapabilityToolElicitation))
	assert.False(t, capabilities.Supports(agent.CapabilityToolDynamicTools))

	registered := codexDynamicToolOptions(func(context.Context, json.RawMessage) (string, error) {
		t.Error("disabled connection ran a dynamic tool")
		return "", nil
	})
	resume := agent.ResumeOptions{SessionID: "saved", OpenOptions: registered}
	_, openErr := provider.Open(ctx, registered)
	_, resumeErr := provider.Resume(ctx, resume)
	_, replayErr := provider.ResumeWithReplay(ctx, resume)
	for _, err := range []error{openErr, resumeErr, replayErr} {
		var classified *agent.Error
		require.ErrorAs(t, err, &classified)
		assert.Equal(t, agent.ErrorUnsupported, classified.Code)
		assert.Equal(t, agent.ErrorReasonDynamicToolsUnsupported, classified.Reason)
	}

	session, err := provider.Open(ctx, agent.OpenOptions{Cwd: "/synthetic"})
	require.NoError(t, err)
	assert.Equal(t, agent.EffectiveTools{Elicitation: false}, session.EffectiveTools())
	assert.True(t, session.Capabilities().Supports(agent.CapabilityElicitationForm))
	assert.False(t, session.Capabilities().Supports(agent.CapabilityToolElicitation))
	assert.False(t, session.Capabilities().Supports(agent.CapabilityToolDynamicTools))
	require.NoError(t, session.Close(ctx))
	require.NoError(t, provider.Stop(ctx))
}

func TestRestrictLocalToolsOnCodexOpenAndResume(t *testing.T) {
	for _, questionsEnabled := range []bool{true, false} {
		name := "questions enabled"
		if !questionsEnabled {
			name = "questions disabled"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			config := `"features.shell_tool":false,"features.view_image":false,"features.image_generation":false,"model_reasoning_effort":"high"`
			if !questionsEnabled {
				config += `,"tools.experimental_request_user_input.enabled":false`
			}
			frames := append([]string(nil), mockCodexInit...)
			frames = append(frames,
				`>{"id":92,"method":"thread/start","params":{"config":{`+config+`},"cwd":"/synthetic"}}`,
				`<{"id":92,"result":`+codexThreadStartResult("root-open")+`}`,
				`>{"id":93,"method":"thread/unsubscribe","params":{"threadId":"root-open"}}`,
				`<{"id":93,"result":{"status":"unsubscribed"}}`,
				`>{"id":94,"method":"thread/resume","params":{"config":{`+config+`},"cwd":"/synthetic","excludeTurns":true,"threadId":"root-resume"}}`,
				`<{"id":94,"result":`+codexThreadResumeResult("root-resume")+`}`,
				`>{"id":95,"method":"thread/unsubscribe","params":{"threadId":"root-resume"}}`,
				`<{"id":95,"result":{"status":"unsubscribed"}}`,
				`>{"id":96,"method":"thread/start","params":{"cwd":"/synthetic"}}`,
				`<{"id":96,"result":`+codexThreadStartResult("root-default")+`}`,
				`>{"id":97,"method":"thread/unsubscribe","params":{"threadId":"root-default"}}`,
				`<{"id":97,"result":{"status":"unsubscribed"}}`,
			)
			provider := newTestProvider(t, prepareCodexPeer(t, frames...))
			t.Cleanup(func() { assert.NoError(t, provider.Stop(context.Background())) })
			_, err := provider.Start(ctx)
			require.NoError(t, err)
			options := agent.OpenOptions{
				Cwd: "/synthetic",
				Tools: agent.ToolOptions{
					Elicitation:   &questionsEnabled,
					RestrictLocal: true,
				},
				Config: agent.SessionConfig{Effort: "high"},
			}
			expected := agent.EffectiveTools{
				Elicitation:   questionsEnabled,
				RestrictLocal: true,
			}
			opened, err := provider.Open(ctx, options)
			require.NoError(t, err)
			assert.Equal(t, expected, opened.EffectiveTools())
			assert.True(t, opened.Capabilities().Supports(agent.CapabilityElicitationForm))
			assert.Equal(t, questionsEnabled,
				opened.Capabilities().Supports(agent.CapabilityToolElicitation))
			require.NoError(t, opened.Close(ctx))

			resumed, err := provider.Resume(ctx, agent.ResumeOptions{
				SessionID:   "root-resume",
				OpenOptions: options,
			})
			require.NoError(t, err)
			assert.Equal(t, expected, resumed.EffectiveTools())
			assert.Equal(t, questionsEnabled,
				resumed.Capabilities().Supports(agent.CapabilityToolElicitation))
			require.NoError(t, resumed.Close(ctx))

			defaultSession, err := provider.Open(ctx, agent.OpenOptions{Cwd: "/synthetic"})
			require.NoError(t, err)
			assert.Equal(t, agent.EffectiveTools{Elicitation: true}, defaultSession.EffectiveTools())
			assert.True(t, defaultSession.Capabilities().Supports(agent.CapabilityToolElicitation))
			require.NoError(t, defaultSession.Close(ctx))
		})
	}
}
