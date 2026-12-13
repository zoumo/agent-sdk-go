package agentpi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentpi "github.com/zoumo/agent-sdk-go/agent/pi"
	"github.com/zoumo/agent-sdk-go/agent/pi/tests/pipeer"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestPiCoreCapabilities(t *testing.T) {
	core := agentpi.New(agentpi.Config{Launch: &agentpi.LaunchOptions{Executable: filepath.Join(t.TempDir(), "unreachable")}})
	capabilities, err := core.Start(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { _ = core.Stop(context.Background()) })
	assert.True(t, capabilities.Supports(agent.CapabilityPromptImage))
	assert.False(t, capabilities.Supports(agent.CapabilityPromptAudio))
	assert.False(t, capabilities.Supports(agent.CapabilityPromptResource))
	assert.False(t, capabilities.Supports(agent.CapabilityPromptResourceLink))
	assert.True(t, capabilities.Supports(agent.CapabilityPermissionApprovalRequest))
	assert.True(t, capabilities.Supports(agent.CapabilityPermissionPresetFullAccess))
	assert.False(t, capabilities.Supports(agent.CapabilityPermissionPresetManualReview))
	assert.False(t, capabilities.Supports(agent.CapabilityPermissionPresetAutoReview))
	assert.True(t, capabilities.Supports(agent.CapabilityElicitationForm))
	assert.False(t, capabilities.Supports(agent.CapabilityElicitationURL))
	assert.True(t, capabilities.Supports(agent.CapabilityToolElicitation))
	assert.True(t, capabilities.Supports(agent.CapabilityToolRestrictLocal))
	assert.False(t, capabilities.Supports(agent.CapabilityToolDynamicTools))
	assert.True(t, capabilities.Supports(agent.CapabilityInjectEnvProcess))
	assert.Equal(t, runtime.GOOS == "darwin" || runtime.GOOS == "linux",
		capabilities.Supports(agent.CapabilityInjectEnvShell))
	assert.False(t, capabilities.Supports(agent.CapabilityWorkspaceAdditionalDirs))
	assert.False(t, capabilities.Supports(agent.CapabilityTracePrompt))

	capabilities.Prompt.Image = false
	capabilities.Elicitation.Form = false
	repeated, err := core.Start(t.Context())
	require.NoError(t, err)
	assert.False(t, capabilities.Supports(agent.CapabilityPromptImage))
	assert.False(t, capabilities.Supports(agent.CapabilityElicitationForm))
	assert.True(t, repeated.Supports(agent.CapabilityPromptImage))
	assert.True(t, repeated.Supports(agent.CapabilityElicitationForm))
}

func TestPiDisableSubagentsIsRejectedBeforeLaunchAndDoesNotChangeDefaults(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	cwd, dir := t.TempDir(), t.TempDir()
	const sessionID = "01-test"
	file := filepath.Join(dir, "saved.jsonl")
	history := fmt.Appendf(nil, `{"type":"session","id":%q,"cwd":%q}`+"\n", sessionID, cwd)
	require.NoError(t, os.WriteFile(file, history, 0o600))
	core := agentpi.New(agentpi.Config{
		Launch:                 &agentpi.LaunchOptions{Executable: exe, Args: []string{"-test.run=^TestPiRPCPeer$", "--"}, Env: processenv.Declaration{}.WithOverrides("SDK_PI_PEER=1", "PI_CODING_AGENT_SESSION_DIR="+dir)},
		DisableContextSampling: true,
	})
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	_, err = core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })
	for _, tc := range []struct {
		name   string
		saved  bool
		attach func(agent.OpenOptions) (agent.Session, error)
	}{
		{name: "open", attach: func(opts agent.OpenOptions) (agent.Session, error) {
			return core.Open(ctx, opts)
		}},
		{name: "resume", saved: true, attach: func(opts agent.OpenOptions) (agent.Session, error) {
			return core.Resume(ctx, agent.ResumeOptions{OpenOptions: opts, SessionID: sessionID})
		}},
		{name: "resume with replay", saved: true, attach: func(opts agent.OpenOptions) (agent.Session, error) {
			return core.ResumeWithReplay(ctx, agent.ResumeOptions{OpenOptions: opts, SessionID: sessionID})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "launched")
			options := agent.OpenOptions{
				Cwd: cwd, Tools: agent.ToolOptions{DisableSubagents: true},
				ProcessEnv: map[string]string{"SDK_PI_LAUNCH_MARKER": marker},
			}
			if tc.saved {
				options.ProcessEnv["SDK_PI_EXPECT_SESSION"] = file
			}
			session, err := tc.attach(options)
			var classified *agent.Error
			require.ErrorAs(t, err, &classified)
			assert.Equal(t, agent.ErrorUnsupported, classified.Code)
			assert.Equal(t, agent.ErrorReasonDisableSubagentsUnsupported, classified.Reason)
			assert.Nil(t, session)
			assert.NoFileExists(t, marker)

			options.Tools.DisableSubagents = false
			session, err = tc.attach(options)
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, session.Close(context.Background())) })
			assert.Equal(t, sessionID, session.ID())
			assert.FileExists(t, marker)
		})
	}
}

func TestPiRejectsDynamicToolsBeforeLaunch(t *testing.T) {
	core := agentpi.New(agentpi.Config{Launch: &agentpi.LaunchOptions{Executable: filepath.Join(t.TempDir(), "unreachable")}})
	_, err := core.Start(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })
	options := agent.OpenOptions{Cwd: t.TempDir(), DynamicTools: []agent.DynamicTool{{
		Name: "read", Description: "Read a value", InputSchema: json.RawMessage(`{"type":"object"}`),
		Handler: func(context.Context, json.RawMessage) (string, error) { return "value", nil },
	}}}
	resume := agent.ResumeOptions{OpenOptions: options, SessionID: "saved"}
	for _, attach := range []func() error{
		func() error { _, err := core.Open(t.Context(), options); return err },
		func() error { _, err := core.Resume(t.Context(), resume); return err },
		func() error { _, err := core.ResumeWithReplay(t.Context(), resume); return err },
	} {
		var e *agent.Error
		require.ErrorAs(t, attach(), &e)
		assert.Equal(t, agent.ErrorUnsupported, e.Code)
		assert.Equal(t, agent.ErrorReasonDynamicToolsUnsupported, e.Reason)
	}
	options.DynamicTools[0].Handler = nil
	_, err = core.Open(t.Context(), options)
	assert.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
}

func TestPiSessionCapabilitiesNarrow(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	core := agentpi.New(agentpi.Config{
		Launch:                 &agentpi.LaunchOptions{Executable: exe, Args: []string{"-test.run=^TestPiRPCPeer$", "--"}, Env: processenv.Declaration{}.WithOverrides("SDK_PI_PEER=1", "PI_CODING_AGENT_SESSION_DIR="+t.TempDir())},
		DisableContextSampling: true,
	})
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	_, err = core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = core.Stop(context.Background()) })

	for _, tc := range []struct {
		name           string
		tools          agent.ToolOptions
		specific       agentpi.SessionOptions
		shellEnv       bool
		approval       bool
		elicitation    bool
		effectiveTools agent.EffectiveTools
		shell          bool
	}{
		{
			name:           "defaults",
			effectiveTools: agent.EffectiveTools{},
		},
		{
			name:           "approval without elicitation",
			tools:          agent.ToolOptions{Elicitation: new(false)},
			specific:       agentpi.SessionOptions{ToolApproval: true},
			approval:       true,
			effectiveTools: agent.EffectiveTools{},
		},
		{
			name:           "explicit elicitation",
			tools:          agent.ToolOptions{Elicitation: new(true)},
			elicitation:    true,
			effectiveTools: agent.EffectiveTools{Elicitation: true},
		},
		{
			name:           "approval and explicit elicitation",
			tools:          agent.ToolOptions{Elicitation: new(true)},
			specific:       agentpi.SessionOptions{ToolApproval: true},
			approval:       true,
			elicitation:    true,
			effectiveTools: agent.EffectiveTools{Elicitation: true},
		},
		{
			name:           "restricted local tools",
			tools:          agent.ToolOptions{RestrictLocal: true},
			effectiveTools: agent.EffectiveTools{RestrictLocal: true},
		},
		{
			name:           "shell environment",
			shellEnv:       true,
			effectiveTools: agent.EffectiveTools{},
			shell:          true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.shellEnv && runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
				t.Skip("Pi ShellEnv requires macOS or Linux")
			}
			options := agent.OpenOptions{Cwd: t.TempDir(), Tools: tc.tools}
			if tc.shellEnv {
				options.ShellEnv = map[string]string{"SDK_PI_PROBE_SHELL": "capability"}
			}
			s, err := core.OpenWithOptions(ctx, options, tc.specific)
			require.NoError(t, err)
			t.Cleanup(func() { _ = s.Close(context.Background()) })
			capabilities := s.Capabilities()
			assert.True(t, capabilities.Supports(agent.CapabilityPromptImage))
			assert.True(t, capabilities.Supports(agent.CapabilityInjectEnvProcess))
			assert.Equal(t, tc.shell, capabilities.Supports(agent.CapabilityInjectEnvShell))
			assert.Equal(t, tc.approval, capabilities.Supports(agent.CapabilityPermissionApprovalRequest))
			assert.True(t, capabilities.Supports(agent.CapabilityPermissionPresetFullAccess))
			assert.False(t, capabilities.Supports(agent.CapabilityPermissionPresetManualReview))
			assert.False(t, capabilities.Supports(agent.CapabilityPermissionPresetAutoReview))
			assert.Equal(t, tc.elicitation, capabilities.Supports(agent.CapabilityElicitationForm))
			assert.Equal(t, tc.elicitation, capabilities.Supports(agent.CapabilityToolElicitation))
			assert.True(t, capabilities.Supports(agent.CapabilityToolRestrictLocal))
			assert.Equal(t, tc.effectiveTools, s.EffectiveTools())

			capabilities.Permissions.Presets.FullAccess = false
			capabilities.Tools.RestrictLocal = false
			fresh := s.Capabilities()
			assert.True(t, fresh.Supports(agent.CapabilityPermissionPresetFullAccess))
			assert.True(t, fresh.Supports(agent.CapabilityToolRestrictLocal))
			require.NoError(t, s.Close(ctx))
		})
	}
}

func TestPermissionPresetsBeforeLaunch(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	for _, preset := range []agent.PermissionPreset{agent.PermissionPresetManualReview, agent.PermissionPresetAutoReview} {
		t.Run(string(preset), func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "launched")
			dir, cwd := t.TempDir(), t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, "old.jsonl"), fmt.Appendf(nil, `{"type":"session","id":"old","cwd":%q}`, cwd), 0o600))
			core := agentpi.New(agentpi.Config{
				Launch:                 &agentpi.LaunchOptions{Executable: exe, Args: []string{"-test.run=^TestPiRPCPeer$", "--"}, Env: processenv.Declaration{}.WithOverrides("SDK_PI_PEER=1", "SDK_PI_LAUNCH_MARKER="+marker, "PI_CODING_AGENT_SESSION_DIR="+dir)},
				DisableContextSampling: true,
			})
			ctx := t.Context()
			_, err := core.Start(ctx)
			require.NoError(t, err)
			options := agent.OpenOptions{Cwd: cwd, PermissionPreset: preset}
			_, err = core.Open(ctx, options)
			require.Equal(t, agent.ErrorUnsupported, agent.CodeOf(err))
			_, err = core.Resume(ctx, agent.ResumeOptions{SessionID: "old", OpenOptions: options})
			require.Equal(t, agent.ErrorUnsupported, agent.CodeOf(err))
			_, err = core.OpenWithOptions(ctx, options, agentpi.SessionOptions{ToolApproval: true})
			require.Equal(t, agent.ErrorUnsupported, agent.CodeOf(err))
			assert.NoFileExists(t, marker)
			require.NoError(t, core.Stop(ctx))
		})
	}
}

func openPiInterruptSession(t *testing.T, abort string) (context.Context, agent.Session) {
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	core := agentpi.New(agentpi.Config{
		Launch: &agentpi.LaunchOptions{
			Executable: exe, Args: []string{"-test.run=^TestPiRPCPeer$", "--"},
			Env: processenv.Declaration{}.WithOverrides("SDK_PI_PEER=1", "SDK_PI_ABORT="+abort, "PI_CODING_AGENT_SESSION_DIR="+t.TempDir()),
		},
		DisableContextSampling: true,
	})
	_, err = core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = core.Stop(context.Background()) })
	session, err := core.Open(ctx, agent.OpenOptions{Cwd: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close(context.Background()) })
	return ctx, session
}

func TestPiInterruptFailure(t *testing.T) {
	for _, scenario := range []struct {
		name     string
		code     agent.ErrorCode
		accepted *bool
	}{
		{"reject", agent.ErrorNativeRejected, new(false)},
		{"disconnect", agent.ErrorOutcomeUnknown, nil},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			ctx, session := openPiInterruptSession(t, scenario.name)
			unsupported, err := session.Interrupt(ctx, agent.InterruptOptions{OncePerTarget: true})
			require.Equal(t, agent.ErrorUnsupported, agent.CodeOf(err))
			require.Equal(t, new(false), unsupported.Acceptance.Sent)
			input, err := session.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "hello"}}}})
			require.NoError(t, err)
			receipt, err := session.Interrupt(ctx, agent.InterruptOptions{})
			require.Equal(t, scenario.code, agent.CodeOf(err))
			assert.Equal(t, agent.InterruptReceipt{
				Target:     input.Submission,
				Acceptance: agent.Acceptance{Sent: new(true), NativeAccepted: scenario.accepted},
			}, receipt)
		})
	}
}

func TestPiSettledBeforeStartedReply(t *testing.T) {
	ctx, session := openPiInterruptSession(t, "")
	stream, err := session.Events()
	require.NoError(t, err)

	type result struct {
		receipt agent.InputReceipt
		err     error
	}
	input := agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "settle before reply"}}}}
	replies := make(chan result, 1)
	go func() {
		receipt, err := session.StartOrSteer(ctx, input)
		replies <- result{receipt: receipt, err: err}
	}()
	for _, want := range []agent.SessionState{agent.StateRunning, agent.StateIdle} {
		event, err := stream.Next(ctx)
		require.NoError(t, err)
		payload, ok := event.Payload.(agent.StateUpdatePayload)
		require.True(t, ok)
		require.Equal(t, &want, payload.State)
	}
	busy, err := session.StartOrSteer(ctx, input)
	require.NoError(t, err)
	assert.Equal(t, agent.InputNotApplied, busy.Result)
	assert.Equal(t, new(false), busy.Acceptance.Sent)

	// The peer waits for this command before sending the held prompt reply.
	_, err = session.(agent.ConfigController).SetConfig(ctx, agent.ConfigChange{ID: agent.ConfigEffort, Value: "low"})
	require.NoError(t, err)
	got := <-replies
	require.NoError(t, got.err)
	assert.Equal(t, agent.InputAppliedNewWork, got.receipt.Result)
	assert.Equal(t, new(true), got.receipt.Acceptance.NativeAccepted)
	assert.NotEmpty(t, got.receipt.Submission)
	stopped, err := session.Interrupt(ctx, agent.InterruptOptions{})
	require.NoError(t, err)
	assert.Equal(t, agent.InterruptNoActiveWork, stopped.Result)
	assert.Equal(t, agent.Acceptance{Sent: new(false)}, stopped.Acceptance)
	assert.Empty(t, stopped.Target)

	next, err := session.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "hello"}}}})
	require.NoError(t, err)
	require.Equal(t, agent.InputAppliedNewWork, next.Result)
	assert.NotEqual(t, got.receipt.Submission, next.Submission)
	canceled, stop := context.WithCancel(ctx)
	stop()
	unsent, err := session.Interrupt(canceled, agent.InterruptOptions{})
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, agent.InterruptReceipt{Target: next.Submission, Acceptance: agent.Acceptance{Sent: new(false)}}, unsent)
	stopped, err = session.Interrupt(ctx, agent.InterruptOptions{})
	require.NoError(t, err)
	assert.Equal(t, agent.Acceptance{Sent: new(true), NativeAccepted: new(true)}, stopped.Acceptance)
	assert.Equal(t, agent.InterruptAcknowledged, stopped.Result)
	assert.Equal(t, next.Submission, stopped.Target)
}

func TestPiMessageEndMetadataIsolation(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	core := agentpi.New(agentpi.Config{
		Launch:                 &agentpi.LaunchOptions{Executable: exe, Args: []string{"-test.run=^TestPiRPCPeer$", "--"}, Env: processenv.Declaration{}.WithOverrides("SDK_PI_PEER=1", "PI_CODING_AGENT_SESSION_DIR="+t.TempDir())},
		DisableContextSampling: true,
	})
	_, err = core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = core.Stop(context.Background()) })
	session, err := core.Open(ctx, agent.OpenOptions{Cwd: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close(context.Background()) })
	stream, err := session.Events()
	require.NoError(t, err)
	_, err = session.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "think and answer"}}}})
	require.NoError(t, err)
	for _, want := range []agent.EventType{agent.EventSessionStateUpdate, agent.EventSessionNativeEvent} {
		event, err := stream.Next(ctx)
		require.NoError(t, err)
		require.Equal(t, want, event.Type())
	}
	expanded, err := stream.Next(ctx)
	require.NoError(t, err)
	require.Equal(t, agent.NativeEventExpanded, expanded.Payload.(agent.NativeEventPayload).Reason)
	require.NotNil(t, expanded.Native)
	thinking, err := stream.Next(ctx)
	require.NoError(t, err)
	require.Equal(t, agent.EventAgentThinking, thinking.Type())
	message, err := stream.Next(ctx)
	require.NoError(t, err)
	require.Equal(t, agent.EventAgentMessage, message.Type())
	require.NoError(t, session.Close(ctx))

	thinkingPi, ok := thinking.Meta["pi"].(map[string]any)
	require.True(t, ok)
	messagePi, ok := message.Meta["pi"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "message_end", thinkingPi["nativeType"])
	require.Equal(t, "message_end", messagePi["nativeType"])

	thinking.Meta["consumer"] = true
	thinkingPi["nativeType"] = "modified"
	assert.NotContains(t, message.Meta, "consumer")
	assert.Equal(t, "message_end", messagePi["nativeType"])
}

// TestPiRPCPeer runs only as a purpose-built test subprocess.
func TestPiRPCPeer(t *testing.T) {
	if os.Getenv("SDK_PI_PEER") != "1" {
		return
	}
	pipeer.Serve()
}
