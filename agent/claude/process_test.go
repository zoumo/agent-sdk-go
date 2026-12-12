package agentclaude_test

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentclaude "github.com/zoumo/agent-sdk-go/agent/claude"
	claudetypes "github.com/zoumo/agent-sdk-go/client/claude/types"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestClaudeLocalProcessIsScopedToSessionAndPreservesOutput(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cwd := t.TempDir()
	peer := newClaudeResumePeer(t, claudeResumePeerScenario{
		CWD:             cwd,
		WaitForUser:     true,
		ExitAfterFrames: new(29),
		Frames: []string{
			`{"type":"system","subtype":"init","session_id":"__SESSION_ID__","cwd":"__CWD__","claude_code_version":"2.1.293"}`,
			`{"type":"assistant","session_id":"__SESSION_ID__","uuid":"first-frame","message":{"id":"first-message","role":"assistant","content":[{"type":"text","text":"first","apiBlockIndex":0}]}}`,
			`{"type":"assistant","session_id":"__SESSION_ID__","uuid":"last-frame","message":{"id":"last-message","role":"assistant","content":[{"type":"text","text":"last","apiBlockIndex":0}]}}`,
		},
	})
	provider := agentclaude.New(agentclaude.Config{
		Launch:                 &agentclaude.LaunchOptions{Executable: peer.CLIPath, Env: processenv.Complete(peer.Env)},
		DisableContextSampling: true,
	})
	_, err := provider.Start(ctx)
	require.NoError(t, err)
	failed, err := provider.Open(ctx, agent.OpenOptions{Cwd: cwd})
	require.NoError(t, err)
	t.Cleanup(func() { _ = failed.Close(context.Background()) })
	healthy, err := provider.Open(ctx, agent.OpenOptions{Cwd: cwd})
	require.NoError(t, err)
	closeSessionOnCleanup(t, healthy)
	require.Equal(t, failed.ID(), healthy.ID())

	stream, err := failed.Events()
	require.NoError(t, err)
	_, err = failed.Events()
	require.Error(t, err)
	_, err = failed.StartOrSteer(ctx, claudeTextInput("exit"))
	require.NoError(t, err)
	_ = failed.Wait(ctx)
	require.NoError(t, ctx.Err())

	failedProcess := requireClaudeLocalProcess(t, failed)
	exit, err := failedProcess.WaitExit(ctx)
	require.NoError(t, err)
	require.False(t, exit.Expected)
	var waitErr *exec.ExitError
	require.ErrorAs(t, exit.WaitErr, &waitErr)
	require.Equal(t, 29, waitErr.ExitCode())
	require.NoError(t, failedProcess.WaitRelease(ctx))

	var texts, eventIDs []string
	for {
		event, readErr := stream.Next(ctx)
		if readErr != nil {
			require.NoError(t, ctx.Err())
			require.Error(t, failed.Wait(ctx))
			require.ErrorIs(t, readErr, failed.Wait(ctx))
			break
		}
		if message, ok := event.Payload.(agent.AgentMessage); ok {
			require.Equal(t, failed.ID(), event.SessionID)
			require.Len(t, message.Content, 1)
			require.NotNil(t, message.Content[0].Text)
			texts = append(texts, message.Content[0].Text.Text)
			eventIDs = append(eventIDs, event.EventID)
		}
	}
	require.Equal(t, []string{"first", "last"}, texts)
	require.NotEmpty(t, eventIDs[0])
	require.NotEmpty(t, eventIDs[1])
	require.NotEqual(t, eventIDs[0], eventIDs[1])

	healthyProcess := requireClaudeLocalProcess(t, healthy)
	canceled, stop := context.WithCancel(ctx)
	stop()
	require.ErrorIs(t, provider.Wait(canceled), context.Canceled)
	require.ErrorIs(t, healthy.Wait(canceled), context.Canceled)
	_, err = healthyProcess.WaitExit(canceled)
	require.ErrorIs(t, err, context.Canceled)
	require.NoError(t, healthy.Close(ctx))
	require.NoError(t, healthy.Wait(canceled))
	healthyExit, err := healthyProcess.WaitExit(canceled)
	require.NoError(t, err)
	require.True(t, healthyExit.Expected)
	require.NoError(t, healthyExit.WaitErr)
	require.NoError(t, healthyProcess.WaitRelease(canceled))
	again, err := failedProcess.WaitExit(canceled)
	require.NoError(t, err)
	require.Equal(t, exit, again)
	require.NoError(t, failedProcess.WaitRelease(canceled))
	require.NoError(t, provider.Stop(ctx))
}

func TestClaudeExitDuringReplaySeparatesHistoryFailureFromRelease(t *testing.T) {
	t.Run("history only", func(t *testing.T) { checkClaudeExitDuringReplay(t, false) })
	t.Run("pending forwarding diagnostic", func(t *testing.T) { checkClaudeExitDuringReplay(t, true) })
}

func checkClaudeExitDuringReplay(t *testing.T, forward bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	f := newHistoryFixture(t, retainedRoot)
	provider := agentclaude.New(agentclaude.Config{
		Launch:                 &agentclaude.LaunchOptions{Executable: f.peer.CLIPath, Env: processenv.Complete(withClaudeConfigDir(f.peer.Env, f.config))},
		DisableContextSampling: true,
		Initialize:             &claudetypes.InitializeOptions{ForwardSubagentText: &forward},
	})
	_, err := provider.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = provider.Stop(context.Background()) })
	session, err := provider.ResumeWithReplay(ctx, f.options)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close(context.Background()) })
	stream, err := session.Events()
	require.NoError(t, err)
	first, err := stream.Next(ctx)
	require.NoError(t, err)
	require.Equal(t, "root:0", first.ItemID)

	data, err := os.ReadFile(f.peer.SessionMark)
	require.NoError(t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	require.NoError(t, err)
	require.Greater(t, pid, 1)
	child, err := os.FindProcess(pid)
	require.NoError(t, err)
	defer func() { _ = child.Release() }()
	require.NoError(t, child.Kill())

	process := requireClaudeLocalProcess(t, session)
	exit, err := process.WaitExit(ctx)
	require.NoError(t, err)
	require.False(t, exit.Expected)
	require.Error(t, exit.WaitErr)
	_ = session.Wait(ctx)
	require.NoError(t, ctx.Err())
	_, err = stream.Next(ctx)
	require.Error(t, err)
	require.ErrorIs(t, err, session.Wait(ctx))
	require.NoError(t, process.WaitRelease(ctx))
}

func requireClaudeLocalProcess(t *testing.T, session agent.Session) agent.LocalProcess {
	t.Helper()
	owner, ok := session.(agent.LocalProcessOwner)
	require.True(t, ok)
	process, local := owner.LocalProcess()
	require.True(t, local)
	return process
}
