package agentclaude_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentclaude "github.com/zoumo/agent-sdk-go/agent/claude"
	claudetypes "github.com/zoumo/agent-sdk-go/client/claude/types"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestResumeSystemPromptSnapshotIsScopedToAttachment(t *testing.T) {
	for _, tc := range []struct {
		name       string
		initialize *claudetypes.InitializeOptions
		forward    *bool
		snapshot   *bool
		hooks      string
	}{
		{name: "native defaults", forward: new(true), hooks: "null"},
		{
			name: "Core policy",
			initialize: &claudetypes.InitializeOptions{
				SystemPromptSnapshot: new(true),
				Hooks:                json.RawMessage(`{}`),
			},
			snapshot: new(true),
			hooks:    "{}",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			config := newResumeConfigDir(t)
			base := newClaudeResumePeer(t, claudeResumePeerScenario{CWD: t.TempDir()})
			core := agentclaude.New(agentclaude.Config{
				Launch:                 &agentclaude.LaunchOptions{Executable: base.CLIPath, Env: processenv.Complete(withClaudeConfigDir(base.Env, config))},
				Initialize:             tc.initialize,
				InitializeTimeout:      3 * time.Second,
				DisableContextSampling: true,
			})
			_, err := core.Start(ctx)
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })

			for _, operation := range []struct {
				name, id string
				open     bool
				override *bool
				want     *bool
				wantFlag string
			}{
				{name: "open", id: "11111111-1111-4111-8111-111111111111", open: true, want: tc.snapshot},
				{name: "ordinary resume", id: "22222222-2222-4222-8222-222222222222", want: tc.snapshot},
				{name: "explicit false", id: "33333333-3333-4333-8333-333333333333", override: new(false), want: new(false), wantFlag: "--system-prompt-snapshot=off"},
				{name: "explicit true", id: "44444444-4444-4444-8444-444444444444", override: new(true), want: new(true), wantFlag: "--system-prompt-snapshot=on"},
			} {
				t.Run(operation.name, func(t *testing.T) {
					t.Parallel()
					ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
					defer cancel()
					cwd := t.TempDir()
					argvPath := filepath.Join(t.TempDir(), "argv.json")
					peer := newClaudeResumePeer(t, claudeResumePeerScenario{
						CWD: cwd, SessionID: operation.id, StatusResponse: resumeStatusBody(operation.id, cwd),
						ArgvPath: argvPath,
					})
					options := agent.OpenOptions{Cwd: cwd, ProcessEnv: map[string]string{}}
					for _, entry := range peer.Env {
						key, value, _ := strings.Cut(entry, "=")
						if key == claudeResumePeerEnv {
							options.ProcessEnv[key] = value
						}
					}
					var session agent.Session
					var err error
					resume := agent.ResumeOptions{SessionID: operation.id, OpenOptions: options}
					if operation.open {
						session, err = core.Open(ctx, options)
					} else {
						writeResumeTranscript(t, config, resumeProjectKey(t, cwd), operation.id, cwd)
						if operation.override == nil {
							session, err = core.Resume(ctx, resume)
						} else {
							session, err = core.ResumeWithSystemPromptSnapshot(ctx, resume, *operation.override)
						}
					}
					require.NoError(t, err)
					closeSessionOnCleanup(t, session)
					require.Equal(t, operation.id, session.ID())
					require.NoError(t, session.Close(ctx))
					wire := readOpenPeerObservation(t, peer.Observation)
					assert.Equal(t, operation.want, wire.SystemPromptSnapshot)
					assert.Equal(t, tc.forward, wire.ForwardSubagentText)
					assert.JSONEq(t, tc.hooks, string(wire.Hooks))
					assert.Empty(t, wire.UserFrames)
					var snapshotFlag string
					for _, arg := range readClaudeArgv(t, argvPath) {
						if strings.HasPrefix(arg, "--system-prompt-snapshot=") {
							require.Empty(t, snapshotFlag)
							snapshotFlag = arg
						}
					}
					assert.Equal(t, operation.wantFlag, snapshotFlag)
				})
			}
		})
	}
}
