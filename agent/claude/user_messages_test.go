package agentclaude_test

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentclaude "github.com/zoumo/agent-sdk-go/agent/claude"
	"github.com/zoumo/agent-sdk-go/client/claude"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func writeFakeClaudeCLI(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-claude")
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o700))
	return path
}

func TestClaudeDefaultNoEchoPreInitSupplementAndCounterexample(t *testing.T) {
	// Fake Claude 2.1.341 CLI that emits NO system/init before the first prompt.
	wireLog := filepath.Join(t.TempDir(), "wire.jsonl")
	script := `
for arg in "$@"; do
  if [ "$arg" = "--version" ]; then
    echo "2.1.341 (Claude Code)"
    exit 0
  fi
done
while IFS= read -r line; do
  printf '%s\n' "$line" >> "` + wireLog + `"
  case "$line" in
    *'"subtype":"initialize"'*)
      req_id=$(printf '%s' "$line" | sed -n 's/.*"request_id":"\([^"]*\)".*/\1/p')
      printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s","response":{"current_permission_mode":"bypassPermissions"}}}\n' "$req_id"
      ;;
    *'"subtype":"get_settings"'*)
      req_id=$(printf '%s' "$line" | sed -n 's/.*"request_id":"\([^"]*\)".*/\1/p')
      printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s","response":{"effective":{"sandbox":{"enabled":false}}}}}\n' "$req_id"
      ;;
    *'"subtype":"claim_session"'*)
      req_id=$(printf '%s' "$line" | sed -n 's/.*"request_id":"\([^"]*\)".*/\1/p')
      printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s","response":{"status":"ok","session_id":"claude-n2","cwd":"%s"}}}\n' "$req_id" "$PWD"
      ;;
    *'"type":"user"'*)
      case "$line" in
        *'"uuid":"00000000-0000-4000-8000-000000000001"'*)
          # Emit an independent external user observation alongside no local echo.
          printf '{"type":"user","session_id":"claude-n2","uuid":"ext-u1","origin":{"kind":"human"},"message":{"role":"user","content":"external hello"}}\n'
          ;;
        *'"uuid":"00000000-0000-4000-8000-000000000002"'*)
          # Unexpectedly echo the local attempt to prove counterexample stops future synthesis.
          printf '{"type":"user","session_id":"claude-n2","uuid":"echo-1","user_message_uuid":"00000000-0000-4000-8000-000000000002","origin":{"kind":"human"},"message":{"role":"user","content":"trigger echo"}}\n'
          ;;
        *'"uuid":"00000000-0000-4000-8000-000000000010"'*)
          ;;
      esac
      ;;
  esac
done
`
	cli := writeFakeClaudeCLI(t, script)
	cwd := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	core := agentclaude.New(agentclaude.Config{
		Launch:                 &agentclaude.LaunchOptions{Executable: cli, Dir: cwd},
		DisableContextSampling: true,
	})
	_, err := core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })

	session, err := core.Open(ctx, agent.OpenOptions{Cwd: cwd, DisableNativeEvents: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close(context.Background()) })

	stream, err := session.Events()
	require.NoError(t, err)

	// Pre-init capability confirms default Claude 2.1.341 has no regular echo.
	reporter := session.(agent.UserCapabilityReporter)
	caps := reporter.UserCapabilities(agent.UserInputOperationSubmit)
	assert.Equal(t, agent.UserCapabilityUnsupported, caps.Echo.Status)
	assert.Equal(t, "claude_2_1_341_default_stream_json_no_replay", caps.Echo.Basis)

	// First prompt MUST NOT wait for init and returns input.submitted once.
	submitter := session.(agent.UserInputSubmitter)
	orig := []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "改为 10 分钟"}}}
	prefix := "以下为历史。\n当前问题："
	res, err := submitter.SubmitUserInput(ctx, agent.UserSubmitRequest{
		InputID: "q2", AttemptID: "00000000-0000-4000-8000-000000000001", Purpose: agent.UserInputPurposeUser,
		Original: orig, Prefix: prefix,
	})
	require.NoError(t, err)
	assert.Equal(t, agent.InputApplied, res.Receipt.Result)
	require.NotNil(t, res.Receipt.Acceptance.Sent)
	assert.True(t, *res.Receipt.Acceptance.Sent)
	require.NotNil(t, res.Submitted)
	assert.Equal(t, "input.submitted", res.Submitted.Type)
	assert.Equal(t, "local", res.Submitted.Source)
	assert.Equal(t, "q2", res.Submitted.InputID)
	assert.Equal(t, "00000000-0000-4000-8000-000000000001", res.Submitted.AttemptID)
	assert.Equal(t, agent.UserSubmitEvidenceWritten, res.Submitted.Evidence)

	// ProjectUser shows ONLY Original (never merged prefix).
	projected, err := agent.ProjectUser(agent.UserObservation{Submitted: res.Submitted, Original: orig}, nil)
	require.NoError(t, err)
	assert.Equal(t, "改为 10 分钟", projected.Content[0].Text.Text)

	// Next stream delivers ONLY the independent external native user.message, never input.submitted.
	nextUser := func() agent.Event {
		t.Helper()
		for {
			ev, nextErr := stream.Next(ctx)
			require.NoError(t, nextErr)
			if ev.Type() == agent.EventSessionError {
				continue
			}
			return ev
		}
	}
	extEv := nextUser()
	require.Equalf(t, agent.EventUserMessage, extEv.Type(), "unexpected event: %+v", extEv)
	extRow, err := agent.ProjectUser(agent.UserObservation{Event: &extEv}, nil)
	require.NoError(t, err)
	require.NotNil(t, extRow)
	assert.True(t, extRow.CountsAsMainlineHuman())
	assert.Equal(t, "external hello", extRow.Content[0].Text.Text)

	// Non-human purpose NEVER synthesizes input.submitted.
	ctxRes, err := submitter.SubmitUserInput(ctx, agent.UserSubmitRequest{
		InputID: "ctx-1", AttemptID: "00000000-0000-4000-8000-000000000003", Purpose: agent.UserInputPurposeContext,
		Original: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "background"}}},
	})
	require.NoError(t, err)
	assert.Equal(t, agent.InputApplied, ctxRes.Receipt.Result)
	assert.Nil(t, ctxRes.Submitted)

	// Timeout / canceled context NEVER synthesizes input.submitted.
	canceledCtx, cancelNow := context.WithCancel(ctx)
	cancelNow()
	canceledRes, err := submitter.SubmitUserInput(canceledCtx, agent.UserSubmitRequest{
		InputID: "q-cancel", AttemptID: "00000000-0000-4000-8000-000000000004", Purpose: agent.UserInputPurposeUser,
		Original: orig,
	})
	require.Error(t, err)
	assert.Nil(t, canceledRes.Submitted)

	// Unexpected echo matching tracked attempt triggers counterexample -> echo becomes unknown.
	_, err = submitter.SubmitUserInput(ctx, agent.UserSubmitRequest{
		InputID: "q-ce", AttemptID: "00000000-0000-4000-8000-000000000002", Purpose: agent.UserInputPurposeUser,
		Original: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "trigger echo"}}},
	})
	require.NoError(t, err)
	ceEv := nextUser()
	assert.Equal(t, agent.EventUserMessage, ceEv.Type())
	assert.Equal(t, agent.UserCapabilityUnknown, reporter.UserCapabilities(agent.UserInputOperationSubmit).Echo.Status)

	// Subsequent attempt must NOT synthesize input.submitted after counterexample.
	afterCE, err := submitter.SubmitUserInput(ctx, agent.UserSubmitRequest{
		InputID: "q-after-ce", AttemptID: "00000000-0000-4000-8000-000000000005", Purpose: agent.UserInputPurposeUser,
		Original: orig,
	})
	require.NoError(t, err)
	assert.Nil(t, afterCE.Submitted)

	// Closed session rejection NEVER synthesizes input.submitted.
	require.NoError(t, session.Close(context.Background()))
	closedRes, err := submitter.SubmitUserInput(ctx, agent.UserSubmitRequest{
		InputID: "q-closed", AttemptID: "00000000-0000-4000-8000-000000000006", Purpose: agent.UserInputPurposeUser,
		Original: orig,
	})
	require.Error(t, err)
	assert.Nil(t, closedRes.Submitted)
	assert.Equal(t, agent.UserCapabilityNotReady, reporter.UserCapabilities(agent.UserInputOperationSubmit).Echo.Status)

	// Verify wire log received merged prefix+original on q2.
	data, err := os.ReadFile(wireLog)
	require.NoError(t, err)
	assert.Contains(t, string(data), `以下为历史。\n当前问题：改为 10 分钟`)
}

func openClaudeStreamSession(t *testing.T, cfg agentclaude.Config, frames []string) (context.Context, agent.Session, agent.EventStream) {
	t.Helper()
	cwd := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	cfg.DisableContextSampling = true
	assignedCh := make(chan string, 1)
	core := agentclaude.NewWithStream(cfg, func(_ context.Context, opts claude.SessionOptions) (agentclaude.TestStreamOpen, error) {
		assignedCh <- opts.SessionID
		return agentclaude.TestStreamOpen{
			Transport: claude.StreamTransport{Reader: outR, Writer: inW},
			Workspace: cwd,
			Env:       []string{"HOME=" + cwd},
		}, nil
	})
	_, err := core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })

	go func() {
		defer inR.Close()
		defer outW.Close()
		assignedID := <-assignedCh
		writeResponse := func(payload map[string]any) bool {
			resp, err := json.Marshal(payload)
			if err != nil {
				_ = outW.CloseWithError(err)
				return false
			}
			if _, err := outW.Write(append(resp, '\n')); err != nil {
				_ = outW.CloseWithError(err)
				return false
			}
			return true
		}
		dec := json.NewDecoder(inR)
		for {
			var req struct {
				Type      string `json:"type"`
				RequestID string `json:"request_id"`
				Request   struct {
					Subtype string `json:"subtype"`
				} `json:"request"`
			}
			if dec.Decode(&req) != nil {
				return
			}
			if req.Type == "control_request" && req.Request.Subtype == "initialize" {
				if !writeResponse(map[string]any{
					"type": "control_response",
					"response": map[string]any{
						"subtype": "success", "request_id": req.RequestID,
						"response": map[string]any{"current_permission_mode": "bypassPermissions"},
					},
				}) {
					return
				}
			} else if req.Type == "control_request" && req.Request.Subtype == "get_settings" {
				if !writeResponse(map[string]any{
					"type": "control_response",
					"response": map[string]any{
						"subtype": "success", "request_id": req.RequestID,
						"response": map[string]any{"effective": map[string]any{"sandbox": map[string]any{"enabled": false}}},
					},
				}) {
					return
				}
				for _, f := range frames {
					if assignedID != "" {
						f = strings.ReplaceAll(f, "claude-r1", assignedID)
					}
					f = strings.ReplaceAll(f, "/synthetic", cwd)
					if _, err := outW.Write([]byte(f + "\n")); err != nil {
						_ = outW.CloseWithError(err)
						return
					}
				}
			} else if req.Type == "control_request" && req.Request.Subtype == "claim_session" {
				sid := assignedID
				if sid == "" {
					sid = "claude-r1"
				}
				if !writeResponse(map[string]any{
					"type": "control_response",
					"response": map[string]any{
						"subtype": "success", "request_id": req.RequestID,
						"response": map[string]any{"status": "ok", "session_id": sid, "cwd": cwd},
					},
				}) {
					return
				}
			}
		}
	}()

	session, err := core.Open(ctx, agent.OpenOptions{Cwd: cwd, DisableNativeEvents: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close(context.Background()) })

	stream, err := session.Events()
	require.NoError(t, err)
	return ctx, session, stream
}

func runClaudeStream(t *testing.T, cfg agentclaude.Config, frames []string) (agent.UserCapabilities, agent.InjectReadinessInfo, *agent.InputSubmittedFact, []agent.Event) {
	t.Helper()
	ctx, session, stream := openClaudeStreamSession(t, cfg, frames)
	var events []agent.Event
	for {
		ev, nextErr := stream.Next(ctx)
		require.NoError(t, nextErr)
		events = append(events, ev)
		if msg, ok := ev.Payload.(agent.UserMessage); ok && msg.MessageID == "marker" {
			break
		}
	}
	caps := session.(agent.UserCapabilityReporter).UserCapabilities(agent.UserInputOperationSubmit)
	readiness := session.(agent.InjectReadinessReader).InjectReadiness()
	res, err := session.(agent.UserInputSubmitter).SubmitUserInput(ctx, agent.UserSubmitRequest{
		InputID: "q-permanent", AttemptID: "00000000-0000-4000-8000-000000000007", Purpose: agent.UserInputPurposeUser,
		Original: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "hi"}}},
	})
	require.NoErrorf(t, err, "events=%+v caps=%+v", events, caps)
	require.Equal(t, agent.InputApplied, res.Receipt.Result)
	require.Equal(t, new(true), res.Receipt.Acceptance.Sent)
	require.Equal(t, caps, res.Capabilities)
	return caps, readiness, res.Submitted, events
}

func TestClaudeReplayModeSelectiveAdmissionAndConfigConflicts(t *testing.T) {
	runWithStream := func(t *testing.T, cfg agentclaude.Config, frames []string) (agent.UserCapabilities, *agent.InputSubmittedFact, []agent.Event) {
		t.Helper()
		ctx, session, stream := openClaudeStreamSession(t, cfg, frames)
		// Wait briefly for init and staged frames to be projected.
		var events []agent.Event
		for {
			readCtx, stop := context.WithTimeout(ctx, 150*time.Millisecond)
			ev, nextErr := stream.Next(readCtx)
			stop()
			if nextErr != nil {
				break
			}
			events = append(events, ev)
		}
		caps := session.(agent.UserCapabilityReporter).UserCapabilities(agent.UserInputOperationSubmit)
		res, err := session.(agent.UserInputSubmitter).SubmitUserInput(ctx, agent.UserSubmitRequest{
			InputID: "q1", AttemptID: "00000000-0000-4000-8000-000000000008", Purpose: agent.UserInputPurposeUser,
			Original: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "hi"}}},
		})
		require.NoErrorf(t, err, "events=%+v caps=%+v", events, caps)
		return caps, res.Submitted, events
	}

	replayFrames := []string{
		`{"type":"system","subtype":"init","session_id":"claude-r1","cwd":"/synthetic","claude_code_version":"2.1.341"}`,
		`{"type":"user","session_id":"claude-r1","uuid":"cmd-1","isReplay":true,"origin":{"kind":"local_command_run"},"message":{"role":"user","content":"/help"}}`,
		`{"type":"user","session_id":"claude-r1","uuid":"syn-1","isReplay":true,"isSynthetic":true,"message":{"role":"user","content":"synthetic"}}`,
		`{"type":"user","session_id":"claude-r1","uuid":"sub-1","isReplay":true,"parent_tool_use_id":"tool-9","origin":{"kind":"human"},"message":{"role":"user","content":"subagent"}}`,
		`{"type":"user","session_id":"claude-r1","uuid":"tr-1","isReplay":true,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}}`,
		`{"type":"user","session_id":"claude-r1","uuid":"int-1","isReplay":true,"origin":{"kind":"human"},"message":{"role":"user","content":"[Request interrupted by user]"}}`,
		`{"type":"user","session_id":"claude-r1","uuid":"hum-1","isReplay":true,"user_message_uuid":"att-ok","origin":{"kind":"human"},"message":{"role":"user","content":"real human replay"}}`,
		`{"type":"user","session_id":"claude-r1","uuid":"hum-2","isReplay":true,"origin":{"kind":"human"},"message":{"role":"user","content":"以下为历史。\n当前问题：manual paste"}}`,
	}

	// 1. Verified replay enabled via config: only 2 real human replay frames admitted.
	caps, submitted, events := runWithStream(t, agentclaude.Config{ReplayUserMessages: true}, replayFrames)
	assert.Equal(t, agent.UserCapabilitySupported, caps.Echo.Status)
	assert.Nil(t, submitted)
	var admitted []string
	for _, ev := range events {
		if ev.Type() == agent.EventUserMessage {
			admitted = append(admitted, ev.Payload.(agent.UserMessage).Content[0].Text.Text)
		}
	}
	assert.Equal(t, []string{"real human replay", "以下为历史。\n当前问题：manual paste"}, admitted)

	// 2. Default mode (no replay flag): all isReplay frames remain dropped.
	defCaps, defSub, defEvents := runWithStream(t, agentclaude.Config{}, replayFrames)
	assert.Equal(t, agent.UserCapabilityUnsupported, defCaps.Echo.Status)
	require.NotNil(t, defSub)
	for _, ev := range defEvents {
		assert.NotEqual(t, agent.EventUserMessage, ev.Type())
	}

	// 3. Conflicting args -> unknown echo, no synthesis.
	conflictCaps, conflictSub, _ := runWithStream(t, agentclaude.Config{
		ReplayUserMessages: true,
		Launch:             &agentclaude.LaunchOptions{Args: []string{"--replay-user-messages=false"}},
	}, replayFrames[:1])
	assert.Equal(t, agent.UserCapabilityUnknown, conflictCaps.Echo.Status)
	assert.Nil(t, conflictSub)

	// 4. Unverified init version -> unknown echo, no synthesis.
	verFrames := []string{
		`{"type":"system","subtype":"init","session_id":"claude-r1","cwd":"/synthetic","claude_code_version":"2.2.0"}`,
	}
	verCaps, verSub, _ := runWithStream(t, agentclaude.Config{}, verFrames)
	assert.Equal(t, agent.UserCapabilityUnknown, verCaps.Echo.Status)
	assert.Nil(t, verSub)

	// 5. Format override -> unknown echo, no synthesis.
	fmtCaps, fmtSub, _ := runWithStream(t, agentclaude.Config{
		Launch: &agentclaude.LaunchOptions{Args: []string{"--output-format", "text"}},
	}, replayFrames[:1])
	assert.Equal(t, agent.UserCapabilityUnknown, fmtCaps.Echo.Status)
	assert.Nil(t, fmtSub)
}

func TestClaudeRetainedUserRevisions(t *testing.T) {
	const original = `[{"type":"text","text":"left"},{"type":"text","text":"right"}]`
	f := newHistoryFixture(t,
		`{"type":"user","uuid":"u1","parentUuid":null,"sessionId":"SID","cwd":"CWD","origin":{"kind":"human"},"message":{"role":"user","content":`+original+`}}`,
		`{"type":"assistant","uuid":"a1","parentUuid":"u1","sessionId":"SID","message":{"role":"assistant","content":"answer"}}`)
	f.options.DisableNativeEvents = true
	source, err := os.ReadFile(f.path)
	require.NoError(t, err)
	anchor := &agent.HistoryCoverageAnchor{SourceDomain: f.config, SessionID: f.options.SessionID, RecordUUID: "u1"}
	var known agent.UserCorrelationMap
	rows := make(map[string][]string)
	for _, tc := range []struct {
		name, replacement string
		anchor            *agent.HistoryCoverageAnchor
		want              []string
	}{
		{name: "rebuild", want: []string{"left", "right"}},
		{name: "overlap", anchor: anchor, want: []string{"left", "right"}},
		{name: "revised with repeated text", anchor: anchor, replacement: `[{"type":"text","text":"new"},{"type":"text","text":"new"}]`, want: []string{"new", "new"}},
		{name: "shortened", anchor: anchor, replacement: `"short"`, want: []string{"short"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if tc.replacement != "" {
				updated := strings.Replace(string(source), original, tc.replacement, 1)
				require.NoError(t, os.WriteFile(f.path, []byte(updated), 0o600))
			}
			s, err := f.provider.ResumeWithCoverage(ctx, agent.RecoveryOptions{ResumeOptions: f.options, Anchor: tc.anchor})
			require.NoError(t, err)
			closeSessionOnCleanup(t, s)
			report := s.Coverage()
			require.Equal(t, agent.HistoryCoverageComplete, report.Status, report.GapDetail)
			assert.Equal(t, tc.anchor == nil, report.Rebuilt)
			stream, err := s.Events()
			require.NoError(t, err)
			var items, raw []string
			for {
				ev, err := stream.Next(ctx)
				require.NoError(t, err)
				if ev.Type() == agent.EventAgentMessage {
					break
				}
				require.Equal(t, agent.EventUserMessage, ev.Type())
				assert.Nil(t, ev.Native)
				assert.Nil(t, ev.Replay)
				items = append(items, ev.ItemID)
				content := ev.Payload.(agent.UserMessage).Content
				require.Len(t, content, 1)
				raw = append(raw, content[0].Text.Text)
				meta, err := json.Marshal(ev.Meta)
				require.NoError(t, err)
				assert.NotContains(t, string(meta), `"left"`)
				assert.NotContains(t, string(meta), `"right"`)
				if ev.ItemID == "u1:0" && tc.replacement == "" {
					wire, err := json.Marshal(ev)
					require.NoError(t, err)
					assert.NotContains(t, string(wire), `"right"`)
					var block agent.Event
					require.NoError(t, json.Unmarshal(wire, &block))
					// A detached block lacks the other texts and cannot replace a whole row.
					partial, err := agent.ProjectUser(agent.UserObservation{Event: &block}, known)
					assert.Error(t, err)
					assert.Nil(t, partial)
				}

				row, err := agent.ProjectUser(agent.UserObservation{Event: &ev, AuthoritativeHistory: true}, known)
				require.NoError(t, err)
				require.NotNil(t, row)
				assert.True(t, row.CountsAsMainlineHuman())
				assert.Equal(t, f.config, row.NativeDomain)
				assert.Equal(t, "u1", row.NativeItemID)
				assert.Equal(t, len(rows) != 0, row.Revision)
				rows[row.Key] = userTexts(t, row.Content)
				assert.Equal(t, tc.want, rows[row.Key])
				known.Record(agent.UserCorrelationEntry{Key: row.Key, Root: row.Root, Domain: row.NativeDomain, Source: row.Source})
				require.NotEmpty(t, row.Content)
				row.Content[0].Text.Text = "mutated"
				assert.Equal(t, raw[len(raw)-1], content[0].Text.Text)
			}
			assert.Equal(t, []string{"u1:0", "u1:1"}[:len(tc.want)], items)
			assert.Equal(t, tc.want, raw)
			require.Len(t, rows, 1)
			for _, chunks := range rows {
				assert.Equal(t, tc.want, chunks)
			}
			require.NoError(t, s.Close(ctx))
			assert.Empty(t, readOpenPeerObservation(t, f.peer.Observation).UserFrames)
		})
	}
}

func TestClaudeRetainedUserSources(t *testing.T) {
	const wrapped = `[{"type":"text","text":"history\nleft"},{"type":"text","text":"right"}]`
	f := newHistoryFixture(t,
		`{"type":"user","uuid":"linked","parentUuid":null,"sessionId":"SID","cwd":"CWD","origin":{"kind":"human"},"user_message_uuid":"00000000-0000-4000-8000-000000000009","message":{"role":"user","content":`+wrapped+`}}`,
		`{"type":"user","uuid":"pasted","parentUuid":"linked","sessionId":"SID","origin":{"kind":"human"},"message":{"role":"user","content":`+wrapped+`}}`,
		`{"type":"assistant","uuid":"call","parentUuid":"pasted","sessionId":"SID","message":{"role":"assistant","content":[{"type":"tool_use","id":"tool","name":"Read","input":{}}]}}`,
		`{"type":"user","uuid":"mixed","parentUuid":"call","sessionId":"SID","origin":{"kind":"human"},"message":{"role":"user","content":[{"type":"text","text":"one"},{"type":"tool_result","tool_use_id":"tool","content":"output"},{"type":"text","text":"two"}]}}`,
		`{"type":"assistant","uuid":"end","parentUuid":"mixed","sessionId":"SID","message":{"role":"assistant","content":"answer"}}`)
	f.options.DisableNativeEvents = true
	var known agent.UserCorrelationMap
	known.Record(agent.UserCorrelationEntry{
		Root: f.options.SessionID, Domain: f.config, Source: agent.DialogueUserSourceLocal,
		Key: "local", AttemptID: "00000000-0000-4000-8000-000000000009", InputID: "question", Purpose: agent.UserInputPurposeUser, Prefix: "history\n",
		Original: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "left"}}, {Text: &agent.ContentBlockText{Text: "right"}}},
	})
	rows := make(map[string][]string)
	for _, mode := range []string{"recovery", "replay"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			var session agent.Session
			if mode == "replay" {
				session = f.resume(t)
			} else {
				s, err := f.provider.ResumeWithCoverage(ctx, agent.RecoveryOptions{ResumeOptions: f.options})
				require.NoError(t, err)
				closeSessionOnCleanup(t, s)
				require.Equal(t, agent.HistoryCoverageComplete, s.Coverage().Status, s.Coverage().GapDetail)
				session = s
			}
			stream, err := session.Events()
			require.NoError(t, err)
			var items []string
			for {
				ev, err := stream.Next(ctx)
				require.NoError(t, err)
				if ev.Type() == agent.EventAgentMessage {
					break
				}
				items = append(items, ev.ItemID)
				row, err := agent.ProjectUser(agent.UserObservation{Event: &ev, AuthoritativeHistory: true}, known)
				require.NoError(t, err)
				if ev.Type() != agent.EventUserMessage {
					assert.Nil(t, row)
					continue
				}
				require.NotNil(t, row)
				assert.True(t, row.CountsAsMainlineHuman())
				assert.Equal(t, mode, row.Origin)
				assert.Equal(t, f.config, row.NativeDomain)
				if row.NativeItemID == "linked" {
					assert.Equal(t, "local", row.AliasOf)
					assert.Equal(t, "question", row.InputID)
				} else {
					assert.Empty(t, row.AliasOf)
				}
				rows[row.Key] = userTexts(t, row.Content)
				known.Record(agent.UserCorrelationEntry{Key: row.Key, Root: row.Root, Domain: row.NativeDomain, Source: row.Source})
			}
			assert.Equal(t, []string{"linked:0", "linked:1", "pasted:0", "pasted:1", "tool", "mixed:0", "tool", "mixed:2"}, items)
			prefix := "native:" + f.config + ":" + f.options.SessionID + ":main:"
			assert.Equal(t, map[string][]string{
				prefix + "linked": {"left", "right"},
				prefix + "pasted": {"history\nleft", "right"},
				prefix + "mixed":  {"one", "two"},
			}, rows)
			if mode == "replay" {
				end, err := stream.Next(ctx)
				require.NoError(t, err)
				assert.Equal(t, agent.EventReplayCompleted, end.Type())
			}
			require.NoError(t, session.Close(ctx))
			assert.Empty(t, readOpenPeerObservation(t, f.peer.Observation).UserFrames)
		})
	}
}

func TestClaudeRetainedUserInvalidBlock(t *testing.T) {
	f := newHistoryFixture(t, `{"type":"user","uuid":"u1","parentUuid":null,"sessionId":"SID","cwd":"CWD","origin":{"kind":"human"},"message":{"role":"user","content":[{"type":"text","text":"left"},{"type":"tool_result","tool_use_id":"missing"},{"type":"text","text":"right"}]}}`)
	f.options.DisableNativeEvents = true
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s, err := f.provider.ResumeWithCoverage(ctx, agent.RecoveryOptions{ResumeOptions: f.options})
	require.NoError(t, err)
	closeSessionOnCleanup(t, s)
	assert.Equal(t, agent.HistoryCoverageGap, s.Coverage().Status)
	assert.Equal(t, "projection_failed", s.Coverage().GapReason)
	assert.Nil(t, s.Coverage().NextAnchor)
	stream, err := s.Events()
	require.NoError(t, err)
	gap, err := stream.Next(ctx)
	require.NoError(t, err)
	assert.Equal(t, agent.EventSessionError, gap.Type())
	require.NoError(t, s.Close(ctx))

	// Replay may already have delivered the first block when validation fails.
	// Its projection must not include text beyond the invalid tool result.
	replay := f.resume(t)
	stream, err = replay.Events()
	require.NoError(t, err)
	first, err := stream.Next(ctx)
	require.NoError(t, err)
	require.Equal(t, "u1:0", first.ItemID)
	row, err := agent.ProjectUser(agent.UserObservation{Event: &first}, nil)
	require.NoError(t, err)
	require.NotNil(t, row)
	assert.Equal(t, []string{"left"}, userTexts(t, row.Content))
	_, err = stream.Next(ctx)
	require.Error(t, err)
}

func userTexts(t *testing.T, blocks []agent.ContentBlock) []string {
	t.Helper()
	var texts []string
	for _, block := range blocks {
		require.NotNil(t, block.Text)
		texts = append(texts, block.Text.Text)
	}
	return texts
}

func TestClaudeResumeWithCoverageAndOrdinaryResume(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	configDir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	projectDir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	const sessionID = "11111111-2222-4333-8444-555555555555"
	projectKey := claudeProjectKey(projectDir)
	transcriptDir := filepath.Join(configDir, "projects", projectKey)
	require.NoError(t, os.MkdirAll(transcriptDir, 0o700))
	transcriptPath := filepath.Join(transcriptDir, sessionID+".jsonl")
	lines := `{"type":"user","uuid":"u1","parentUuid":null,"sessionId":"` + sessionID + `","cwd":"` + projectDir + `","timestamp":"2026-12-29T00:00:01Z","message":{"role":"user","content":"first"}}
{"type":"assistant","uuid":"a1","parentUuid":"u1","sessionId":"` + sessionID + `","cwd":"` + projectDir + `","timestamp":"2026-12-29T00:00:02Z","message":{"id":"resp1","role":"assistant","content":[{"type":"text","text":"answer1"}]}}
{"type":"user","uuid":"u2","parentUuid":"a1","sessionId":"` + sessionID + `","cwd":"` + projectDir + `","timestamp":"2026-12-29T00:00:03Z","message":{"role":"user","content":"second"}}
`
	require.NoError(t, os.WriteFile(transcriptPath, []byte(lines), 0o600))
	cli := writeFakeClaudeCLI(t, `for arg in "$@"; do if [ "$arg" = "--version" ]; then echo "2.1.341 (Claude Code)"; exit 0; fi; done`)

	newCore := func() *agentclaude.Core {
		core := agentclaude.NewWithStream(agentclaude.Config{
			Launch:                 &agentclaude.LaunchOptions{Executable: cli, Dir: projectDir, Env: processenv.Complete([]string{"CLAUDE_CONFIG_DIR=" + configDir})},
			DisableContextSampling: true,
		}, func(_ context.Context, _ claude.SessionOptions) (agentclaude.TestStreamOpen, error) {
			inR, inW := io.Pipe()
			outR, outW := io.Pipe()
			go func() {
				defer inR.Close()
				defer outW.Close()
				dec := json.NewDecoder(inR)
				for {
					var req struct {
						Type      string `json:"type"`
						RequestID string `json:"request_id"`
						Request   struct {
							Subtype string `json:"subtype"`
						} `json:"request"`
					}
					if dec.Decode(&req) != nil {
						return
					}
					var resp []byte
					switch req.Request.Subtype {
					case "initialize":
						resp, _ = json.Marshal(map[string]any{
							"type":     "control_response",
							"response": map[string]any{"subtype": "success", "request_id": req.RequestID, "response": map[string]any{"current_permission_mode": "bypassPermissions"}},
						})
					case "get_settings":
						resp, _ = json.Marshal(map[string]any{
							"type":     "control_response",
							"response": map[string]any{"subtype": "success", "request_id": req.RequestID, "response": map[string]any{"effective": map[string]any{"sandbox": map[string]any{"enabled": false}}}},
						})
					case "get_status":
						resp, _ = json.Marshal(map[string]any{
							"type": "control_response",
							"response": map[string]any{
								"subtype": "success", "request_id": req.RequestID,
								"response": map[string]any{
									"sections": []map[string]any{{
										"rows": []map[string]string{
											{"label": "Session ID", "value": sessionID},
											{"label": "cwd", "value": projectDir},
										},
									}},
								},
							},
						})
					}
					if len(resp) > 0 {
						_, _ = outW.Write(append(resp, '\n'))
					}
				}
			}()
			return agentclaude.TestStreamOpen{
				Transport: claude.StreamTransport{Reader: outR, Writer: inW},
				Workspace: projectDir,
				Env:       []string{"CLAUDE_CONFIG_DIR=" + configDir},
			}, nil
		})
		_, err := core.Start(ctx)
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })
		return core
	}

	// 1. Full rebuild with no anchor.
	core1 := newCore()
	s1, err := core1.ResumeWithCoverage(ctx, agent.RecoveryOptions{
		ResumeOptions: agent.ResumeOptions{SessionID: sessionID, OpenOptions: agent.OpenOptions{Cwd: projectDir, DisableNativeEvents: true}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s1.Close(context.Background()) })
	r1 := s1.Coverage()
	require.Equalf(t, agent.HistoryCoverageComplete, r1.Status, "gap=%s detail=%s", r1.GapReason, r1.GapDetail)
	assert.True(t, r1.Rebuilt)
	require.NotNil(t, r1.NextAnchor)
	assert.Equal(t, "u2", r1.NextAnchor.RecordUUID)

	// 2. Anchor lost reports explicit gap without advancing anchor.
	core2 := newCore()
	s2, err := core2.ResumeWithCoverage(ctx, agent.RecoveryOptions{
		ResumeOptions: agent.ResumeOptions{SessionID: sessionID, OpenOptions: agent.OpenOptions{Cwd: projectDir, DisableNativeEvents: true}},
		Anchor:        &agent.HistoryCoverageAnchor{SourceDomain: configDir, SessionID: sessionID, RecordUUID: "missing-uuid"},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s2.Close(context.Background()) })
	r2 := s2.Coverage()
	assert.Equal(t, agent.HistoryCoverageGap, r2.Status)
	assert.Equal(t, "anchor_lost", r2.GapReason)
	assert.Nil(t, r2.NextAnchor)

	// 3. Ordinary Resume does not implement RecoverableSession.
	core3 := newCore()
	ordinary, err := core3.Resume(ctx, agent.ResumeOptions{SessionID: sessionID, OpenOptions: agent.OpenOptions{Cwd: projectDir, DisableNativeEvents: true}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = ordinary.Close(context.Background()) })
	_, ok := ordinary.(agent.RecoverableSession)
	assert.False(t, ok)
}

func TestClaudeMainAndChildInitCapabilities(t *testing.T) {
	const (
		marker   = `{"type":"user","session_id":"claude-r1","uuid":"marker","origin":{"kind":"human"},"message":{"role":"user","content":"barrier"}}`
		child    = `{"type":"system","subtype":"init","session_id":"claude-r1","agent_id":"child-1","cwd":"/synthetic","claude_code_version":"2.1.341"}`
		childNew = `{"type":"system","subtype":"init","session_id":"claude-r1","agent_id":"child-1","cwd":"/synthetic","claude_code_version":"2.2.0"}`
		main     = `{"type":"system","subtype":"init","session_id":"claude-r1","cwd":"/synthetic","claude_code_version":"2.1.341"}`
		mainNew  = `{"type":"system","subtype":"init","session_id":"claude-r1","cwd":"/synthetic","claude_code_version":"2.2.0"}`
		old      = `{"type":"system","subtype":"init","session_id":"claude-r1","cwd":"/synthetic","claude_code_version":"2.1.258"}`
		missing  = `{"type":"system","subtype":"init","session_id":"claude-r1","cwd":"/synthetic"}`
	)
	cases := []struct {
		name             string
		frames           []string
		wantStatus       agent.UserCapabilityStatus
		wantBasis        string
		wantWritten      bool
		wantInjectStatus agent.InjectReadinessStatus
		wantInjectChan   agent.InjectChannel
		wantInjectReason string
	}{
		{
			name:       "no init",
			frames:     []string{marker},
			wantStatus: agent.UserCapabilityUnknown,
			wantBasis:  "cli_version_unconfirmed",
		},
		{
			name:       "missing version",
			frames:     []string{missing, marker},
			wantStatus: agent.UserCapabilityUnknown,
			wantBasis:  "cli_version_unconfirmed",
		},
		{
			name:       "missing then verified",
			frames:     []string{missing, main, marker},
			wantStatus: agent.UserCapabilityUnknown,
			wantBasis:  "init_version_conflict",
		},
		{
			name:       "verified then missing",
			frames:     []string{main, missing, marker},
			wantStatus: agent.UserCapabilityUnknown,
			wantBasis:  "init_version_conflict",
		},
		{
			name:       "old then verified",
			frames:     []string{old, main, marker},
			wantStatus: agent.UserCapabilityUnknown,
			wantBasis:  "init_version_conflict",
		},
		{
			name:       "verified then old",
			frames:     []string{main, old, marker},
			wantStatus: agent.UserCapabilityUnknown,
			wantBasis:  "init_version_conflict",
		},
		{
			name:             "same injection support but distinct versions",
			frames:           []string{mainNew, main, marker},
			wantStatus:       agent.UserCapabilityUnknown,
			wantBasis:        "init_version_conflict",
			wantInjectStatus: agent.InjectReadinessUnknown,
			wantInjectChan:   agent.InjectChannelSingle,
			wantInjectReason: "init_version_conflict",
		},
		{
			name:       "conflict persists",
			frames:     []string{main, old, child, main, main, marker},
			wantStatus: agent.UserCapabilityUnknown,
			wantBasis:  "init_version_conflict",
		},
		{
			name:        "fresh attachment",
			frames:      []string{main, main, marker},
			wantStatus:  agent.UserCapabilityUnsupported,
			wantBasis:   "claude_2_1_341_default_stream_json_no_replay",
			wantWritten: true,
		},
		{
			name:       "child init only",
			frames:     []string{child, marker},
			wantStatus: agent.UserCapabilityUnknown,
			wantBasis:  "cli_version_unconfirmed",
		},
		{
			name:       "unverified child init only",
			frames:     []string{childNew, marker},
			wantStatus: agent.UserCapabilityUnknown,
			wantBasis:  "cli_version_unconfirmed",
		},
		{
			name:        "main init",
			frames:      []string{main, marker},
			wantStatus:  agent.UserCapabilityUnsupported,
			wantBasis:   "claude_2_1_341_default_stream_json_no_replay",
			wantWritten: true,
		},
		{
			name:        "child then main init",
			frames:      []string{childNew, main, marker},
			wantStatus:  agent.UserCapabilityUnsupported,
			wantBasis:   "claude_2_1_341_default_stream_json_no_replay",
			wantWritten: true,
		},
		{
			name:        "main init then child newer",
			frames:      []string{main, childNew, marker},
			wantStatus:  agent.UserCapabilityUnsupported,
			wantBasis:   "claude_2_1_341_default_stream_json_no_replay",
			wantWritten: true,
		},
		{
			name:       "unverified main then child verified",
			frames:     []string{mainNew, child, marker},
			wantStatus: agent.UserCapabilityUnknown,
			wantBasis:  "unverified_init_cli_version",
		},
		{
			name:       "child verified then unverified main",
			frames:     []string{child, mainNew, marker},
			wantStatus: agent.UserCapabilityUnknown,
			wantBasis:  "unverified_init_cli_version",
		},
		{
			name:        "main verified with intervening child newer",
			frames:      []string{main, childNew, main, marker},
			wantStatus:  agent.UserCapabilityUnsupported,
			wantBasis:   "claude_2_1_341_default_stream_json_no_replay",
			wantWritten: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			caps, readiness, submitted, _ := runClaudeStream(t, agentclaude.Config{}, tc.frames)
			assert.Equal(t, tc.wantStatus, caps.Echo.Status)
			assert.Equal(t, tc.wantBasis, caps.Echo.Basis)
			if tc.wantInjectStatus != "" {
				assert.Equal(t, tc.wantInjectStatus, readiness.Status)
				assert.Equal(t, tc.wantInjectChan, readiness.Channel)
				assert.Equal(t, tc.wantInjectReason, readiness.Reason)
			}
			if tc.wantWritten {
				require.NotNil(t, submitted)
				assert.Equal(t, "input.submitted", submitted.Type)
				assert.Equal(t, agent.UserSubmitEvidenceWritten, submitted.Evidence)
			} else {
				assert.Nil(t, submitted)
			}
		})
	}
}

func TestClaudeReplayedInitRejectsAssignedSession(t *testing.T) {
	ctx, session, stream := openClaudeStreamSession(t, agentclaude.Config{}, []string{
		`{"type":"system","subtype":"init","session_id":"claude-r1","cwd":"/synthetic","claude_code_version":"2.1.341","isReplay":true}`,
	})
	for {
		ev, err := stream.Next(ctx)
		if err != nil {
			var detail *agent.Error
			require.ErrorAs(t, err, &detail)
			assert.Equal(t, agent.ErrorNativeRejected, detail.Code)
			assert.Equal(t, agentclaude.ErrorReasonInitializeReplayed, detail.Reason)
			break
		}
		assert.NotEqual(t, agent.EventUserMessage, ev.Type())
	}
	caps := session.(agent.UserCapabilityReporter).UserCapabilities(agent.UserInputOperationSubmit)
	assert.Equal(t, agent.UserCapabilityNotReady, caps.Echo.Status)
}

func TestClaudeLaunchAndInitEvidence(t *testing.T) {
	for _, tc := range []struct{ launch, init string }{{"2.1.342", "2.1.341"}, {"2.1.341", ""}} {
		t.Run(tc.launch, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cwd := t.TempDir()
			peer := newClaudeResumePeer(t, claudeResumePeerScenario{
				CWD: cwd, VersionOutput: tc.launch + " (Claude Code)\n", WaitForUser: true,
				BeforeInput: []string{
					`{"type":"system","subtype":"init","session_id":"__SESSION_ID__","cwd":"__CWD__","claude_code_version":"` + tc.init + `"}`,
					`{"type":"user","session_id":"__SESSION_ID__","uuid":"barrier","message":{"role":"user","content":"ready"}}`,
				},
			})
			core := agentclaude.New(agentclaude.Config{
				Launch:                 &agentclaude.LaunchOptions{Executable: peer.CLIPath, Env: processenv.Complete(peer.Env)},
				DisableContextSampling: true,
			})
			_, err := core.Start(ctx)
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })
			session, err := core.Open(ctx, agent.OpenOptions{Cwd: cwd, DisableNativeEvents: true})
			require.NoError(t, err)
			closeSessionOnCleanup(t, session)
			stream, err := session.Events()
			require.NoError(t, err)
			for {
				ev, err := stream.Next(ctx)
				require.NoError(t, err)
				if msg, ok := ev.Payload.(agent.UserMessage); ok && msg.MessageID == "barrier" {
					break
				}
			}
			res, err := session.(agent.UserInputSubmitter).SubmitUserInput(ctx, agent.UserSubmitRequest{
				InputID: "q", AttemptID: "00000000-0000-4000-8000-000000000008", Purpose: agent.UserInputPurposeUser,
				Original: claudeTextInput("question").Content,
			})
			require.NoError(t, err)
			assert.Equal(t, agent.InputApplied, res.Receipt.Result)
			assert.Equal(t, new(true), res.Receipt.Acceptance.Sent)
			assert.Equal(t, agent.UserCapabilityUnknown, res.Capabilities.Echo.Status)
			assert.Nil(t, res.Submitted)
			require.NoError(t, session.Close(ctx))
			assert.Len(t, readOpenPeerObservation(t, peer.Observation).UserFrames, 1)
		})
	}
}

func TestClaudeMultiBlockUserMarkers(t *testing.T) {
	const (
		interrupt = `[{"type":"text","text":"hello"},{"type":"text","text":"[Request interrupted by user]"}]`
		command   = `[{"type":"text","text":"<command-name>/help</command-name>"},{"type":"text","text":"hello"}]`
		output    = `[{"type":"text","text":"a"},{"type":"text","text":"<local-command-stdout>ok</local-command-stdout>"},{"type":"text","text":"b"}]`
		paste     = `[{"type":"text","text":"hello"},{"type":"text","text":"说明 [Request interrupted by user] 与 <command-name>/help</command-name>"}]`
	)
	cases := []struct {
		id, blocks string
		kind       agent.DialogueUserKind
		count      int
	}{
		{"interrupted", interrupt, agent.DialogueUserKindInterrupt, 2},
		{"command", command, agent.DialogueUserKindCommand, 2},
		{"output", output, agent.DialogueUserKindCommand, 3},
		{"paste", paste, agent.DialogueUserKindHuman, 2},
	}
	frames := []string{`{"type":"system","subtype":"init","session_id":"claude-r1","cwd":"/synthetic","claude_code_version":"2.1.341"}`}
	var lines []string
	parent := "null"
	for _, tc := range cases {
		body := `"origin":{"kind":"human"},"message":{"role":"user","content":` + tc.blocks + `}}`
		prefix := `{"type":"user","session_id":"claude-r1","uuid":"`
		frames = append(frames, prefix+tc.id+`",`+body, prefix+`replay-`+tc.id+`","isReplay":true,`+body)
		lines = append(lines, `{"type":"user","sessionId":"SID","cwd":"CWD","parentUuid":`+parent+`,"uuid":"`+tc.id+`",`+body)
		parent = `"` + tc.id + `"`
	}
	frames = append(frames, `{"type":"user","session_id":"claude-r1","uuid":"marker","message":{"role":"user","content":"done"}}`)
	lines = append(lines, `{"type":"assistant","uuid":"end","parentUuid":"paste","sessionId":"SID","message":{"role":"assistant","content":"done"}}`)
	check := func(t *testing.T, ev agent.Event, id string, kind agent.DialogueUserKind, count int) {
		t.Helper()
		row, err := agent.ProjectUser(agent.UserObservation{Event: &ev}, nil)
		require.NoError(t, err)
		require.NotNil(t, row)
		assert.Equal(t, id, row.NativeItemID)
		assert.Equal(t, kind, row.Kind)
		assert.Equal(t, kind == agent.DialogueUserKindHuman, row.CountsAsMainlineHuman())
		assert.Len(t, row.Content, count)
	}
	t.Run("live and stream replay", func(t *testing.T) {
		_, _, submitted, events := runClaudeStream(t, agentclaude.Config{ReplayUserMessages: true}, frames)
		require.Nil(t, submitted)
		users := make(map[string]agent.Event)
		for _, ev := range events {
			if msg, ok := ev.Payload.(agent.UserMessage); ok {
				assert.NotContains(t, users, msg.MessageID)
				users[msg.MessageID] = ev
			}
		}
		for _, tc := range cases {
			check(t, users[tc.id], tc.id, tc.kind, tc.count)
			if tc.kind != agent.DialogueUserKindHuman {
				assert.NotContains(t, users, "replay-"+tc.id)
			}
		}
		check(t, users["replay-paste"], "replay-paste", agent.DialogueUserKindHuman, 2)
		check(t, users["marker"], "marker", agent.DialogueUserKindUnverified, 1)
		assert.Len(t, users, len(cases)+2)
	})
	f := newHistoryFixture(t, lines...)
	f.options.DisableNativeEvents = true
	for _, mode := range []string{"replay", "recovery"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			var session agent.Session
			if mode == "replay" {
				session = f.resume(t)
			} else {
				s, err := f.provider.ResumeWithCoverage(ctx, agent.RecoveryOptions{ResumeOptions: f.options})
				require.NoError(t, err)
				closeSessionOnCleanup(t, s)
				require.Equal(t, agent.HistoryCoverageComplete, s.Coverage().Status)
				session = s
			}
			stream, err := session.Events()
			require.NoError(t, err)
			for _, tc := range cases {
				for range tc.count {
					ev, err := stream.Next(ctx)
					require.NoError(t, err)
					check(t, ev, tc.id, tc.kind, tc.count)
				}
			}
			end, err := stream.Next(ctx)
			require.NoError(t, err)
			assert.Equal(t, agent.EventAgentMessage, end.Type())
			require.NoError(t, session.Close(ctx))
		})
	}
}

func TestClaudeChildUserVisibilityAndProjection(t *testing.T) {
	const (
		mainInit    = `{"type":"system","subtype":"init","session_id":"claude-r1","cwd":"/synthetic","claude_code_version":"2.1.341"}`
		rootReplay  = `{"type":"user","session_id":"claude-r1","uuid":"root-replay","isReplay":true,"origin":{"kind":"human"},"message":{"role":"user","content":"from root"}}`
		childReplay = `{"type":"user","session_id":"claude-r1","agent_id":"child-1","uuid":"child-replay","isReplay":true,"origin":{"kind":"human"},"message":{"role":"user","content":"from child"}}`
		toolReplay  = `{"type":"user","session_id":"claude-r1","parent_tool_use_id":"tool-9","uuid":"tool-replay","isReplay":true,"origin":{"kind":"human"},"message":{"role":"user","content":"from tool"}}`
		marker      = `{"type":"user","session_id":"claude-r1","uuid":"marker","origin":{"kind":"human"},"message":{"role":"user","content":"barrier"}}`
		childLive   = `{"type":"user","session_id":"claude-r1","agent_id":"child-1","uuid":"child-live","origin":{"kind":"human"},"message":{"role":"user","content":"live child"}}`
		rootLive    = `{"type":"user","session_id":"claude-r1","uuid":"root-live","origin":{"kind":"human"},"message":{"role":"user","content":"live root"}}`
	)

	t.Run("replay excludes child and tool frames while keeping root mainline", func(t *testing.T) {
		caps, _, submitted, events := runClaudeStream(t, agentclaude.Config{ReplayUserMessages: true}, []string{
			mainInit, childReplay, toolReplay, rootReplay, marker,
		})
		assert.Equal(t, agent.UserCapabilitySupported, caps.Echo.Status)
		assert.Nil(t, submitted)
		texts := make(map[string][]agent.ContentBlock)
		for _, ev := range events {
			if ev.Type() != agent.EventUserMessage {
				continue
			}
			row, err := agent.ProjectUser(agent.UserObservation{Event: &ev}, nil)
			require.NoError(t, err)
			require.NotNil(t, row)
			require.Truef(t, row.CountsAsMainlineHuman(), "unexpected non-mainline user event: %+v", row)
			text := row.Content[0].Text.Text
			texts[text] = row.Content
		}
		assert.Contains(t, texts, "from root")
		assert.Contains(t, texts, "barrier")
		assert.NotContains(t, texts, "from child")
		assert.NotContains(t, texts, "from tool")
	})

	t.Run("live child agent id stays visible but is not mainline human", func(t *testing.T) {
		_, _, _, events := runClaudeStream(t, agentclaude.Config{}, []string{
			mainInit, childLive, rootLive, marker,
		})
		rows := make(map[string]*agent.DialogueUser)
		for _, ev := range events {
			if ev.Type() != agent.EventUserMessage {
				continue
			}
			row, err := agent.ProjectUser(agent.UserObservation{Event: &ev}, nil)
			require.NoError(t, err)
			require.NotNil(t, row)
			rows[row.Content[0].Text.Text] = row
		}
		childRow := rows["live child"]
		require.NotNil(t, childRow)
		assert.Equal(t, agent.DialogueUserKindSubagent, childRow.Kind)
		assert.False(t, childRow.CountsAsMainlineHuman())
		assert.Contains(t, childRow.Key, ":child:child-1:child-live")
		rootRow := rows["live root"]
		require.NotNil(t, rootRow)
		assert.Equal(t, agent.DialogueUserKindHuman, rootRow.Kind)
		assert.True(t, rootRow.CountsAsMainlineHuman())
		assert.Contains(t, rootRow.Key, ":main:")
		markerRow := rows["barrier"]
		require.NotNil(t, markerRow)
		assert.True(t, markerRow.CountsAsMainlineHuman())
	})
}

func TestClaudeRetainedChildUserProjection(t *testing.T) {
	f := newHistoryFixture(t,
		`{"type":"user","uuid":"root","parentUuid":null,"sessionId":"SID","cwd":"CWD","origin":{"kind":"human"},"message":{"role":"user","content":"root question"}}`,
		`{"type":"user","uuid":"child","parentUuid":"root","sessionId":"SID","agentId":"child-1","origin":{"kind":"human"},"message":{"role":"user","content":"child question"}}`,
		`{"type":"user","uuid":"child2","parentUuid":"child","sessionId":"SID","agent_id":"child-2","origin":{"kind":"human"},"message":{"role":"user","content":"child snake question"}}`,
		`{"type":"assistant","uuid":"end","parentUuid":"child2","sessionId":"SID","message":{"role":"assistant","content":"answer"}}`)
	f.options.DisableNativeEvents = true
	for _, mode := range []string{"recovery", "replay"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			var session agent.Session
			if mode == "replay" {
				session = f.resume(t)
			} else {
				s, err := f.provider.ResumeWithCoverage(ctx, agent.RecoveryOptions{ResumeOptions: f.options})
				require.NoError(t, err)
				closeSessionOnCleanup(t, s)
				require.Equal(t, agent.HistoryCoverageComplete, s.Coverage().Status, s.Coverage().GapDetail)
				session = s
			}
			stream, err := session.Events()
			require.NoError(t, err)
			rows := make(map[string]*agent.DialogueUser)
			for {
				ev, err := stream.Next(ctx)
				require.NoError(t, err)
				if ev.Type() == agent.EventAgentMessage {
					break
				}
				if ev.Type() != agent.EventUserMessage {
					continue
				}
				row, err := agent.ProjectUser(agent.UserObservation{Event: &ev, AuthoritativeHistory: true}, nil)
				require.NoError(t, err)
				require.NotNil(t, row)
				assert.Equal(t, f.config, row.NativeDomain)
				assert.Equal(t, mode, row.Origin)
				rows[row.Content[0].Text.Text] = row
			}
			rootRow := rows["root question"]
			require.NotNil(t, rootRow)
			assert.Equal(t, agent.DialogueUserKindHuman, rootRow.Kind)
			assert.True(t, rootRow.CountsAsMainlineHuman())
			assert.Contains(t, rootRow.Key, ":main:root")
			childRow := rows["child question"]
			require.NotNil(t, childRow)
			assert.Equal(t, agent.DialogueUserKindSubagent, childRow.Kind)
			assert.False(t, childRow.CountsAsMainlineHuman())
			assert.Contains(t, childRow.Key, ":child:child-1:child")
			child2Row := rows["child snake question"]
			require.NotNil(t, child2Row)
			assert.Equal(t, agent.DialogueUserKindSubagent, child2Row.Kind)
			assert.False(t, child2Row.CountsAsMainlineHuman())
			assert.Contains(t, child2Row.Key, ":child:child-2:child2")
			if mode == "replay" {
				end, err := stream.Next(ctx)
				require.NoError(t, err)
				assert.Equal(t, agent.EventReplayCompleted, end.Type())
			}
			require.NoError(t, session.Close(ctx))
			assert.Empty(t, readOpenPeerObservation(t, f.peer.Observation).UserFrames)
		})
	}
}

func TestClaudeRetainedConflictingAgentIDIsRejected(t *testing.T) {
	f := newHistoryFixture(t,
		`{"type":"user","uuid":"u1","parentUuid":null,"sessionId":"SID","cwd":"CWD","agentId":"child-1","agent_id":"child-2","origin":{"kind":"human"},"message":{"role":"user","content":"ambiguous child"}}`,
		`{"type":"assistant","uuid":"end","parentUuid":"u1","sessionId":"SID","message":{"role":"assistant","content":"answer"}}`)
	f.options.DisableNativeEvents = true
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s, err := f.provider.ResumeWithCoverage(ctx, agent.RecoveryOptions{ResumeOptions: f.options})
	require.NoError(t, err)
	closeSessionOnCleanup(t, s)
	report := s.Coverage()
	assert.Equal(t, agent.HistoryCoverageGap, report.Status)
	assert.Equal(t, "projection_failed", report.GapReason)
	assert.Nil(t, report.NextAnchor)
}

func claudeProjectKey(dir string) string {
	var out []byte
	for i := range len(dir) {
		c := dir[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			out = append(out, c)
		} else {
			out = append(out, '-')
		}
	}
	return string(out)
}
