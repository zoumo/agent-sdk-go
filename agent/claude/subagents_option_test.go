package agentclaude_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentclaude "github.com/zoumo/agent-sdk-go/agent/claude"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/historytest"
)

func TestClaudeDisableSubagentsPerAttachment(t *testing.T) {
	const workflows = "CLAUDE_CODE_DISABLE_WORKFLOWS"
	for _, operation := range []string{"open", "resume", "resume with replay"} {
		t.Run(operation, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cwd, configDir := t.TempDir(), newResumeConfigDir(t)
			dir := t.TempDir()
			argvPath, envPath := filepath.Join(dir, "argv.json"), filepath.Join(dir, "env.json")
			saved := strings.NewReplacer("SID", claudeResumePeerSessionID, "\"CWD\"", resumeFrame(t, cwd)).Replace(retainedRoot + "\n" +
				`{"type":"assistant","uuid":"old-agent","parentUuid":"root","sessionId":"SID","message":{"id":"old-response","role":"assistant","content":[{"type":"tool_use","id":"old-call","name":"Agent","input":{}}]}}` + "\n")
			transcript := writeResumeSource(t, configDir, resumeProjectKey(t, cwd), claudeResumePeerSessionID, saved)
			peer := newClaudeResumePeer(t, claudeResumePeerScenario{
				CWD:             cwd,
				TranscriptPath:  transcript,
				ArgvPath:        argvPath,
				EnvironmentKeys: []string{workflows},
				SessionEnvPath:  envPath,
				Frames:          []string{resumeInitFrame(t, claudeResumePeerSessionIDID, cwd)},
				AfterStatus: []string{
					`{"type":"system","subtype":"task_started","session_id":"__SESSION_ID__","task_id":"existing","task_type":"local_agent","tool_use_id":"old-call"}`,
					`{"type":"assistant","session_id":"__SESSION_ID__","agent_id":"existing","parent_tool_use_id":"old-call","uuid":"old-child-frame","apiBlockIndex":0,"message":{"id":"old-child","role":"assistant","content":[{"type":"text","text":"report from an existing child"}]}}`,
				},
			})
			provider := newResumeProvider(t, peer.CLIPath, peer.Env, configDir, 2*time.Second)
			attach := func(tools agent.ToolOptions) {
				t.Helper()
				opts := agent.OpenOptions{
					Cwd: cwd, Tools: tools,
					ProcessEnv: map[string]string{"CLAUDE_CONFIG_DIR": configDir, workflows: "0"},
				}
				resume := agent.ResumeOptions{OpenOptions: opts, SessionID: claudeResumePeerSessionID}
				var session agent.Session
				var err error
				switch operation {
				case "open":
					session, err = provider.Open(ctx, opts)
				case "resume":
					session, err = provider.Resume(ctx, resume)
				case "resume with replay":
					session, err = provider.ResumeWithReplay(ctx, resume)
				}
				require.NoError(t, err)
				closeSessionOnCleanup(t, session)

				var deny []string
				argv := readClaudeArgv(t, argvPath)
				for _, arg := range argv {
					if strings.HasPrefix(arg, "--disallowedTools=") {
						deny = append(deny, arg)
					}
					assert.False(t, strings.HasPrefix(arg, "--tools="), "unexpected allowlist %s", arg)
				}
				data, err := os.ReadFile(envPath)
				require.NoError(t, err)
				var env map[string]string
				require.NoError(t, json.Unmarshal(data, &env))
				var observation claudeResumePeerObservation
				data, err = os.ReadFile(peer.Observation)
				require.NoError(t, err)
				require.NoError(t, json.Unmarshal(data, &observation))
				require.NotNil(t, observation.ForwardSubagentText)
				assert.True(t, *observation.ForwardSubagentText)

				if tools.DisableSubagents {
					assert.Equal(t, []string{"--disallowedTools=AskUserQuestion,Bash,PowerShell,Read,Glob,Grep,Write,Edit,NotebookEdit,EnterWorktree,ExitWorktree,Agent,Task,Workflow"}, deny)
					assert.Contains(t, argv, "--disable-slash-commands")
					assert.Equal(t, "1", env[workflows])
					assert.Equal(t, agent.EffectiveTools{RestrictLocal: true}, session.EffectiveTools())
					if operation != "open" {
						assertClaudeSubagentHistory(t, ctx, session)
					}
				} else {
					assert.Empty(t, deny)
					assert.NotContains(t, argv, "--disable-slash-commands")
					assert.Equal(t, "0", env[workflows])
					assert.Equal(t, agent.EffectiveTools{Elicitation: true}, session.EffectiveTools())
				}
				require.NoError(t, session.Close(ctx))
			}
			attach(agent.ToolOptions{DisableSubagents: true, RestrictLocal: true, Elicitation: new(false)})
			attach(agent.ToolOptions{})
		})
	}
}

func assertClaudeSubagentHistory(t *testing.T, ctx context.Context, session agent.Session) {
	t.Helper()
	stream, err := session.Events()
	require.NoError(t, err)
	if _, replays := session.(agent.ReplaySession); replays {
		var retainedCall bool
		_, err := historytest.Drain(ctx, stream, func(_ context.Context, event agent.Event) error {
			if call, ok := event.Payload.(agent.ToolCallPayload); ok && event.ItemID == "old-call" {
				retainedCall = true
				assert.Equal(t, "Agent", call.ToolName)
			}
			return nil
		})
		require.NoError(t, err)
		assert.True(t, retainedCall, "missing retained Agent call")
	}
	for {
		event, err := stream.Next(ctx)
		require.NoError(t, err)
		if message, ok := event.Payload.(agent.AgentMessage); ok {
			require.Len(t, message.Content, 1)
			require.NotNil(t, message.Content[0].Text)
			assert.Equal(t, "report from an existing child", message.Content[0].Text.Text)
			assert.Nil(t, event.Replay)
			meta, ok := event.Meta["claude"].(map[string]any)
			require.True(t, ok)
			assert.Equal(t, "existing", meta["agentId"])
			assert.Equal(t, "old-call", meta["parentToolUseId"])
			return
		}
	}
}

func TestClaudeDisableSubagentsKeepsNativeRejection(t *testing.T) {
	peer := newClaudeResumePeer(t, claudeResumePeerScenario{InitializeError: true})
	provider := newResumeProvider(t, peer.CLIPath, peer.Env, newResumeConfigDir(t), 2*time.Second)
	_, err := provider.Open(t.Context(), agent.OpenOptions{Cwd: t.TempDir(), Tools: agent.ToolOptions{DisableSubagents: true}})
	var rejection *agent.Error
	require.ErrorAs(t, err, &rejection)
	assert.Equal(t, agent.ErrorNativeRejected, rejection.Code)
	assert.Equal(t, agent.ErrorReasonForCode("open", agent.ErrorNativeRejected), rejection.Reason)
}

func TestClaudeDisableSubagentsRejectsUnsupportedCLI(t *testing.T) {
	cwd, configDir := t.TempDir(), newResumeConfigDir(t)
	peer := newClaudeResumePeer(t, claudeResumePeerScenario{VersionOutput: "2.1.292 (Claude Code)\n"})
	core := newResumeProvider(t, peer.CLIPath, peer.Env, configDir, 2*time.Second)
	opts := agent.OpenOptions{Cwd: cwd, Tools: agent.ToolOptions{DisableSubagents: true}}
	resume := agent.ResumeOptions{OpenOptions: opts, SessionID: claudeResumePeerSessionID}
	for _, attach := range []struct {
		name   string
		reason string
		call   func() error
	}{
		{"open", agent.ErrorReasonForCode("open", agent.ErrorUnsupported), func() error { _, err := core.Open(t.Context(), opts); return err }},
		{"resume", agentclaude.ErrorReasonResumeVersionUnsupported, func() error { _, err := core.Resume(t.Context(), resume); return err }},
		{"resume with replay", agentclaude.ErrorReasonResumeVersionUnsupported, func() error { _, err := core.ResumeWithReplay(t.Context(), resume); return err }},
	} {
		t.Run(attach.name, func(t *testing.T) {
			var rejected *agent.Error
			require.ErrorAs(t, attach.call(), &rejected)
			assert.Equal(t, agent.ErrorUnsupported, rejected.Code)
			assert.Equal(t, attach.reason, rejected.Reason)
			assert.NoFileExists(t, peer.SessionMark)
		})
	}
}
