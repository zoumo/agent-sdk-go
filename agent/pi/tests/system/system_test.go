package system

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentpi "github.com/zoumo/agent-sdk-go/agent/pi"
	"github.com/zoumo/agent-sdk-go/agent/pi/tests/pipeer"
	"github.com/zoumo/agent-sdk-go/processenv"
)

// TestMain dispatches the controlled Pi RPC peer in the system test binary.
// The adapter package keeps the baseline TestPiRPCPeer identity.
func TestMain(m *testing.M) {
	if os.Getenv("SDK_PI_PEER") == "1" {
		pipeer.Serve()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestExactResumeAndCloseDrain(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	dir := t.TempDir()
	cwd := t.TempDir()
	file := filepath.Join(dir, "persisted.jsonl")
	require.NoError(t, os.WriteFile(file, fmt.Appendf(nil, `{"type":"session","id":"01-test","cwd":%q}`, cwd), 0o600))
	core := agentpi.New(agentpi.Config{
		Launch:                 &agentpi.LaunchOptions{Executable: exe, Args: []string{"-test.run=^TestPiRPCPeer$", "--"}, Env: processenv.Declaration{}.WithOverrides("SDK_PI_PEER=1", "SDK_PI_EXPECT_SESSION="+file, "PI_CODING_AGENT_SESSION_DIR="+dir, "PI_CODING_AGENT_DIR="+t.TempDir())},
		DisableContextSampling: true,
	})
	_, err = core.Start(ctx)
	require.NoError(t, err)
	for _, invalid := range []agent.ResumeOptions{
		{SessionID: "01", OpenOptions: agent.OpenOptions{Cwd: cwd}},
		{SessionID: "01-test", OpenOptions: agent.OpenOptions{Cwd: t.TempDir()}},
	} {
		_, err = core.Resume(ctx, invalid)
		require.Error(t, err)
	}
	copyPath := filepath.Join(dir, "duplicate.jsonl")
	require.NoError(t, os.WriteFile(copyPath, fmt.Appendf(nil, `{"type":"session","id":"01-test","cwd":%q}`, cwd), 0o600))
	opts := agent.ResumeOptions{SessionID: "01-test", OpenOptions: agent.OpenOptions{Cwd: cwd}}
	_, err = core.Resume(ctx, opts)
	require.Error(t, err)
	require.NoError(t, os.Remove(copyPath))
	s, err := core.Resume(ctx, opts)
	require.NoError(t, err)
	require.Equal(t, opts.SessionID, s.ID())
	t.Cleanup(func() { _ = s.Close(context.Background()); _ = core.Stop(context.Background()) })
	_, err = core.Resume(ctx, opts)
	require.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(err))
	stream, err := s.Events()
	require.NoError(t, err)
	in := agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "hello"}}}}
	_, err = s.StartOrSteer(ctx, in)
	require.NoError(t, err)
	require.NoError(t, s.Close(ctx))
	items := make(map[agent.EventType]string)
	for _, want := range []agent.EventType{agent.EventSessionStateUpdate, agent.EventSessionUnsupportedNativeEvent, agent.EventAgentMessageChunk, agent.EventAgentMessage, agent.EventAgentToolCall, agent.EventAgentToolResult, agent.EventSessionUnsupportedNativeEvent} {
		ev, err := stream.Next(ctx)
		require.NoError(t, err)
		assert.Equal(t, want, ev.Type())
		items[want] = ev.ItemID
	}
	_, err = stream.Next(ctx)
	require.ErrorIs(t, err, io.EOF)
	opts.PermissionPreset = agent.PermissionPresetFullAccess
	resumed, err := core.Resume(ctx, opts)
	require.NoError(t, err)
	assert.Equal(t, s.ID(), resumed.ID())
	stream, err = resumed.Events()
	require.NoError(t, err)
	_, err = resumed.StartOrSteer(ctx, in)
	require.NoError(t, err)
	require.NoError(t, resumed.Close(ctx))
	for _, kind := range []agent.EventType{agent.EventSessionStateUpdate, agent.EventSessionUnsupportedNativeEvent, agent.EventAgentMessageChunk, agent.EventAgentMessage, agent.EventAgentToolCall, agent.EventAgentToolResult} {
		event, err := stream.Next(ctx)
		require.NoError(t, err)
		require.Equal(t, kind, event.Type())
		if items[kind] != "" {
			assert.NotEqual(t, items[kind], event.ItemID)
		}
	}
	require.NoError(t, core.Stop(ctx))
}

func TestPiSessionLifecycle(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	for _, preset := range []agent.PermissionPreset{"", agent.PermissionPresetFullAccess} {
		t.Run("preset-"+string(preset), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			core := agentpi.New(agentpi.Config{
				Launch:                 &agentpi.LaunchOptions{Executable: exe, Args: []string{"-test.run=^TestPiRPCPeer$", "--"}, Env: processenv.Declaration{}.WithOverrides("SDK_PI_PEER=1", "SDK_PI_CHECK_OPTIONS=1", "PI_CODING_AGENT_DIR="+t.TempDir())},
				Provider:               "magpie",
				DisableContextSampling: true,
			})
			caps, err := core.Start(ctx)
			require.NoError(t, err)
			session, err := core.Open(ctx, agent.OpenOptions{
				Cwd: t.TempDir(), PermissionPreset: preset,
				Config:                 agent.SessionConfig{Model: "auto/deepseek-v4.1-flash-1017", Effort: "medium"},
				Tools:                  agent.ToolOptions{RestrictLocal: true},
				AdditionalSystemPrompt: "Use the supplied context.",
			})
			require.NoError(t, err)
			t.Cleanup(func() { _ = session.Close(context.Background()); _ = core.Stop(context.Background()) })
			assert.Equal(t, "01-test", session.ID())
			assert.True(t, session.Capabilities().Supports(agent.CapabilityPromptImage))
			assert.True(t, caps.Supports(agent.CapabilityPromptImage))
			assert.True(t, caps.Supports(agent.CapabilityInjectEnvProcess))
			assert.True(t, session.Capabilities().Supports(agent.CapabilityInjectEnvProcess))
			assert.False(t, session.Capabilities().Supports(agent.CapabilityInjectEnvShell))
			assert.False(t, session.Capabilities().Supports(agent.CapabilityPermissionApprovalRequest))
			assert.False(t, session.Capabilities().Supports(agent.CapabilityElicitationForm))
			assert.False(t, session.Capabilities().Supports(agent.CapabilityToolElicitation))
			assert.True(t, session.Capabilities().Supports(agent.CapabilityToolRestrictLocal))
			assert.False(t, session.EffectiveTools().Elicitation)
			assert.True(t, session.EffectiveTools().RestrictLocal)
			_, ok := session.(agent.Injector)
			assert.False(t, ok)
			require.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(core.Stop(ctx)))
			stream, err := session.Events()
			require.NoError(t, err)
			_, err = session.Events()
			require.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(err))
			idle, err := session.Interrupt(ctx, agent.InterruptOptions{})
			require.NoError(t, err)
			assert.Equal(t, agent.InterruptNoActiveWork, idle.Result)

			cfg := session.(agent.ConfigController)
			changed, err := cfg.SetConfig(ctx, agent.ConfigChange{ID: agent.ConfigEffort, Value: "low"})
			require.NoError(t, err)
			require.NotNil(t, changed.Acceptance.NativeAccepted)
			assert.True(t, *changed.Acceptance.NativeAccepted)
			clamped, err := cfg.SetConfig(ctx, agent.ConfigChange{ID: agent.ConfigEffort, Value: "max"})
			require.Equal(t, agent.ErrorUnsupported, agent.CodeOf(err))
			require.NotNil(t, clamped.Acceptance.NativeAccepted)
			assert.True(t, *clamped.Acceptance.NativeAccepted)
			model, err := cfg.SetConfig(ctx, agent.ConfigChange{ID: agent.ConfigModel, Value: "auto/another-model"})
			require.NoError(t, err)
			require.NotNil(t, model.Acceptance.NativeAccepted)
			assert.True(t, *model.Acceptance.NativeAccepted)
			input := agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "hello"}}}}
			receipt, err := session.StartOrSteer(ctx, input)
			require.NoError(t, err)
			assert.Equal(t, agent.InputAppliedNewWork, receipt.Result)
			require.NotEmpty(t, receipt.Submission)
			assert.True(t, *receipt.Acceptance.NativeAccepted)
			ev, err := stream.Next(ctx)
			require.NoError(t, err)
			assert.Equal(t, agent.EventSessionStateUpdate, ev.Type())
			ev, err = stream.Next(ctx)
			require.NoError(t, err)
			assert.Equal(t, agent.EventSessionUnsupportedNativeEvent, ev.Type()) // message_start
			ev, err = stream.Next(ctx)
			require.NoError(t, err)
			assert.Equal(t, agent.EventAgentMessageChunk, ev.Type())
			chunkID := ev.ItemID
			messageID := ev.Payload.(agent.MessageChunk).MessageID
			ev, err = stream.Next(ctx)
			require.NoError(t, err)
			assert.Equal(t, agent.EventAgentMessage, ev.Type())
			assert.NotEqual(t, chunkID, ev.ItemID)
			assert.Equal(t, messageID, ev.Payload.(agent.AgentMessage).MessageID)
			ev, err = stream.Next(ctx)
			require.NoError(t, err)
			assert.Equal(t, agent.EventAgentToolCall, ev.Type())
			ev, err = stream.Next(ctx)
			require.NoError(t, err)
			assert.Equal(t, agent.EventAgentToolResult, ev.Type())
			ev, err = stream.Next(ctx)
			require.NoError(t, err)
			raw := ev.Payload.(agent.UnsupportedNativeEventPayload)
			assert.Equal(t, "pi", raw.AgentType)
			assert.JSONEq(t, `{"type":"future_event","future":{"priority":7,"values":[1,true,null]}}`, string(raw.Raw))
			image := agent.ContentBlock{Image: &agent.ContentBlockImage{Data: "aGk=", MIMEType: "image/png"}}
			joined, err := session.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{input.Content[0], image}})
			require.NoError(t, err)
			assert.Equal(t, agent.InputAppliedBestEffort, joined.Result)
			handled, err := session.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "/fixture"}}}})
			require.NoError(t, err)
			assert.Equal(t, agent.InputAppliedBestEffort, handled.Result)
			stopped, err := session.Interrupt(ctx, agent.InterruptOptions{})
			require.NoError(t, err)
			assert.Equal(t, agent.InterruptAcknowledged, stopped.Result)
			assert.Equal(t, receipt.Submission, stopped.Target)
			ev, err = stream.Next(ctx)
			require.NoError(t, err)
			state := ev.Payload.(agent.StateUpdatePayload)
			require.Equal(t, agent.StateIdle, *state.State)
			assert.Equal(t, "aborted", state.StopReason)
			after, err := session.Interrupt(ctx, agent.InterruptOptions{})
			require.NoError(t, err)
			assert.Equal(t, agent.InterruptNoActiveWork, after.Result)
			continued, err := session.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "continue"}}}})
			require.NoError(t, err)
			assert.Equal(t, agent.InputAppliedNewWork, continued.Result)
			assert.NotEqual(t, receipt.Submission, continued.Submission)
			for _, eventType := range []agent.EventType{
				agent.EventSessionStateUpdate, agent.EventSessionUnsupportedNativeEvent,
				agent.EventAgentMessage, agent.EventSessionStateUpdate,
			} {
				ev, err = stream.Next(ctx)
				require.NoError(t, err)
				require.Equal(t, eventType, ev.Type())
			}
			state = ev.Payload.(agent.StateUpdatePayload)
			require.Equal(t, agent.StateIdle, *state.State)
			assert.Equal(t, "stop", state.StopReason)
			_, err = session.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "fail"}}}})
			require.NoError(t, err)
			for _, eventType := range []agent.EventType{
				agent.EventSessionStateUpdate, agent.EventSessionUnsupportedNativeEvent,
				agent.EventSessionUnsupportedNativeEvent, agent.EventSessionError,
				agent.EventSessionUnsupportedNativeEvent, agent.EventSessionStateUpdate,
			} {
				ev, err = stream.Next(ctx)
				require.NoError(t, err)
				require.Equal(t, eventType, ev.Type())
			}
			state = ev.Payload.(agent.StateUpdatePayload)
			require.Equal(t, agent.StateIdle, *state.State)
			assert.Equal(t, "error", state.StopReason)
			require.NotNil(t, state.Error)
			assert.Equal(t, "connection lost", state.Error.Message)
			require.NoError(t, session.Close(ctx))
			require.NoError(t, core.Stop(ctx))
		})
	}
}
