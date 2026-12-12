package agent_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentantigravity "github.com/zoumo/agent-sdk-go/agent/antigravity"
	agentclaude "github.com/zoumo/agent-sdk-go/agent/claude"
	agentcodex "github.com/zoumo/agent-sdk-go/agent/codex"
	agentpi "github.com/zoumo/agent-sdk-go/agent/pi"
	"github.com/zoumo/agent-sdk-go/client/codex"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestInvalidProcessEnvironmentAcrossProviders(t *testing.T) {
	ctx := t.Context()
	cwd := t.TempDir()
	notExecutable := filepath.Join(cwd, "not-executable")
	env := processenv.Declaration{EnvFrom: []processenv.ImportSource{{FileRef: &processenv.FileRef{Path: "relative.env"}}}}
	open := agent.OpenOptions{Cwd: cwd}
	resume := agent.ResumeOptions{SessionID: agentExecutionSessionID, OpenOptions: open}
	history := agent.MainHistoryOptions{Cwd: cwd, SessionID: resume.SessionID}
	check := func(t *testing.T, err error) {
		t.Helper()
		require.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
		var classified *agent.Error
		require.ErrorAs(t, err, &classified)
		require.Equal(t, agent.ErrorReasonEnvironmentInvalid, classified.Reason)
		var validation *processenv.ValidationError
		require.ErrorAs(t, err, &validation)
		require.Equal(t, "file_system_required", validation.Reason)
	}
	t.Run("codex", func(t *testing.T) {
		core := agentcodex.New(agentcodex.Config{Connection: codex.StdioOptions{Executable: notExecutable, Env: env}})
		_, err := core.Start(ctx)
		check(t, err)

		unavailable := agentcodex.New(agentcodex.Config{Connection: codex.StdioOptions{Executable: notExecutable}})
		_, err = unavailable.Start(ctx)
		require.Equal(t, agent.ErrorUnavailable, agent.CodeOf(err))
	})
	for _, tc := range []struct {
		name string
		core agent.Core
	}{
		{"claude", agentclaude.New(agentclaude.Config{CLIPath: notExecutable, Env: env})},
		{"pi", agentpi.New(agentpi.Config{CLIPath: notExecutable, Env: env})},
		{"antigravity", agentantigravity.New(agentantigravity.Config{Command: notExecutable, Env: env})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.core.Start(ctx)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, tc.core.Stop(ctx)) })

			_, err = tc.core.Open(ctx, open)
			check(t, err)
			_, err = tc.core.Resume(ctx, resume)
			check(t, err)
			if reader, ok := tc.core.(agent.HistoryReader); ok {
				_, err = reader.ReadMainHistory(ctx, history)
				check(t, err)
			}
		})
	}
}
