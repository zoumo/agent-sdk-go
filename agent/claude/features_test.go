package agentclaude_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

func TestRestrictLocalToolsOnClaudeOpenAndResume(t *testing.T) {
	disabled := false
	for _, test := range []struct {
		name      string
		tools     agent.ToolOptions
		effective agent.EffectiveTools
		deny      string
	}{
		{
			name:      "defaults",
			effective: agent.EffectiveTools{Elicitation: true},
		},
		{
			name:      "local tools restricted",
			tools:     agent.ToolOptions{RestrictLocal: true},
			effective: agent.EffectiveTools{Elicitation: true, RestrictLocal: true},
			deny:      "--disallowedTools=Bash,PowerShell,Read,Glob,Grep,Write,Edit,NotebookEdit,EnterWorktree,ExitWorktree",
		},
		{
			name: "local tools restricted and questions disabled",
			tools: agent.ToolOptions{
				Elicitation:   &disabled,
				RestrictLocal: true,
			},
			effective: agent.EffectiveTools{RestrictLocal: true},
			deny:      "--disallowedTools=AskUserQuestion,Bash,PowerShell,Read,Glob,Grep,Write,Edit,NotebookEdit,EnterWorktree,ExitWorktree",
		},
	} {
		for _, operation := range []string{"open", "resume"} {
			t.Run(test.name+"/"+operation, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				cwd := t.TempDir()
				options := agent.OpenOptions{Cwd: cwd, Tools: test.tools}
				var session agent.Session
				var argv []string
				var err error
				if operation == "resume" {
					provider, capture := startClaudeResumeExecutionProvider(
						t, ctx, cwd, claudeResumePeerSessionID,
						resumeInitFrame(t, claudeResumePeerSessionID, cwd),
					)
					session, err = provider.Resume(ctx, agent.ResumeOptions{
						SessionID:   claudeResumePeerSessionID,
						OpenOptions: options,
					})
					require.NoError(t, err)
					argv = readClaudeArgv(t, capture)
				} else {
					provider, capture := startClaudeExecutionProvider(t, ctx, mockClaudeInit...)
					session, err = provider.Open(ctx, options)
					require.NoError(t, err)
					argv = capture.argv(t)
				}
				closeSessionOnCleanup(t, session)
				options.Tools.RestrictLocal = false
				assert.Equal(t, test.effective, session.EffectiveTools())
				assert.True(t, session.Capabilities().Supports(agent.CapabilityElicitationForm))
				assert.True(t, session.Capabilities().Supports(agent.CapabilityElicitationURL))
				assert.Equal(t, test.effective.Elicitation,
					session.Capabilities().Supports(agent.CapabilityToolElicitation))
				var denyArgs []string
				for _, arg := range argv {
					if strings.HasPrefix(arg, "--disallowedTools=") {
						denyArgs = append(denyArgs, arg)
					}
					assert.False(t, strings.HasPrefix(arg, "--tools="))
				}
				if test.deny == "" {
					assert.Empty(t, denyArgs)
				} else {
					assert.Equal(t, []string{test.deny}, denyArgs)
				}
				require.NoError(t, session.Close(ctx))
			})
		}
	}
}
