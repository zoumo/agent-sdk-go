package componentintegration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentpi "github.com/zoumo/agent-sdk-go/agent/pi"
	"github.com/zoumo/agent-sdk-go/agent/pi/tests/pipeer"
	"github.com/zoumo/agent-sdk-go/client/pi"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/historytest"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestMain(m *testing.M) {
	if os.Getenv("SDK_PI_PEER") == "1" {
		pipeer.Serve()
	}
	os.Exit(m.Run())
}

type fixture struct {
	ctx  context.Context
	core *agentpi.Core
	opts agent.ResumeOptions
	dir  string
}

func newFixture(t *testing.T, response string) fixture {
	t.Helper()
	return newHistoryFixture(t, response, false)
}

func newHistoryFixture(t *testing.T, response string, enableInject bool) fixture {
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	dir, cwd := t.TempDir(), t.TempDir()
	file := filepath.Join(dir, "saved.jsonl")
	data := fmt.Appendf(nil, `{"type":"session","id":"01-test","cwd":%q}`+"\n", cwd)
	var page struct{ Entries []json.RawMessage }
	require.NoError(t, json.Unmarshal([]byte(response), &page))
	for _, entry := range page.Entries {
		data = append(data, entry...)
		data = append(data, '\n')
	}
	require.NoError(t, os.WriteFile(file, data, 0o600))
	core := agentpi.New(agentpi.Config{
		Launch: &agentpi.LaunchOptions{Executable: exe, Args: []string{"--"}, Env: processenv.Declaration{}.WithOverrides(
			"SDK_PI_PEER=1", "SDK_PI_EXPECT_SESSION="+file, "SDK_PI_HISTORY_RESPONSE="+response, "PI_CODING_AGENT_SESSION_DIR="+dir,
		)},
		EnableInject:           enableInject,
		DisableContextSampling: true,
	})
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	_, err = core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })
	return fixture{ctx, core, agent.ResumeOptions{SessionID: "01-test", OpenOptions: agent.OpenOptions{Cwd: cwd}}, dir}
}

func (f fixture) resume(t *testing.T) agent.ReplaySession {
	t.Helper()
	var core agent.ReplayCore = f.core
	s, err := core.ResumeWithReplay(f.ctx, f.opts)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, s.Close(context.Background())) })
	return s
}

func TestResumeWithReplayActiveBranch(t *testing.T) {
	response, err := os.ReadFile("testdata/branched-entries.json")
	require.NoError(t, err)
	f := newFixture(t, string(response))
	// Lookup and the fresh peer handshake must both prove the requested ID.
	opts := f.opts
	opts.SessionID = "01"
	s, err := f.core.ResumeWithReplay(f.ctx, opts)
	require.ErrorIs(t, err, os.ErrNotExist)
	assert.Nil(t, s)

	other := filepath.Join(f.dir, "other.jsonl")
	require.NoError(t, os.WriteFile(other, fmt.Appendf(nil, `{"type":"session","id":"other-saved","cwd":%q}`, f.opts.Cwd), 0o600))
	opts.SessionID = "other-saved"
	opts.ProcessEnv = map[string]string{"SDK_PI_EXPECT_SESSION": other}
	s, err = f.core.ResumeWithReplay(f.ctx, opts)
	var failure *agent.Error
	require.ErrorAs(t, err, &failure)
	assert.ErrorContains(t, failure.Cause, "expected session")
	assert.Nil(t, s)
	s = f.resume(t)
	events, err := s.Events()
	require.NoError(t, err)
	require.Implements(t, (*agent.ConfigController)(nil), s)
	_, canInject := s.(agent.Injector)
	assert.False(t, canInject)
	source := s.ReplaySource()
	assert.Equal(t, s.ID(), source.SessionID)
	assert.Equal(t, agent.HistoryActiveBranch, source.Scope)
	assert.JSONEq(t, fmt.Sprintf(`{"sessionId":"01-test","cwd":%q}`, f.opts.Cwd), string(source.Native))

	var records []agent.Event
	result, err := historytest.Drain(f.ctx, events, func(_ context.Context, r agent.Event) error {
		records = append(records, r)
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, "get_entries_parent_chain", result.Verification)
	assert.Equal(t, "selected", result.Meta["leafId"])
	controls := result.Meta["controlRecords"].([]json.RawMessage)
	require.Len(t, controls, 3)
	assert.JSONEq(t, `{"type":"compaction","id":"compact","parentId":"r","summary":"Could not read x.","firstKeptEntryId":"a","tokensBefore":80}`, string(controls[2]))
	wantIDs := []string{"u", "a", "a", "a", "r", "selected"}
	wantParents := []string{"system", "u", "u", "u", "a", "compact"}
	wantItems := []string{"u", "a:0", "a:1", "a:2", "r", "selected:0"}
	wantTypes := []agent.EventType{agent.EventUserMessage, agent.EventAgentThinking, agent.EventAgentMessage, agent.EventAgentToolCall, agent.EventAgentToolResult, agent.EventAgentToolCall}
	require.Len(t, records, len(wantIDs))
	for i, r := range records {
		assert.Equal(t, wantIDs[i], r.Replay.NativeRecordID)
		assert.Equal(t, wantParents[i], r.Replay.NativeParentID)
		assert.Equal(t, wantItems[i], r.ItemID)
		assert.Equal(t, wantTypes[i], r.Type())
	}
	user := records[0].Payload.(agent.UserMessage)
	require.Len(t, user.Content, 2)
	assert.Equal(t, "Read it", user.Content[0].Text.Text)
	assert.Equal(t, "image/png", user.Content[1].Image.MIMEType)
	assert.Equal(t, "2026-01-01T00:00:00Z", records[0].Time.Format(time.RFC3339))
	assert.Equal(t, int64(12345), records[1].Time.UnixMilli())
	assert.Contains(t, string(records[1].Replay.Native), `"future":{"count":7}`)
	records[1].Replay.Native[0] = '!'
	assert.True(t, json.Valid(records[2].Replay.Native))
	assert.Equal(t, "import_observation", records[4].Meta["timeSource"])
	assert.False(t, records[4].Time.IsZero())
	call := records[3].Payload.(agent.ToolCallPayload)
	assert.JSONEq(t, `{"path":"x"}`, string(call.RawInput.(json.RawMessage)))
	out := records[4].Payload.(agent.ToolResultPayload)
	assert.Equal(t, call.ToolName, out.ToolName)
	assert.Equal(t, call.Kind, out.Kind)
	assert.Equal(t, "failed", out.Status)
	require.NotNil(t, out.RawOutput)
	assert.JSONEq(t, `[]`, string((*out.RawOutput).(json.RawMessage)))
	assert.Contains(t, string(records[4].Replay.Native), "missing file")
	pending := records[5].Payload.(agent.ToolCallPayload)
	assert.Equal(t, "unknown", pending.Status)
	assert.Equal(t, agent.ToolProviderMCP, pending.Provider)
	assert.Nil(t, pending.RawOutput)
	// Native disk history still exposes the abandoned branch.
	all, err := pi.ReadSessionHistory(f.ctx, pi.HistoryScope{Cwd: f.opts.Cwd, SessionDir: f.dir}, s.ID(), pi.HistoryWindow{})
	require.NoError(t, err)
	require.Len(t, all.Entries, 8)
	assert.Equal(t, "other", all.Entries[7].ID)
	receipt, err := s.StartOrSteer(f.ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "continue"}}}})
	require.NoError(t, err)
	assert.Equal(t, agent.InputAppliedNewWork, receipt.Result)
	// The first live event belongs to the new prompt. Its reply comes from the
	// same process that handled get_entries and checked the exact --session.
	for _, want := range []agent.EventType{agent.EventSessionStateUpdate, agent.EventSessionUnsupportedNativeEvent, agent.EventAgentMessage, agent.EventSessionStateUpdate} {
		event, err := events.Next(f.ctx)
		require.NoError(t, err)
		require.Equal(t, want, event.Type())
		assert.Equal(t, s.ID(), event.SessionID)
		if message, ok := event.Payload.(agent.AgentMessage); ok {
			assert.Equal(t, "Continued.", message.Content[0].Text.Text)
		}
	}
}

func TestReplayPreservesEnabledInjection(t *testing.T) {
	f := newHistoryFixture(t, `{"entries":[],"leafId":null}`, true)
	s := f.resume(t)
	require.Implements(t, (*agent.ConfigController)(nil), s)
	injector, ok := s.(agent.Injector)
	require.True(t, ok)
	stream, err := s.Events()
	require.NoError(t, err)
	marker, err := stream.Next(f.ctx)
	require.NoError(t, err)
	require.Equal(t, agent.EventReplayCompleted, marker.Type())
	receipt, err := injector.Inject(f.ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "retained context"}}}})
	require.NoError(t, err)
	require.Equal(t, new(true), receipt.Acceptance.NativeAccepted)
}

func TestHistoryReadFailures(t *testing.T) {
	const user = `{"id":"u","parentId":null,"type":"message","message":{"role":"user","content":"one"}}`
	for _, tc := range []struct {
		name, entries, leaf string
		prefix              int
	}{
		{"missing leaf", user, `"z"`, 0},
		{"missing parent", `{"id":"x","parentId":"gone","type":"label"}`, `"x"`, 0},
		{"omitted parent", `{"id":"x","type":"label"}`, `"x"`, 0},
		{"cycle", `{"id":"x","parentId":"y","type":"label"},{"id":"y","parentId":"x","type":"label"}`, `"y"`, 0},
		{"duplicate", user + "," + user, `"u"`, 0},
		{"unsupported entry", user + `,{"id":"x","parentId":"u","type":"custom_message","content":"injected"}`, `"x"`, 1},
		{"unknown block", user + `,{"id":"x","parentId":"u","type":"message","message":{"role":"assistant","content":[{"type":"future","text":"lost"}]}}`, `"x"`, 1},
		{"missing text", `{"id":"x","parentId":null,"type":"message","message":{"role":"user","content":[{"type":"text"}]}}`, `"x"`, 0},
		{"unknown role", `{"id":"x","parentId":null,"type":"message","message":{"role":"unknown","content":"hello"}}`, `"x"`, 0},
		{"orphan result", `{"id":"x","parentId":null,"type":"message","message":{"role":"toolResult","toolCallId":"missing","toolName":"read","isError":false}}`, `"x"`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, `{"entries":[`+tc.entries+`],"leafId":`+tc.leaf+`}`)
			s := f.resume(t)
			count := 0
			result, err := historytest.Read(f.ctx, s, func(context.Context, agent.Event) error { count++; return nil })
			require.Error(t, err)
			assert.Zero(t, result)
			assert.Equal(t, tc.prefix, count)
		})
	}
}

func TestHistoryReadEmptyAndOwnership(t *testing.T) {
	const prefix = `{"entries":[{"id":"u","parentId":null,"type":"message","message":{"role":"user","content":"hello"}}],"leafId":`
	t.Run("empty selection", func(t *testing.T) {
		f := newFixture(t, prefix+`null}`)
		s := f.resume(t)
		result, err := historytest.Read(f.ctx, s, func(context.Context, agent.Event) error { return errors.New("unexpected record") })
		require.NoError(t, err)
		assert.Contains(t, result.Meta, "leafId")
		assert.Nil(t, result.Meta["leafId"])
	})
	for _, mode := range []string{"cancel", "closed"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t, prefix+`"u"}`)
			s := f.resume(t)
			ctx, cancel := context.WithCancel(f.ctx)
			defer cancel()
			stream, err := s.Events()
			require.NoError(t, err)
			if mode == "closed" {
				require.NoError(t, s.Close(ctx))
				_, err := stream.Next(f.ctx)
				assert.Equal(t, agent.ErrorClosed, agent.CodeOf(err))
				return
			}
			first, err := stream.Next(ctx)
			require.NoError(t, err)
			require.Equal(t, "u", first.ItemID)
			cancel()
			_, err = stream.Next(ctx)
			require.ErrorIs(t, err, context.Canceled)
			_, err = stream.Next(f.ctx)
			require.ErrorIs(t, err, context.Canceled)
			_, err = f.core.ResumeWithReplay(f.ctx, f.opts)
			assert.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(err))
		})
	}
}

func TestHistoryToolResultOutput(t *testing.T) {
	const call = `{"id":"a","parentId":null,"type":"message","message":{"role":"assistant","content":[{"type":"toolCall","name":"read","id":"c","arguments":{}}]}}`
	for _, tc := range []struct{ name, content string }{
		{"absent", ""}, {"null", `,"content":null`}, {"empty", `,"content":[]`}, {"provided", `,"content":[{"type":"text","text":"ok"}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := `{"entries":[` + call + `,{"id":"r","parentId":"a","type":"message","message":{"role":"toolResult","toolCallId":"c","toolName":"read","isError":false` + tc.content + `}}],"leafId":"r"}`
			f := newFixture(t, response)
			s := f.resume(t)
			var outputs []agent.ToolResultPayload
			_, err := historytest.Read(f.ctx, s, func(_ context.Context, record agent.Event) error {
				if result, ok := record.Payload.(agent.ToolResultPayload); ok {
					outputs = append(outputs, result)
				}
				return nil
			})
			require.NoError(t, err)
			require.Len(t, outputs, 1)
			out := outputs[0]
			assert.Equal(t, "completed", out.Status)
			switch tc.name {
			case "absent":
				assert.Nil(t, out.RawOutput)
			case "null":
				require.NotNil(t, out.RawOutput)
				assert.Nil(t, *out.RawOutput)
			case "empty":
				require.NotNil(t, out.RawOutput)
				assert.JSONEq(t, `[]`, string((*out.RawOutput).(json.RawMessage)))
			case "provided":
				require.Len(t, out.Content, 1)
				assert.Equal(t, "ok", out.Content[0].Text.Text)
			}
		})
	}
}

func TestHistoryReadBackpressure(t *testing.T) {
	f := newFixture(t, `{"entries":[{"id":"a","parentId":null,"type":"message","message":{"role":"assistant","content":[{"type":"text","text":"first"},{"type":"text","text":"second"}]}}],"leafId":"a"}`)
	s := f.resume(t)
	entered := make(chan string, 2)
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := historytest.Read(f.ctx, s, func(ctx context.Context, r agent.Event) error {
			entered <- r.ItemID
			if r.ItemID == "a:0" {
				select {
				case <-release:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return nil
		})
		done <- err
	}()
	select {
	case id := <-entered:
		require.Equal(t, "a:0", id)
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
	// A concurrent claimant cannot start a second native read during delivery.
	_, err := historytest.Read(f.ctx, s, func(context.Context, agent.Event) error { return nil })
	require.Error(t, err)
	select {
	case id := <-entered:
		t.Fatalf("delivered %s to blocked consumer", id)
	case err := <-done:
		t.Fatalf("read finished with blocked consumer: %v", err)
	default:
	}
	close(release)
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
	require.Len(t, entered, 1)
	require.Equal(t, "a:1", <-entered)
}
