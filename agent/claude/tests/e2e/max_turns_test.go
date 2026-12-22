package e2e_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentclaude "github.com/zoumo/agent-sdk-go/agent/claude"
	claudetypes "github.com/zoumo/agent-sdk-go/client/claude/types"
	claudetest "github.com/zoumo/agent-sdk-go/internal/testsupport/claude"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestUnifiedMaxTurnsFailure(t *testing.T) {
	cli, model, env := claudetest.AssignedSessionLiveEnvironment(t)
	cwd, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	file := filepath.Join(cwd, "sample.txt")
	require.NoError(t, os.WriteFile(file, []byte("turquoise\n"), 0o400))
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	core := agentclaude.New(agentclaude.Config{
		DisableContextSampling: true,
		Launch: &agentclaude.LaunchOptions{
			Executable: cli, Dir: cwd, Env: processenv.Complete(env),
			Args: []string{
				"--max-turns", "1", "--tools=Read", "--allowedTools=Read(./sample.txt)",
				"--setting-sources", "user", "--disable-slash-commands", "--no-session-persistence",
				"--system-prompt", "Complete the file reading task using Read only. Working directory: " + cwd,
			},
		},
	})
	_, err = core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, core.Stop(context.Background())) })
	session, err := core.Open(ctx, agent.OpenOptions{Cwd: cwd, Config: agent.SessionConfig{Model: model}})
	require.NoError(t, err)
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		require.NoError(t, session.Close(cleanup))
		require.NoError(t, session.Wait(cleanup))
	})
	stream, err := session.Events()
	require.NoError(t, err)
	prompt := "Use Read exactly once on " + file + " and then reply with the color written in that file. Do nothing else."
	receipt, err := session.StartOrSteer(ctx, agent.Input{
		Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: prompt}}},
	})
	require.NoError(t, err)
	require.Equal(t, agent.InputApplied, receipt.Result)
	require.NotEmpty(t, receipt.Submission)
	require.Equal(t, new(true), receipt.Acceptance.Sent)
	requireMaxTurnsFailure(t, ctx, stream, session.ID(), receipt.Submission, file, model)
}

func requireMaxTurnsFailure(t *testing.T, ctx context.Context, stream agent.EventStream, session, submission, file, model string) {
	t.Helper()
	var running, initialized, readDone, projected bool
	var readID, resultID string
	for {
		event, err := stream.Next(ctx)
		require.NoError(t, err)
		require.Equal(t, session, event.SessionID)
		kind, subtype, raw := claudeNativeEventEvidence(t, event)
		meta, _ := event.Meta["claude"].(map[string]any)
		if raw != nil && kind == "system" && subtype == "init" {
			var frame claudetypes.SystemEvent
			require.NoError(t, json.Unmarshal(raw, &frame))
			require.Equal(t, session, frame.SessionID)
			require.Equal(t, model, frame.Model)
			require.Equal(t, filepath.Dir(file), frame.CWD)
			initialized = true
		}
		// Only the first projection of a native frame carries Raw. Later
		// projections retain the native UUID and submission in Claude metadata.
		if raw != nil && kind == "result" {
			var frame claudetypes.Event
			require.NoError(t, json.Unmarshal(raw, &frame))
			require.True(t, readDone)
			require.Empty(t, resultID)
			require.True(t, isRootMaxTurns(&frame, session, submission), "expected a main-turn max_turns failure")
			var ids struct {
				Submissions []string `json:"user_message_uuids"`
			}
			require.NoError(t, json.Unmarshal(raw, &ids))
			require.Equal(t, []string{submission}, ids.Submissions)
			resultID = frame.UUID
		}
		switch payload := event.Payload.(type) {
		case agent.StateUpdatePayload:
			require.Equal(t, "system", kind)
			require.Equal(t, "session_state_changed", subtype)
			var state claudetypes.SystemEvent
			require.NoError(t, json.Unmarshal(raw, &state))
			require.Equal(t, session, state.SessionID)
			require.Equal(t, new(string(payload.State)), state.State)
			if payload.State == agent.StateRunning {
				require.False(t, running)
				running = true
				continue
			}
			require.Equal(t, agent.StateIdle, payload.State)
			require.Equal(t, agent.StateRunning, payload.PreviousState)
			require.True(t, projected, "idle before the matching SDK failure")
			t.Log("running -> submitted root Read completed -> error_max_turns -> matching native_result_error -> idle")
			return
		case agent.ToolCallPayload:
			require.True(t, running && initialized)
			require.Empty(t, readID)
			require.Equal(t, "assistant", kind)
			require.Equal(t, submission, meta["userMessageUuid"])
			require.Nil(t, meta["parentToolUseId"])
			require.Equal(t, "Read", payload.ToolName)
			input, err := json.Marshal(payload.RawInput)
			require.NoError(t, err)
			var args struct {
				Path string `json:"file_path"`
			}
			require.NoError(t, json.Unmarshal(input, &args))
			require.Equal(t, file, args.Path)
			require.NotEmpty(t, payload.ToolCallID)
			readID = payload.ToolCallID
		case agent.ToolResultPayload:
			require.False(t, readDone)
			require.Nil(t, meta["parentToolUseId"])
			require.NotEmpty(t, readID)
			require.Equal(t, readID, payload.ToolCallID)
			require.Equal(t, "completed", payload.Status)
			readDone = true
		case agent.SessionErrorPayload:
			if !running && payload.Reason == "native_relationship_gap" {
				continue
			}
			require.False(t, projected)
			require.True(t, matchesMaxTurnsError(payload, meta, submission, resultID), "unexpected SDK error reason %s", payload.Reason)
			projected = true
		}
	}
}

func isRootMaxTurns(frame *claudetypes.Event, session, submission string) bool {
	result := frame.Result
	return frame.Type == "result" && frame.UUID != "" && frame.SessionID == session &&
		frame.ParentToolUseID == nil && frame.AgentID == nil && (frame.Origin == nil || frame.Origin.Kind == "human") &&
		frame.UserMessageUUID != nil && *frame.UserMessageUUID == submission &&
		result != nil && result.IsError && result.Subtype == "error_max_turns" && result.TerminalReason == "max_turns"
}

func matchesMaxTurnsError(payload agent.SessionErrorPayload, meta map[string]any, submission, resultID string) bool {
	return resultID != "" && payload.Reason == "native_result_error" && meta["type"] == "result" &&
		meta["uuid"] == resultID && meta["userMessageUuid"] == submission &&
		meta["resultSubtype"] == "error_max_turns" && meta["terminalReason"] == "max_turns"
}

func TestMaxTurnsFailureEvidence(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*claudetypes.Event)
	}{
		{"interrupt", func(f *claudetypes.Event) {
			f.Result.Subtype = "error_during_execution"
			f.Result.TerminalReason = "interrupted"
		}},
		{"wrong terminal", func(f *claudetypes.Event) { f.Result.TerminalReason = "interrupted" }},
		{"non-error", func(f *claudetypes.Event) { f.Result.IsError = false }},
		{"child", func(f *claudetypes.Event) { f.ParentToolUseID = new("tool") }},
		{"other submission", func(f *claudetypes.Event) { f.UserMessageUUID = new("other") }},
		{"other session", func(f *claudetypes.Event) { f.SessionID = "other" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			frame := claudetypes.Event{
				Type: "result", SessionID: "root", UUID: "result-id", UserMessageUUID: new("input"),
				Result: &claudetypes.ResultEvent{IsError: true, Subtype: "error_max_turns", TerminalReason: "max_turns"},
			}
			require.True(t, isRootMaxTurns(&frame, "root", "input"))
			tc.change(&frame)
			require.False(t, isRootMaxTurns(&frame, "root", "input"))
		})
	}
	t.Run("startup and unrelated errors", func(t *testing.T) {
		meta := map[string]any{
			"type": "result", "uuid": "result-id", "userMessageUuid": "input",
			"resultSubtype": "error_max_turns", "terminalReason": "max_turns",
		}
		failure := agent.SessionErrorPayload{Reason: "native_result_error"}
		gap := agent.SessionErrorPayload{Reason: "native_relationship_gap"}
		require.True(t, matchesMaxTurnsError(failure, meta, "input", "result-id"))
		require.False(t, matchesMaxTurnsError(gap, meta, "input", "result-id"))
		require.False(t, matchesMaxTurnsError(failure, meta, "input", ""))
		require.False(t, matchesMaxTurnsError(failure, meta, "input", "other"))
		require.False(t, matchesMaxTurnsError(failure, meta, "other", "result-id"))
	})
}
