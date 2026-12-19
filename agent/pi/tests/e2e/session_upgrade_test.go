//go:build darwin || linux

package e2e_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentpi "github.com/zoumo/agent-sdk-go/agent/pi"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/historytest"
	pie2e "github.com/zoumo/agent-sdk-go/internal/testsupport/pi/e2e"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestOfficialPiSessionUpgrade(t *testing.T) {
	cases := []struct{ version, executableEnv string }{
		{"1.6.0", "PI_E2E_LEGACY_1_6_CLI"},
		{"1.8.0", "PI_E2E_LEGACY_1_8_CLI"},
	}
	for _, test := range cases {
		t.Run(test.version+"_to_1.10.0", func(t *testing.T) {
			legacy := pie2e.CLIAtVersion(t, test.executableEnv, test.version)
			current := pie2e.CLIAtVersion(t, "AGENT_SDK_TEST_PI_CLI", "1.10.0")
			testSessionUpgrade(t, legacy, current)
		})
	}
}

func TestOfficialPiSessionUpgradeFrom19(t *testing.T) {
	legacy := pie2e.CLIAtVersion(t, "PI_E2E_LEGACY_1_9_CLI", "1.9.0")
	current := pie2e.CLIAtVersion(t, "AGENT_SDK_TEST_PI_CLI", "1.10.0")
	testSessionUpgrade(t, legacy, current)
}

func TestOfficialPiSessionExtensionMinimum(t *testing.T) {
	for _, target := range []struct {
		version, executableEnv string
		wantUnsupported        bool
	}{
		{"1.8.0", "PI_E2E_LEGACY_1_8_CLI", true},
		{"1.9.0", "PI_E2E_LEGACY_1_9_CLI", true},
		{"1.10.0", "AGENT_SDK_TEST_PI_CLI", false},
	} {
		t.Run(target.version, func(t *testing.T) {
			executable := pie2e.CLIAtVersion(t, target.executableEnv, target.version)
			root, home := t.TempDir(), t.TempDir()
			t.Setenv("TMPDIR", root)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			core := agentpi.New(agentpi.Config{
				Launch: &agentpi.LaunchOptions{Executable: executable, Args: []string{"--offline", "--no-extensions", "--no-mcp", "--no-skills", "--no-context-files", "--no-prompt-templates", "--no-approve"}, Env: processenv.Complete([]string{
					"PATH=" + os.Getenv("PATH"), "HOME=" + home, "PI_CODING_AGENT_DIR=" + home,
					"PI_CODING_AGENT_SESSION_DIR=" + t.TempDir(),
				})},
				DisableContextSampling: true,
			})
			_, err := core.Start(ctx)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, core.Stop(context.Background())) })
			session, err := core.Open(ctx, agent.OpenOptions{
				Cwd: t.TempDir(), ShellEnv: map[string]string{"SDK_PI_PROBE_SHELL": "minimum-version"},
			})
			if session != nil {
				t.Cleanup(func() { _ = session.Close(context.Background()) })
			}
			if target.wantUnsupported {
				require.Nil(t, session)
				var failure *agent.Error
				require.ErrorAs(t, err, &failure)
				require.Equal(t, agent.ErrorUnsupported, failure.Code)
				require.Equal(t, "pi_session_extension_unavailable", failure.Reason)
				require.Contains(t, failure.Message, "requires Pi >= 1.10.0")
			} else {
				require.NoError(t, err)
				require.NotNil(t, session)
				require.True(t, session.Capabilities().Supports(agent.CapabilityInjectEnvShell))
				assertPiExtensionCount(t, root, 1)
				require.NoError(t, session.Close(ctx))
			}
			assertPiExtensionCount(t, root, 0)
		})
	}
}

func testSessionUpgrade(t *testing.T, legacy, current string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cwd, configDir, sessionDir := t.TempDir(), t.TempDir(), t.TempDir()
	calls := make(chan string, 8)
	server := httptest.NewServer(injectModel(calls, nil, ctx.Done()))
	t.Cleanup(server.Close)
	const provider = "localupgrade"
	const prompt, reply = "SEED_REQUEST", "SEED_RESULT"
	models := fmt.Sprintf(`{"providers":{%q:{"api":"openai-completions","apiKey":"loopback-only","baseUrl":%q,"models":[{"id":"fixture"}]}}}`, provider, server.URL+"/v1")
	require.NoError(t, os.WriteFile(filepath.Join(configDir, "models.json"), []byte(models), 0o600))
	startCore := func(executable string, enableInject bool) *agentpi.Core {
		core := agentpi.New(agentpi.Config{
			Launch: &agentpi.LaunchOptions{Executable: executable, Args: []string{"--offline", "--no-extensions", "--no-mcp", "--no-skills", "--no-context-files", "--no-prompt-templates", "--no-approve"}, Env: processenv.Complete([]string{
				"PATH=" + os.Getenv("PATH"), "HOME=" + configDir,
				"PI_CODING_AGENT_DIR=" + configDir, "PI_CODING_AGENT_SESSION_DIR=" + sessionDir,
			})},
			Provider:               provider,
			DisableContextSampling: true,
			EnableInject:           enableInject,
		})
		_, err := core.Start(ctx)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, core.Stop(context.Background())) })
		return core
	}
	options := agent.OpenOptions{
		Cwd: cwd, Config: agent.SessionConfig{Model: "fixture"}, Tools: agent.ToolOptions{RestrictLocal: true},
	}
	original := startCore(legacy, false)
	saved, err := original.Open(ctx, options)
	require.NoError(t, err)
	t.Cleanup(func() { _ = saved.Close(context.Background()) })
	originalEvents, err := saved.Events()
	require.NoError(t, err)
	submit(t, ctx, saved, prompt, agent.InputApplied)
	require.Equal(t, prompt, readModelCall(t, ctx, calls))
	require.Equal(t, reply, collectUntilIdle(t, ctx, originalEvents).assistantText)
	require.NoError(t, saved.Close(ctx))
	require.NoError(t, original.Stop(ctx))

	upgraded := startCore(current, true)
	resume := agent.ResumeOptions{SessionID: saved.ID(), OpenOptions: options}
	resumed, err := upgraded.Resume(ctx, resume)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resumed.Close(context.Background()) })
	require.Equal(t, saved.ID(), resumed.ID())
	require.NoError(t, resumed.Close(ctx))

	replayed, err := upgraded.ResumeWithReplay(ctx, resume)
	require.NoError(t, err)
	t.Cleanup(func() { _ = replayed.Close(context.Background()) })
	require.Equal(t, saved.ID(), replayed.ID())
	require.Equal(t, saved.ID(), replayed.ReplaySource().SessionID)
	stream, err := replayed.Events()
	require.NoError(t, err)
	var messages []string
	completed, err := historytest.Drain(ctx, stream, func(_ context.Context, event agent.Event) error {
		var content []agent.ContentBlock
		switch payload := event.Payload.(type) {
		case agent.UserMessage:
			content = payload.Content
		case agent.AgentMessage:
			content = payload.Content
		}
		for _, block := range content {
			if block.Text != nil {
				messages = append(messages, block.Text.Text)
			}
		}
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, "get_entries_parent_chain", completed.Verification)
	require.Equal(t, []string{prompt, reply}, messages)
	expectNoModelCall(t, calls)

	submit(t, ctx, replayed, prompt, agent.InputApplied)
	require.Equal(t, prompt+"\n"+prompt, readModelCall(t, ctx, calls))
	live := collectUntilIdle(t, ctx, stream)
	require.Equal(t, reply, live.assistantText)
	for _, event := range live.events {
		require.Nil(t, event.Replay)
	}
	expectNoModelCall(t, calls)
	require.NoError(t, replayed.Close(ctx))
	require.NoError(t, upgraded.Stop(ctx))
	t.Logf("Resumed, replayed, and continued Session %s from the older Pi CLI", saved.ID())
}
