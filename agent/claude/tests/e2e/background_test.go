package e2e_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentclaude "github.com/zoumo/agent-sdk-go/agent/claude"
	claudetest "github.com/zoumo/agent-sdk-go/internal/testsupport/claude"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestUnifiedBackgroundAgentCancel(t *testing.T) {
	cli, model, env := claudetest.AssignedSessionLiveEnvironment(t)
	env = slices.DeleteFunc(env, func(entry string) bool { return strings.HasPrefix(entry, "CLAUDE_CODE_SIMPLE=") })
	env = append(env, "CLAUDE_CODE_SUBAGENT_MODEL="+model)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Second)
	defer cancel()
	core := agentclaude.New(agentclaude.Config{
		Launch: &agentclaude.LaunchOptions{
			Executable: cli, Env: processenv.Complete(env),
			Args: []string{"--strict-mcp-config", "--tools", "Bash,Agent", "--allowedTools", "Bash(sleep:*)", "Agent"},
		},
		DisableContextSampling: true,
	})
	_, err := core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = core.Stop(context.Background()) })
	session, err := core.Open(ctx, agent.OpenOptions{Cwd: t.TempDir(), Config: agent.SessionConfig{Model: model}})
	require.NoError(t, err)
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		_ = session.Close(cleanup)
		_ = session.Wait(cleanup)
	})
	canceler, ok := session.(agent.BackgroundCanceler)
	require.True(t, ok)
	stream, err := session.Events()
	require.NoError(t, err)
	submit := func(prompt string) {
		t.Helper()
		receipt, err := session.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: prompt}}}})
		require.NoError(t, err)
		require.NotNil(t, receipt.Acceptance.Sent)
		require.True(t, *receipt.Acceptance.Sent)
	}
	const follow = "Use foreground Bash with description BG06-FG and exact command sleep 10. After it succeeds, reply BG06_FOREGROUND_OK."
	submit("Launch two Agent tools in parallel with run_in_background=true, generic general-purpose subagent and model inherited. " +
		"Description BG06-A and BG06-B respectively. Instruct A to use Bash to run the exact command sleep 45, and B sleep 55, " +
		"in the foreground of their own subagents before replying. The parent must then start its own foreground Bash " +
		"with description BG06-FG and exact command sleep 10 without background. After foreground Bash succeeds reply BG06_FOREGROUND_OK. " +
		"Do not poll, stop or wait for the subagents.")

	var a, b agent.BackgroundWork
	var fgTool string
	var requested, retried, survived, foregroundResult, foregroundOutput bool
	var token agent.BackgroundCancel
	for {
		event, err := stream.Next(ctx)
		require.NoError(t, err)
		switch value := event.Payload.(type) {
		case agent.ToolCallPayload:
			if value.ToolName == "Bash" {
				data, err := json.Marshal(value.RawInput)
				require.NoError(t, err)
				var fields struct{ Command, Description string }
				require.NoError(t, json.Unmarshal(data, &fields))
				if fields.Command == "sleep 10" && fields.Description == "BG06-FG" {
					fgTool = value.ToolCallID
				}
			}
		case agent.ToolResultPayload:
			if requested && fgTool != "" && value.ToolCallID == fgTool {
				require.Equal(t, "completed", value.Status)
				foregroundResult = true
			}
		case agent.AgentMessage:
			for _, block := range value.Content {
				if block.Text != nil && strings.Contains(block.Text.Text, "BG06_FOREGROUND_OK") {
					foregroundOutput = foregroundResult
				}
			}
		case agent.StateUpdatePayload:
			if requested {
				aPresent := slices.ContainsFunc(value.Background, func(work agent.BackgroundWork) bool { return work.SessionID == a.SessionID })
				bPresent := slices.ContainsFunc(value.Background, func(work agent.BackgroundWork) bool { return work.SessionID == b.SessionID })
				survived = survived || (!aPresent && bPresent)
			}
		}
		status := session.Status()
		if !requested {
			for _, work := range status.Background {
				switch work.Title {
				case "BG06-A":
					a = work
				case "BG06-B":
					b = work
				}
			}
			if fgTool != "" && a.Cancel != nil && b.Cancel != nil && status.State == agent.StateRunning {
				require.Equal(t, agent.BackgroundSubagent, a.Type)
				require.Equal(t, agent.BackgroundSubagent, b.Type)
				require.NotEmpty(t, a.SessionID)
				require.NotEmpty(t, b.SessionID)
				require.NotEqual(t, a.SessionID, b.SessionID)
				encoded, err := json.Marshal(a.Cancel)
				require.NoError(t, err)
				require.NoError(t, json.Unmarshal(encoded, &token))
				require.NoError(t, canceler.CancelBackground(ctx, &token))
				requested = true
				t.Log("public Status exposed a subagent token and CancelBackground accepted its JSON round-trip")
			} else if !retried && a.Cancel != nil && b.Cancel != nil && status.State == agent.StateIdle {
				submit(follow)
				retried = true
			}
		}
		if survived && foregroundOutput && status.State == agent.StateIdle && len(status.Background) == 0 {
			require.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(canceler.CancelBackground(ctx, &token)))
			t.Log("B remained listed after A was removed; foreground Bash returned and emitted its marker; the expired token was rejected")
			break
		}
	}
	require.NoError(t, session.Close(ctx))
	require.NoError(t, session.Wait(ctx))
}
