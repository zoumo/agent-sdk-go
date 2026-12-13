package agentclaude_test

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentclaude "github.com/zoumo/agent-sdk-go/agent/claude"
	claudetypes "github.com/zoumo/agent-sdk-go/client/claude/types"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/historytest"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestProviderResumeUsesOneStorageDirectory(t *testing.T) {
	parentHome := t.TempDir()
	ambient := filepath.Join(parentHome, "ambient")
	t.Setenv("HOME", parentHome)
	t.Setenv("CLAUDE_CONFIG_DIR", ambient)
	for _, mode := range []string{"resume", "replay"} {
		t.Run(mode, func(t *testing.T) {
			for _, selection := range []string{
				"child home", "empty override", "base environment", "session overlay", "relative environment",
				"relative launch", "missing projects", "missing project", "missing transcript", "missing config", "unknown home",
			} {
				t.Run(selection, func(t *testing.T) {
					testResumeStorageDirectory(t, mode, selection, ambient)
				})
			}
		})
	}
}

func testResumeStorageDirectory(t *testing.T, mode, selection, ambient string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cwd, childHome, custom := t.TempDir(), t.TempDir(), newResumeConfigDir(t)
	cwd, err := filepath.EvalSymlinks(cwd)
	require.NoError(t, err)
	defaultConfig := filepath.Join(childHome, ".claude")
	envPath := filepath.Join(t.TempDir(), "launch-env.json")
	peer := newClaudeResumePeer(t, claudeResumePeerScenario{
		CWD: cwd, SessionEnvPath: envPath, EnvironmentKeys: []string{"HOME", "CLAUDE_CONFIG_DIR"},
	})
	base := slices.DeleteFunc(peer.Env, func(entry string) bool {
		return strings.HasPrefix(entry, "CLAUDE_CONFIG_DIR=") || strings.HasPrefix(entry, "HOME=")
	})
	overlay := map[string]string{"HOME": childHome}
	selected, reason := defaultConfig, ""
	wantEnv := map[string]string{"HOME": childHome}
	project := resumeProjectKey(t, cwd)
	var launchDir string
	switch selection {
	case "empty override":
		base = append(base, "CLAUDE_CONFIG_DIR="+ambient)
		overlay["CLAUDE_CONFIG_DIR"] = ""
		wantEnv["CLAUDE_CONFIG_DIR"] = ""
	case "base environment":
		base = append(base, "CLAUDE_CONFIG_DIR="+custom)
		selected = custom
		wantEnv["CLAUDE_CONFIG_DIR"] = custom
	case "session overlay":
		base = append(base, "CLAUDE_CONFIG_DIR="+ambient)
		overlay["CLAUDE_CONFIG_DIR"] = custom
		selected = custom
		wantEnv["CLAUDE_CONFIG_DIR"] = custom
	case "relative environment", "relative launch":
		overlay["CLAUDE_CONFIG_DIR"] = "native-config"
		selected = filepath.Join(cwd, "native-config")
		if selection == "relative launch" {
			launchDir = cwd
		}
		wantEnv["CLAUDE_CONFIG_DIR"] = "native-config"
	case "missing projects":
		require.NoError(t, os.Mkdir(defaultConfig, 0o700))
		reason = agentclaude.ErrorReasonResumePreflightMissing
	case "missing project", "missing transcript":
		selected = custom
		overlay["CLAUDE_CONFIG_DIR"] = custom
		reason = agentclaude.ErrorReasonResumePreflightMissing
		if selection == "missing transcript" {
			require.NoError(t, os.Mkdir(filepath.Join(custom, "projects", project), 0o700))
		}
	case "missing config":
		selected = filepath.Join(custom, "absent")
		overlay["CLAUDE_CONFIG_DIR"] = selected
		reason = agentclaude.ErrorReasonResumePreflightQueryFailed
	case "unknown home":
		delete(overlay, "HOME")
		reason = agentclaude.ErrorReasonResumeConfigDirRequired
	}
	writeSource := func(configDir, text string) string {
		source := strings.NewReplacer(
			"SID", claudeResumePeerSessionID, `"CWD"`, resumeFrame(t, cwd), `"saved"`, resumeFrame(t, text),
		).Replace(retainedRoot)
		return writeResumeSource(t, configDir, project, claudeResumePeerSessionID, source+"\n")
	}
	writeSource(ambient, "ambient history")
	if reason == "" && selected != defaultConfig {
		writeSource(defaultConfig, "distracting history")
	}
	var transcript string
	if reason == "" {
		transcript = writeSource(selected, "selected history")
	}
	provider := agentclaude.New(agentclaude.Config{
		Launch:                 &agentclaude.LaunchOptions{Executable: peer.CLIPath, Env: processenv.Complete(base), Dir: launchDir},
		InitializeTimeout:      3 * time.Second,
		DisableContextSampling: true,
	})
	_, err = provider.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, provider.Stop(context.Background())) })
	options := agent.ResumeOptions{
		SessionID: claudeResumePeerSessionID, OpenOptions: agent.OpenOptions{Cwd: cwd, ProcessEnv: overlay},
	}
	if launchDir != "" {
		options.Cwd = t.TempDir()
	}
	var session agent.Session
	var replay agent.ReplaySession
	if mode == "replay" {
		replay, err = provider.ResumeWithReplay(ctx, options)
		session = replay
	} else {
		session, err = provider.Resume(ctx, options)
	}
	if session != nil {
		closeSessionOnCleanup(t, session)
	}
	if reason != "" {
		require.Error(t, err)
		var native *agent.Error
		require.ErrorAs(t, err, &native)
		assert.Equal(t, agent.ErrorFailedPrecondition, native.Code)
		assert.Equal(t, reason, native.Reason)
		var preflight *agentclaude.ResumePreflightError
		switch reason {
		case agentclaude.ErrorReasonResumeConfigDirRequired:
			assert.NotErrorAs(t, err, &preflight)
		case agentclaude.ErrorReasonResumePreflightMissing:
			require.ErrorAs(t, err, &preflight)
			assert.ErrorIs(t, err, os.ErrNotExist)
			assert.Equal(t, agentclaude.HistorySource{
				ID: options.SessionID, Cwd: cwd, ConfigDir: selected,
				Path: filepath.Join(selected, "projects", project, options.SessionID+".jsonl"),
			}, preflight.Source)
		default:
			require.ErrorAs(t, err, &preflight)
			assert.Equal(t, agentclaude.HistorySource{ID: options.SessionID, Cwd: cwd, ConfigDir: selected}, preflight.Source)
		}
		assert.Nil(t, session)
		assert.NoFileExists(t, peer.SessionMark)
		return
	}
	require.NoError(t, err)
	require.Equal(t, options.SessionID, session.ID())
	data, err := os.ReadFile(envPath)
	require.NoError(t, err)
	var env map[string]string
	require.NoError(t, json.Unmarshal(data, &env))
	assert.Equal(t, wantEnv, env)
	if replay != nil {
		var evidence agentclaude.HistorySource
		require.NoError(t, json.Unmarshal(replay.ReplaySource().Native, &evidence))
		assert.Equal(t, agentclaude.HistorySource{ID: options.SessionID, Cwd: cwd, ConfigDir: selected, Path: transcript}, evidence)
		var records []agent.Event
		_, err := historytest.Read(ctx, replay, func(_ context.Context, row agent.Event) error {
			records = append(records, row)
			return nil
		})
		require.NoError(t, err)
		require.Len(t, records, 1)
		assert.Equal(t, agent.EventUserMessage, records[0].Type())
		assert.Contains(t, string(records[0].Replay.Native), `"content":"selected history"`)
	}
	require.NoError(t, session.Close(ctx))
}

func TestProviderResumeChecksVersionBeforeSessionLaunch(t *testing.T) {
	tests := []struct {
		name       string
		missingCLI bool
		scenario   claudeResumePeerScenario
		code       agent.ErrorCode
	}{
		{
			name:       "execution failure",
			missingCLI: true,
			code:       agent.ErrorUnavailable,
		},
		{
			name: "unsupported",
			scenario: claudeResumePeerScenario{
				VersionOutput: "2.1.257 (Claude Code)\n",
			},
			code: agent.ErrorUnsupported,
		},
		{
			name: "prerelease is not the reviewed version",
			scenario: claudeResumePeerScenario{
				VersionOutput: "2.1.258-dev (Claude Code)\n",
			},
			code: agent.ErrorUnsupported,
		},
		{
			name: "four-part version is not the reviewed version",
			scenario: claudeResumePeerScenario{
				VersionOutput: "2.1.258.1 (Claude Code)\n",
			},
			code: agent.ErrorUnsupported,
		},
		{
			name: "one unsupported version rejects mixed output",
			scenario: claudeResumePeerScenario{
				VersionOutput: "2.1.258 (Claude Code)\n2.1.257 (Claude Code)\n",
			},
			code: agent.ErrorUnsupported,
		},
		{
			name: "unconfirmed",
			scenario: claudeResumePeerScenario{
				VersionOutput: "Claude Code\n",
			},
			code: agent.ErrorUnsupported,
		},
		{
			name: "version command fails",
			scenario: claudeResumePeerScenario{
				VersionExit: true,
			},
			code: agent.ErrorUnavailable,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cwd := t.TempDir()
			configDir := newResumeConfigDir(t)
			writeResumeTranscript(t, configDir, resumeProjectKey(t, cwd), claudeResumePeerSessionID, cwd)
			peer := newClaudeResumePeer(t, tt.scenario)
			cliPath := peer.CLIPath
			if tt.missingCLI {
				cliPath = filepath.Join(t.TempDir(), "missing-claude")
			}
			provider := newResumeProvider(
				t,
				cliPath,
				peer.Env,
				configDir,
				time.Second,
			)

			_, err := provider.Resume(ctx, agent.ResumeOptions{
				SessionID:   claudeResumePeerSessionID,
				OpenOptions: agent.OpenOptions{Cwd: cwd},
			})
			require.Error(t, err)
			assert.Equal(t, tt.code, agent.CodeOf(err))
			require.NoFileExists(t, peer.SessionMark)
		})
	}
}

func TestProviderResumeRejectsMetadataBeforeSessionLaunch(t *testing.T) {
	type setup func(t *testing.T, configDir, cwd string)
	tests := []struct {
		name    string
		missing bool
		setup   setup
	}{
		{
			name: "missing", missing: true,
			setup: func(t *testing.T, configDir, _ string) {
				require.NoError(t, os.MkdirAll(filepath.Join(configDir, "projects"), 0o700))
			},
		},
		{
			name: "only in another project", missing: true,
			setup: func(t *testing.T, configDir, _ string) {
				otherCwd := t.TempDir()
				writeResumeTranscript(t, configDir, resumeProjectKey(t, otherCwd), claudeResumePeerSessionID, otherCwd)
			},
		},
		{
			name: "wrong cwd",
			setup: func(t *testing.T, configDir, cwd string) {
				writeResumeTranscript(
					t,
					configDir,
					resumeProjectKey(t, cwd),
					claudeResumePeerSessionID,
					t.TempDir(),
				)
			},
		},
		{
			name: "corrupt partial",
			setup: func(t *testing.T, configDir, cwd string) {
				writeResumeSource(
					t,
					configDir,
					resumeProjectKey(t, cwd),
					claudeResumePeerSessionID,
					resumeMetadataLine(t, claudeResumePeerSessionID, cwd)+"{bad}\n",
				)
			},
		},
		{
			name: "sidechain in place of main transcript",
			setup: func(t *testing.T, configDir, cwd string) {
				line := strings.Replace(resumeMetadataLine(t, claudeResumePeerSessionID, cwd), "{", `{"isSidechain":true,`, 1)
				writeResumeSource(t, configDir, resumeProjectKey(t, cwd), claudeResumePeerSessionID, line)
			},
		},
		{
			name: "invalid projects layout",
			setup: func(t *testing.T, configDir, _ string) {
				projects := filepath.Join(configDir, "projects")
				require.NoError(t, os.Remove(projects))
				require.NoError(t, os.Symlink(filepath.Join(t.TempDir(), "absent"), projects))
			},
		},
		{
			name: "identity conflict",
			setup: func(t *testing.T, configDir, cwd string) {
				writeResumeSource(
					t,
					configDir,
					resumeProjectKey(t, cwd),
					claudeResumePeerSessionID,
					resumeMetadataLine(t, "22222222-2222-4222-8222-222222222222", cwd),
				)
			},
		},
		{
			name: "nonregular",
			setup: func(t *testing.T, configDir, cwd string) {
				target := writeResumeTranscript(
					t,
					configDir,
					"target-project",
					claudeResumePeerSessionID,
					cwd,
				)
				directory := filepath.Join(configDir, "projects", resumeProjectKey(t, cwd))
				require.NoError(t, os.MkdirAll(directory, 0o700))
				require.NoError(t, os.Symlink(
					target,
					filepath.Join(directory, claudeResumePeerSessionID+".jsonl"),
				))
			},
		},
		{
			name: "inaccessible",
			setup: func(t *testing.T, configDir, cwd string) {
				path := writeResumeTranscript(
					t,
					configDir,
					resumeProjectKey(t, cwd),
					claudeResumePeerSessionID,
					cwd,
				)
				require.NoError(t, os.Chmod(path, 0))
				t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cwd := t.TempDir()
			configDir := newResumeConfigDir(t)
			tt.setup(t, configDir, cwd)
			peer := newClaudeResumePeer(t, claudeResumePeerScenario{
				Frames: []string{resumeInitFrame(t, claudeResumePeerSessionID, cwd)},
			})
			provider := newResumeProvider(
				t,
				peer.CLIPath,
				peer.Env,
				configDir,
				time.Second,
			)

			_, err := provider.Resume(ctx, agent.ResumeOptions{
				SessionID:   claudeResumePeerSessionID,
				OpenOptions: agent.OpenOptions{Cwd: cwd},
			})
			require.Error(t, err)
			assert.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(err))
			var native *agent.Error
			require.ErrorAs(t, err, &native)
			assert.Equal(t, tt.missing, native.Reason == agentclaude.ErrorReasonResumePreflightMissing)
			var failure *agent.OpenFailure
			require.ErrorAs(t, err, &failure)
			assert.True(t, failure.Released)
			assert.Equal(t, tt.missing, failure.RecoveryMaterialMissing)
			var preflight *agentclaude.ResumePreflightError
			require.ErrorAs(t, err, &preflight)
			assert.Equal(t, configDir, preflight.Source.ConfigDir)
			require.NoFileExists(t, peer.SessionMark)
		})
	}
}

func TestProviderResumeConfirmsInitIdentityAndAllowsGrowth(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cwd := t.TempDir()
	configDir := newResumeConfigDir(t)
	transcript := writeResumeTranscript(
		t,
		configDir,
		resumeProjectKey(t, cwd),
		claudeResumePeerSessionID,
		cwd,
	)
	peer := newClaudeResumePeer(t, claudeResumePeerScenario{
		CWD:            cwd,
		TranscriptPath: transcript,
		Mutation:       "append",
		Frames: []string{
			resumeInitFrame(t, claudeResumePeerSessionID, cwd),
		},
	})
	provider := newResumeProvider(
		t,
		peer.CLIPath,
		peer.Env,
		configDir,
		3*time.Second,
	)

	session, err := provider.Resume(ctx, agent.ResumeOptions{
		SessionID:   claudeResumePeerSessionID,
		OpenOptions: agent.OpenOptions{Cwd: cwd},
	})
	require.NoError(t, err)
	closeSessionOnCleanup(t, session)
	assert.Equal(t, claudeResumePeerSessionID, session.ID())
	require.FileExists(t, peer.SessionMark)
}

func TestProviderResumePreservesCommandUpdateOrder(t *testing.T) {
	for _, timing := range []string{"before status", "after status"} {
		t.Run(timing, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			cwd, config := t.TempDir(), newResumeConfigDir(t)
			writeResumeTranscript(t, config, resumeProjectKey(t, cwd), claudeResumePeerSessionID, cwd)
			frames := []string{
				`{"type":"system","subtype":"init","session_id":"__SESSION_ID__","cwd":"__CWD__","claude_code_version":"2.1.293","slash_commands":["initial"]}`,
				`{"type":"system","subtype":"commands_changed","session_id":"__SESSION_ID__","commands":[{"name":"updated"}]}`,
			}
			scenario := claudeResumePeerScenario{CWD: cwd}
			if timing == "before status" {
				scenario.Frames = frames
			} else {
				scenario.AfterStatus = frames
			}
			peer := newClaudeResumePeer(t, scenario)
			core := newResumeProvider(t, peer.CLIPath, peer.Env, config, time.Second)
			session, err := core.Resume(ctx, agent.ResumeOptions{
				SessionID: claudeResumePeerSessionID, OpenOptions: agent.OpenOptions{Cwd: cwd},
			})
			require.NoError(t, err)
			closeSessionOnCleanup(t, session)
			stream, err := session.Events()
			require.NoError(t, err)
			requireStartupForwardingGap(t, ctx, stream)
			for _, name := range []string{"initial", "updated"} {
				assert.Equal(t, agent.AvailableCommandsUpdatePayload{
					AvailableCommands: []agent.AvailableCommand{{Name: name}},
				}, nextEvent(t, ctx, stream).Payload)
			}
		})
	}
}

func TestProviderResumeDropsReplayContent(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cwd := t.TempDir()
	configDir := newResumeConfigDir(t)
	writeResumeTranscript(
		t,
		configDir,
		resumeProjectKey(t, cwd),
		claudeResumePeerSessionID,
		cwd,
	)
	peer := newClaudeResumePeer(t, claudeResumePeerScenario{
		CWD: cwd,
		Frames: []string{
			resumeInitFrame(t, claudeResumePeerSessionID, cwd),
			resumeFrame(t, map[string]any{
				"type":       "assistant",
				"session_id": claudeResumePeerSessionID,
				"isReplay":   true,
				"message": map[string]any{
					"id": "saved-message",
					"content": []any{
						map[string]any{"type": "text", "text": "saved"},
					},
				},
			}),
			resumeFrame(t, map[string]any{
				"type":       "assistant",
				"session_id": claudeResumePeerSessionID,
				"message": map[string]any{
					"id": "live-message",
					"content": []any{
						map[string]any{
							"type": "text", "text": "live", "apiBlockIndex": 0,
						},
					},
				},
			}),
		},
	})
	provider := newResumeProvider(
		t,
		peer.CLIPath,
		peer.Env,
		configDir,
		time.Second,
	)

	session, err := provider.Resume(ctx, agent.ResumeOptions{
		SessionID:   claudeResumePeerSessionID,
		OpenOptions: agent.OpenOptions{Cwd: cwd},
	})
	require.NoError(t, err)
	closeSessionOnCleanup(t, session)
	stream, err := session.Events()
	require.NoError(t, err)
	requireStartupForwardingGap(t, ctx, stream)
	event, err := nextBusiness(ctx, stream)
	require.NoError(t, err)
	assert.Equal(t, agent.EventAgentMessage, event.Type())
	assert.Equal(t, "live-message:0", event.ItemID)
}

func TestProviderResumePreservesCallerHooksWithoutPrivateCallback(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cwd, config := t.TempDir(), newResumeConfigDir(t)
	writeResumeTranscript(t, config, resumeProjectKey(t, cwd), claudeResumePeerSessionID, cwd)
	peer := newClaudeResumePeer(t, claudeResumePeerScenario{CWD: cwd})
	hooks := json.RawMessage(`{"SessionStart":[{"matcher":"startup","hookCallbackIds":["caller-start"]}],"Stop":[{"hookCallbackIds":["caller-stop"]}]}`)
	provider := newResumeProviderWithHooks(t, peer.CLIPath, peer.Env, config, time.Second, hooks)
	session, err := provider.Resume(ctx, agent.ResumeOptions{SessionID: claudeResumePeerSessionID, OpenOptions: agent.OpenOptions{Cwd: cwd}})
	require.NoError(t, err)
	closeSessionOnCleanup(t, session)
	require.NoError(t, session.Close(ctx))
	observation := readOpenPeerObservation(t, peer.Observation)
	assert.Empty(t, observation.CallbackID)
	assert.JSONEq(t, string(hooks), string(observation.Hooks))
	assert.Empty(t, observation.UserFrames)
}

func TestProviderResumeCallbackCannotReplaceStatus(t *testing.T) {
	tests := []struct {
		name      string
		overrides func(t *testing.T) map[string]any
	}{
		{
			name: "event",
			overrides: func(*testing.T) map[string]any {
				return map[string]any{"hook_event_name": "Stop"}
			},
		},
		{
			name: "source",
			overrides: func(*testing.T) map[string]any {
				return map[string]any{"source": "startup"}
			},
		},
		{
			name: "session",
			overrides: func(*testing.T) map[string]any {
				return map[string]any{"session_id": "different-session"}
			},
		},
		{
			name: "cwd",
			overrides: func(t *testing.T) map[string]any {
				return map[string]any{"cwd": t.TempDir()}
			},
		},
		{
			name: "transcript",
			overrides: func(t *testing.T) map[string]any {
				path := filepath.Join(t.TempDir(), "different.jsonl")
				require.NoError(t, os.WriteFile(path, []byte("{}\n"), 0o600))
				return map[string]any{"transcript_path": path}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cwd := t.TempDir()
			configDir := newResumeConfigDir(t)
			transcript := writeResumeTranscript(
				t,
				configDir,
				resumeProjectKey(t, cwd),
				claudeResumePeerSessionID,
				cwd,
			)
			peer := newClaudeResumePeer(t, claudeResumePeerScenario{
				CWD:            cwd,
				TranscriptPath: transcript,
				StatusIgnore:   true,
				Frames: []string{
					resumeCallbackFrame(t, "wrong-callback", tt.overrides(t)),
				},
			})
			provider := newResumeProvider(
				t,
				peer.CLIPath,
				peer.Env,
				configDir,
				time.Second,
			)

			session, err := provider.Resume(ctx, agent.ResumeOptions{
				SessionID:   claudeResumePeerSessionID,
				OpenOptions: agent.OpenOptions{Cwd: cwd},
			})
			require.Error(t, err)
			assert.Nil(t, session)
			assert.Equal(t, agent.ErrorUnavailable, agent.CodeOf(err))
			require.FileExists(t, peer.SessionMark)
		})
	}
}

func TestProviderResumeLifecycleOnlyTimesOut(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cwd := t.TempDir()
	configDir := newResumeConfigDir(t)
	transcript := writeResumeTranscript(
		t,
		configDir,
		resumeProjectKey(t, cwd),
		claudeResumePeerSessionID,
		cwd,
	)
	peer := newClaudeResumePeer(t, claudeResumePeerScenario{
		CWD:            cwd,
		TranscriptPath: transcript,
		StatusIgnore:   true,
		Frames: []string{
			resumeLifecycleFrame(t, "hook_started"),
			resumeLifecycleFrame(t, "hook_progress"),
			resumeLifecycleFrame(t, "hook_response"),
		},
	})
	provider := newResumeProvider(
		t,
		peer.CLIPath,
		peer.Env,
		configDir,
		time.Second,
	)

	session, err := provider.Resume(ctx, agent.ResumeOptions{
		SessionID:   claudeResumePeerSessionID,
		OpenOptions: agent.OpenOptions{Cwd: cwd},
	})
	require.Error(t, err)
	assert.Nil(t, session)
	assert.Equal(t, agent.ErrorUnavailable, agent.CodeOf(err))
	require.FileExists(t, peer.SessionMark)
}

func TestProviderResumeRejectsContradictoryInit(t *testing.T) {
	tests := []struct {
		name string
		id   string
		cwd  func(t *testing.T, cwd string) string
	}{
		{
			name: "session",
			id:   "22222222-2222-4222-8222-222222222222",
			cwd:  func(_ *testing.T, cwd string) string { return cwd },
		},
		{
			name: "cwd",
			id:   claudeResumePeerSessionID,
			cwd:  func(t *testing.T, _ string) string { return t.TempDir() },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cwd := t.TempDir()
			configDir := newResumeConfigDir(t)
			transcript := writeResumeTranscript(
				t,
				configDir,
				resumeProjectKey(t, cwd),
				claudeResumePeerSessionID,
				cwd,
			)
			peer := newClaudeResumePeer(t, claudeResumePeerScenario{
				CWD:            cwd,
				TranscriptPath: transcript,
				Frames: []string{
					resumeInitFrame(t, tt.id, tt.cwd(t, cwd)),
				},
			})
			provider := newResumeProvider(
				t,
				peer.CLIPath,
				peer.Env,
				configDir,
				time.Second,
			)

			session, err := provider.Resume(ctx, agent.ResumeOptions{
				SessionID:   claudeResumePeerSessionID,
				OpenOptions: agent.OpenOptions{Cwd: cwd},
			})
			require.Error(t, err)
			assert.Nil(t, session)
			assert.Equal(t, agent.ErrorNativeRejected, agent.CodeOf(err))
		})
	}
}

func TestProviderResumeRejectsReplayInit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cwd := t.TempDir()
	configDir := newResumeConfigDir(t)
	transcript := writeResumeTranscript(
		t,
		configDir,
		resumeProjectKey(t, cwd),
		claudeResumePeerSessionID,
		cwd,
	)
	peer := newClaudeResumePeer(t, claudeResumePeerScenario{
		CWD:            cwd,
		TranscriptPath: transcript,
		Frames: []string{resumeFrame(t, map[string]any{
			"type":       "system",
			"subtype":    "init",
			"session_id": claudeResumePeerSessionID,
			"cwd":        cwd,
			"isReplay":   true,
		})},
	})
	provider := newResumeProvider(
		t,
		peer.CLIPath,
		peer.Env,
		configDir,
		time.Second,
	)

	session, err := provider.Resume(ctx, agent.ResumeOptions{
		SessionID:   claudeResumePeerSessionID,
		OpenOptions: agent.OpenOptions{Cwd: cwd},
	})
	require.Error(t, err)
	assert.Nil(t, session)
	assert.Equal(t, agent.ErrorNativeRejected, agent.CodeOf(err))
}

func TestProviderResumeRejectsPostIdentityTranscriptReplacement(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cwd := t.TempDir()
	configDir := newResumeConfigDir(t)
	transcript := writeResumeTranscript(
		t,
		configDir,
		resumeProjectKey(t, cwd),
		claudeResumePeerSessionID,
		cwd,
	)
	peer := newClaudeResumePeer(t, claudeResumePeerScenario{
		CWD:            cwd,
		TranscriptPath: transcript,
		Mutation:       "replace",
		Replacement:    resumeMetadataLine(t, claudeResumePeerSessionID, cwd),
		Frames: []string{
			resumeInitFrame(t, claudeResumePeerSessionID, cwd),
		},
	})
	provider := newResumeProvider(
		t,
		peer.CLIPath,
		peer.Env,
		configDir,
		time.Second,
	)

	session, err := provider.Resume(ctx, agent.ResumeOptions{
		SessionID:   claudeResumePeerSessionID,
		OpenOptions: agent.OpenOptions{Cwd: cwd},
	})
	require.Error(t, err)
	assert.Nil(t, session)
	assert.Equal(t, agent.ErrorNativeRejected, agent.CodeOf(err))
}

func TestProviderResumeLateEvidenceTerminatesReturnedSession(t *testing.T) {
	for _, name := range []string{"wrong session", "wrong cwd", "replay init", "wrong main message"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cwd, config := t.TempDir(), newResumeConfigDir(t)
			writeResumeTranscript(t, config, resumeProjectKey(t, cwd), claudeResumePeerSessionID, cwd)
			frame := resumeInitFrame(t, claudeResumePeerSessionID, cwd)
			frames := []string{frame}
			switch name {
			case "wrong session":
				frames = []string{resumeInitFrame(t, "22222222-2222-4222-8222-222222222222", cwd)}
			case "wrong cwd":
				frames = []string{resumeInitFrame(t, claudeResumePeerSessionID, t.TempDir())}
			case "replay init":
				frames = []string{resumeFrame(t, map[string]any{"type": "system", "subtype": "init", "session_id": claudeResumePeerSessionID, "cwd": cwd, "isReplay": true})}
			case "wrong main message":
				frames = []string{resumeFrame(t, map[string]any{"type": "system", "subtype": "session_state_changed", "session_id": "22222222-2222-4222-8222-222222222222", "state": "idle"})}
			}
			peer := newClaudeResumePeer(t, claudeResumePeerScenario{CWD: cwd, Frames: []string{resumeLifecycleFrame(t, "hook_started")}, AfterStatus: frames, AfterStatusDelays: []int{100}})
			provider := newResumeProvider(t, peer.CLIPath, peer.Env, config, time.Second)
			session, err := provider.Resume(ctx, agent.ResumeOptions{SessionID: claudeResumePeerSessionID, OpenOptions: agent.OpenOptions{Cwd: cwd}})
			require.NoError(t, err)
			t.Cleanup(func() {
				if err := session.Close(context.Background()); err != nil {
					assert.Equal(t, agent.ErrorNativeRejected, agent.CodeOf(err))
				}
			})
			waitSessionDone(t, session)
			assert.Equal(t, agent.ErrorNativeRejected, agent.CodeOf(session.Wait(ctx)))
		})
	}
}

func TestProviderResumeAcceptsRepeatedMatchingInitAndFollowUpInput(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cwd := t.TempDir()
	configDir := newResumeConfigDir(t)
	transcript := writeResumeTranscript(
		t,
		configDir,
		resumeProjectKey(t, cwd),
		claudeResumePeerSessionID,
		cwd,
	)
	initFrame := func(commands ...string) string {
		return resumeFrame(t, map[string]any{
			"type":                "system",
			"subtype":             "init",
			"session_id":          claudeResumePeerSessionID,
			"cwd":                 cwd,
			"claude_code_version": "2.1.293",
			"slash_commands":      commands,
		})
	}
	peer := newClaudeResumePeer(t, claudeResumePeerScenario{
		CWD:            cwd,
		TranscriptPath: transcript,
		Frames: []string{
			initFrame("initial"),
		},
		AfterStatus: []string{
			initFrame("initial", "late"),
		},
		AfterStatusDelays: []int{250},
	})
	provider := newResumeProvider(
		t,
		peer.CLIPath,
		peer.Env,
		configDir,
		time.Second,
	)

	session, err := provider.Resume(ctx, agent.ResumeOptions{
		SessionID:   claudeResumePeerSessionID,
		OpenOptions: agent.OpenOptions{Cwd: cwd},
	})
	require.NoError(t, err)
	closeSessionOnCleanup(t, session)
	assert.Equal(t, claudeResumePeerSessionID, session.ID())

	stream, err := session.Events()
	require.NoError(t, err)
	requireStartupForwardingGap(t, ctx, stream)
	initial := nextEvent(t, ctx, stream)
	assert.Equal(t, agent.EventSessionCommandsUpdate, initial.Type())
	assert.Equal(t, agent.AvailableCommandsUpdatePayload{
		AvailableCommands: []agent.AvailableCommand{{Name: "initial"}},
	}, initial.Payload)
	late := nextEvent(t, ctx, stream)
	assert.Equal(t, agent.EventSessionCommandsUpdate, late.Type())
	assert.Equal(t, agent.AvailableCommandsUpdatePayload{
		AvailableCommands: []agent.AvailableCommand{{Name: "initial"}, {Name: "late"}},
	}, late.Payload)

	require.Eventually(t, func() bool {
		return agentclaude.InjectSupportedForTest(session)
	}, 3*time.Second, time.Millisecond)

	receipt, err := session.StartOrSteer(ctx, claudeTextInput("resumed context"))
	require.NoError(t, err)
	require.NotEmpty(t, receipt.Submission)
	requireSessionAlive(t, session, 250*time.Millisecond)

	require.NoError(t, session.Close(ctx))
	observation := readOpenPeerObservation(t, peer.Observation)
	require.Len(t, observation.UserFrames, 1)
	assert.JSONEq(t,
		`{"type":"user","message":{"role":"user","content":"resumed context"},"session_id":"","parent_tool_use_id":null,"priority":"next","shouldQuery":true,"uuid":`+
			jsonString(t, receipt.Submission)+`}`,
		string(observation.UserFrames[0]),
	)
}

func newResumeProvider(
	t *testing.T,
	cliPath string,
	env []string,
	configDir string,
	timeout time.Duration,
) *agentclaude.Core {
	t.Helper()
	return newResumeProviderWithHooks(t, cliPath, env, configDir, timeout, nil)
}

func newResumeProviderWithHooks(
	t *testing.T,
	cliPath string,
	env []string,
	configDir string,
	timeout time.Duration,
	hooks json.RawMessage,
) *agentclaude.Core {
	t.Helper()
	if configDir != "" {
		env = withClaudeConfigDir(env, configDir)
	}
	config := agentclaude.Config{
		Launch:                 &agentclaude.LaunchOptions{Executable: cliPath, Env: processenv.Complete(env)},
		InitializeTimeout:      timeout,
		DisableContextSampling: true,
	}
	if hooks != nil {
		config.Initialize = &claudetypes.InitializeOptions{Hooks: hooks}
	}
	provider := agentclaude.New(config)
	_, err := provider.Start(context.Background())
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, provider.Stop(context.Background()))
	})
	return provider
}

func withClaudeConfigDir(env []string, configDir string) []string {
	return append(slices.Clone(env), "CLAUDE_CONFIG_DIR="+configDir)
}

func newResumeConfigDir(t *testing.T) string {
	t.Helper()
	configDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(configDir, "projects"), 0o700))
	return configDir
}

func writeResumeTranscript(
	t *testing.T,
	configDir string,
	project string,
	id string,
	cwd string,
) string {
	t.Helper()
	return writeResumeSource(
		t,
		configDir,
		project,
		id,
		resumeMetadataLine(t, id, cwd),
	)
}

func writeResumeSource(
	t *testing.T,
	configDir string,
	project string,
	id string,
	source string,
) string {
	t.Helper()
	directory := filepath.Join(configDir, "projects", project)
	require.NoError(t, os.MkdirAll(directory, 0o700))
	path := filepath.Join(directory, id+".jsonl")
	require.NoError(t, os.WriteFile(path, []byte(source), 0o600))
	return path
}

func resumeMetadataLine(t *testing.T, id, cwd string) string {
	t.Helper()
	data, err := json.Marshal(map[string]any{
		"type":      "user",
		"sessionId": id,
		"cwd":       cwd,
		"message": map[string]any{
			"role":    "user",
			"content": "saved",
		},
	})
	require.NoError(t, err)
	return string(data) + "\n"
}

func resumeInitFrame(t *testing.T, id, cwd string) string {
	t.Helper()
	return resumeFrame(t, map[string]any{
		"type":                "system",
		"subtype":             "init",
		"session_id":          id,
		"cwd":                 cwd,
		"claude_code_version": "2.1.293",
	})
}

func resumeCallbackFrame(
	t *testing.T,
	requestID string,
	overrides map[string]any,
) string {
	t.Helper()
	input := map[string]any{
		"hook_event_name": "SessionStart",
		"source":          "resume",
		"session_id":      claudeResumePeerSessionIDID,
		"cwd":             claudeResumePeerCwdID,
		"transcript_path": claudeResumePeerTranscriptID,
	}
	maps.Copy(input, overrides)
	return resumeFrame(t, map[string]any{
		"type":       "control_request",
		"request_id": requestID,
		"request": map[string]any{
			"subtype":     "hook_callback",
			"callback_id": claudeResumePeerCallbackID,
			"input":       input,
		},
	})
}

func resumeLifecycleFrame(t *testing.T, subtype string) string {
	t.Helper()
	return resumeFrame(t, map[string]any{
		"type":       "system",
		"subtype":    subtype,
		"session_id": claudeResumePeerSessionIDID,
		"hook_id":    "resume-hook",
		"hook_name":  "SessionStart:resume",
	})
}

func resumeFrame(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	require.NoError(t, err)
	return string(data)
}

func requireSessionAlive(t *testing.T, session agent.Session, duration time.Duration) {
	t.Helper()
	waitCtx, cancelWait := context.WithTimeout(t.Context(), duration)
	defer cancelWait()
	require.ErrorIs(t, session.Wait(waitCtx), context.DeadlineExceeded)
}

func waitSessionDone(t *testing.T, session agent.Session) {
	t.Helper()
	waitCtx, cancelWait := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancelWait()
	_ = session.Wait(waitCtx)
	require.NoError(t, waitCtx.Err())
}
