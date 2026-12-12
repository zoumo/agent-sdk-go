package agent_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentantigravity "github.com/zoumo/agent-sdk-go/agent/antigravity"
	agentclaude "github.com/zoumo/agent-sdk-go/agent/claude"
	agentcodex "github.com/zoumo/agent-sdk-go/agent/codex"
	agentpi "github.com/zoumo/agent-sdk-go/agent/pi"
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
		core := agentcodex.New(agentcodex.Config{Launch: &agentcodex.LaunchOptions{Executable: notExecutable, Env: env}})
		_, err := core.Start(ctx)
		check(t, err)

		unavailable := agentcodex.New(agentcodex.Config{Launch: &agentcodex.LaunchOptions{Executable: notExecutable}})
		_, err = unavailable.Start(ctx)
		require.Equal(t, agent.ErrorUnavailable, agent.CodeOf(err))
	})
	for _, tc := range []struct {
		name string
		core agent.Core
	}{
		{"claude", agentclaude.New(agentclaude.Config{Launch: &agentclaude.LaunchOptions{Executable: notExecutable, Env: env}})},
		{"pi", agentpi.New(agentpi.Config{Launch: &agentpi.LaunchOptions{Executable: notExecutable, Env: env}})},
		{"antigravity", agentantigravity.New(agentantigravity.Config{Launch: &agentantigravity.LaunchOptions{Executable: notExecutable, Env: env}})},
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

func TestLaunchDefaultAndExplicitExecutables(t *testing.T) {
	for _, mode := range []string{"zero", "empty", "explicit"} {
		t.Run(mode, func(t *testing.T) {
			bin := t.TempDir()
			dir := t.TempDir()
			cwd := t.TempDir()
			t.Setenv("PATH", bin)
			marker := filepath.Join(bin, "observed")
			t.Setenv("MARKER", marker)
			var claude *agentclaude.LaunchOptions
			var codex *agentcodex.LaunchOptions
			var pi *agentpi.LaunchOptions
			var agy *agentantigravity.LaunchOptions
			if mode == "empty" {
				claude = &agentclaude.LaunchOptions{}
				codex = &agentcodex.LaunchOptions{}
				pi = &agentpi.LaunchOptions{}
				agy = &agentantigravity.LaunchOptions{}
			}
			if mode == "explicit" {
				executable := filepath.Join(bin, "custom")
				args := []string{"prefix"}
				env := processenv.Declaration{}.WithOverrides("FROM_LAUNCH=present")
				claude = &agentclaude.LaunchOptions{Executable: executable, Dir: dir, Env: env, Args: args}
				pi = &agentpi.LaunchOptions{Executable: executable, Dir: dir, Env: env, Args: args}
				codex = &agentcodex.LaunchOptions{Executable: executable, Dir: dir, Env: env, Args: args}
				agy = &agentantigravity.LaunchOptions{Executable: executable, Dir: dir, Env: env, Args: args}
			}
			for name, core := range map[string]agent.Core{"claude": agentclaude.New(agentclaude.Config{Launch: claude}), "codex": agentcodex.New(agentcodex.Config{Launch: codex}), "pi": agentpi.New(agentpi.Config{Launch: pi}), "agy": agentantigravity.New(agentantigravity.Config{Launch: agy})} {
				t.Run(name, func(t *testing.T) {
					program := name
					if mode == "explicit" {
						program = "custom"
					}
					require.NoError(t, os.WriteFile(filepath.Join(bin, program), []byte(`#!/bin/sh
printf '%s %s %s' "$FROM_LAUNCH" "$*" "$PWD" > "$MARKER"
exit 1
`), 0o700))
					ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
					defer cancel()
					_, err := core.Start(ctx)
					if name != "codex" {
						require.NoError(t, err)
						_, err = core.Open(ctx, agent.OpenOptions{Cwd: cwd})
					}
					require.Error(t, err)
					_ = core.Stop(ctx)
					data, err := os.ReadFile(marker)
					require.NoError(t, err)
					require.NoError(t, os.Remove(marker))
					if mode == "explicit" {
						require.Contains(t, string(data), "present prefix")
						require.Contains(t, string(data), filepath.Base(dir))
					} else {
						require.Contains(t, string(data), map[string]string{"claude": "--version", "codex": "app-server", "pi": "--mode rpc", "agy": "acp"}[name])
					}
				})
			}
		})
	}
}
