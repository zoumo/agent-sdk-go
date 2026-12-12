package agentclaude_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentclaude "github.com/zoumo/agent-sdk-go/agent/claude"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/historytest"
)

const retainedRoot = `{"type":"user","uuid":"root","parentUuid":null,"sessionId":"SID","cwd":"CWD","message":{"role":"user","content":"saved"}}`

type historyFixture struct {
	provider     *agentclaude.Core
	options      agent.ResumeOptions
	path, config string
	peer         claudeResumePeer
}

func newHistoryFixture(t *testing.T, lines ...string) historyFixture {
	t.Helper()
	cwd, config := t.TempDir(), newResumeConfigDir(t)
	source := strings.NewReplacer("SID", claudeResumePeerSessionID, `"CWD"`, resumeFrame(t, cwd)).Replace(strings.Join(lines, "\n") + "\n")
	path := writeResumeSource(t, config, resumeProjectKey(t, cwd), claudeResumePeerSessionID, source)
	peer := newClaudeResumePeer(t, claudeResumePeerScenario{CWD: cwd})
	provider := newResumeProvider(t, peer.CLIPath, peer.Env, config, 2*time.Second)
	options := agent.ResumeOptions{SessionID: claudeResumePeerSessionID, OpenOptions: agent.OpenOptions{Cwd: cwd, ProcessEnv: map[string]string{"CLAUDE_CONFIG_DIR": config}}}
	return historyFixture{provider: provider, options: options, config: config, path: path, peer: peer}
}

func (f historyFixture) resume(t *testing.T) agent.ReplaySession {
	t.Helper()
	var core agent.ReplayCore = f.provider
	s, err := core.ResumeWithReplay(t.Context(), f.options)
	require.NoError(t, err)
	closeSessionOnCleanup(t, s)
	return s
}

func TestClaudeRetainedMainChain(t *testing.T) {
	// The boundary starts a new parent chain. Neither the logical parent
	// (pre-compaction) nor the later sidechain belongs to its visible history.
	f := newHistoryFixture(t, retainedRoot,
		`{"type":"system","subtype":"compact_boundary","uuid":"boundary","parentUuid":null,"logicalParentUuid":"root","sessionId":"SID"}`,
		`{"type":"user","uuid":"summary","parentUuid":"boundary","isCompactSummary":true,"sessionId":"SID","message":{"role":"user","content":"retained summary"}}`,
		`{"type":"assistant","uuid":"answer","parentUuid":"summary","sessionId":"SID","timestamp":"2026-05-01T12:34:56.123Z","apiBlockIndex":2,"extra":9007199254740993,"message":{"id":"response","role":"assistant","content":[{"type":"thinking","thinking":"thought"},{"type":"thinking","signature":"sig"},{"type":"redacted_thinking","data":"secret"},{"type":"text","text":"answer"},{"type":"tool_use","id":"call","name":"mcp__store__find","input":{"n":9007199254740993}}]}}`,
		`{"type":"user","uuid":"result","parentUuid":"answer","sessionId":"SID","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"call","is_error":true,"content":"","truncated":true},{"type":"text","text":"next"}]}}`,
		`{"type":"assistant","uuid":"legacy","parentUuid":"result","sessionId":"SID","message":{"id":"old","role":"assistant","content":[{"type":"text","text":"legacy block"}]}}`,
		`{"type":"user","uuid":"side","parentUuid":"root","isSidechain":true,"sessionId":"SID","message":{"role":"user","content":"hidden"}}`)
	s := f.resume(t)
	require.Equal(t, f.options.SessionID, s.ID())
	require.Implements(t, (*agent.ConfigController)(nil), s)
	require.Implements(t, (*agent.Injector)(nil), s)
	src := s.ReplaySource()
	assert.Equal(t, agent.HistoryMainSession, src.Scope)
	assert.Equal(t, s.ID(), src.SessionID)
	var native agentclaude.HistorySource
	require.NoError(t, json.Unmarshal(src.Native, &native))
	assert.Equal(t, agentclaude.HistorySource{ID: s.ID(), Cwd: f.options.Cwd, ConfigDir: f.config, Path: f.path}, native)
	stream, err := s.Events()
	require.NoError(t, err)
	var records []agent.Event
	result, err := historytest.Drain(t.Context(), stream, func(_ context.Context, r agent.Event) error {
		records = append(records, r)
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, "ordered_raw_uuid_revalidation", result.Verification)
	assert.Equal(t, false, result.Meta["atomic"])
	assert.Equal(t, 3, result.Meta["queries"])
	require.Len(t, records, 7)
	wantItems := []string{"summary:0", "response:2", "response:5", "call", "call", "result:1", "retained::legacy:0"}
	wantTypes := []agent.EventType{agent.EventUserMessage, agent.EventAgentThinking, agent.EventAgentMessage, agent.EventAgentToolCall, agent.EventAgentToolResult, agent.EventUserMessage, agent.EventAgentMessage}
	for i, r := range records {
		assert.Equal(t, wantItems[i], r.ItemID)
		assert.Equal(t, wantTypes[i], r.Type())
	}
	assert.Equal(t, "boundary", records[0].Replay.NativeParentID)
	assert.Contains(t, string(records[0].Replay.Native), `"isCompactSummary":true`)
	assert.Equal(t, "retained summary", records[0].Payload.(agent.UserMessage).Content[0].Text.Text)
	assert.NotContains(t, records[0].Meta, "pagination")
	query, ok := records[0].Meta["query"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, 2, query["queries"])
	assert.Equal(t, "full_file_per_call", query["scan"])
	assert.Equal(t, "import_observation", records[0].Meta["timeSource"])
	assert.False(t, records[0].Time.IsZero())
	assert.Equal(t, "answer", records[1].Replay.NativeRecordID)
	assert.Equal(t, "summary", records[1].Replay.NativeParentID)
	assert.Equal(t, "2026-05-01T12:34:56.123Z", records[1].Time.Format(time.RFC3339Nano))
	assert.Contains(t, string(records[1].Replay.Native), `"extra":9007199254740993`)
	assert.Equal(t, map[string]any{"responseId": "response", "blockIndex": 5, "uuid": "answer", "ordinal": 3}, records[2].Meta["claude"])
	call := records[3].Payload.(agent.ToolCallPayload)
	assert.Equal(t, "unknown", call.Status)
	assert.Equal(t, agent.ToolProvider("mcp:store"), call.Provider)
	assert.Equal(t, json.Number("9007199254740993"), call.RawInput.(map[string]any)["n"])
	output := records[4].Payload.(agent.ToolResultPayload)
	assert.Equal(t, call.Provider, output.Provider)
	assert.Equal(t, call.ToolName, output.ToolName)
	assert.Equal(t, "failed", output.Status)
	require.NotNil(t, output.RawOutput)
	require.IsType(t, "", *output.RawOutput)
	assert.Empty(t, *output.RawOutput)
	assert.Equal(t, &agent.ToolOutput{Availability: "provided", Completeness: "truncated", Truncation: &agent.Truncation{}}, output.Output)

	_, err = s.StartOrSteer(t.Context(), claudeTextInput("continue"))
	require.NoError(t, err)
	require.NoError(t, s.Close(t.Context()))
	seen := readOpenPeerObservation(t, f.peer.Observation)
	require.Len(t, seen.UserFrames, 1)
	assert.Contains(t, string(seen.UserFrames[0]), "continue")
	for {
		e, err := stream.Next(t.Context())
		if err != nil {
			break
		}
		assert.NotContains(t, wantItems, e.ItemID)
	}
}

func TestClaudeRetainedEmptyChain(t *testing.T) {
	f := newHistoryFixture(t, `{"type":"system","subtype":"compact_boundary","uuid":"boundary","parentUuid":null,"sessionId":"SID","cwd":"CWD"}`)
	s := f.resume(t)
	result, err := historytest.Read(t.Context(), s, func(context.Context, agent.Event) error {
		return errors.New("unexpected record")
	})
	require.NoError(t, err)
	assert.NotEmpty(t, result.Verification)
}

func TestClaudeRetainedReadOwnership(t *testing.T) {
	f := newHistoryFixture(t, retainedRoot, `{"type":"assistant","uuid":"answer","parentUuid":"root","sessionId":"SID","message":{"role":"assistant","content":"two"}}`)
	for _, mode := range []string{"cancel", "closed"} {
		t.Run(mode, func(t *testing.T) {
			s := f.resume(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			stream, err := s.Events()
			require.NoError(t, err)
			first, err := stream.Next(ctx)
			require.NoError(t, err)
			require.Equal(t, "root:0", first.ItemID)
			if mode == "closed" {
				require.NoError(t, s.Close(ctx))
				_, err := stream.Next(ctx)
				assert.Equal(t, agent.ErrorClosed, agent.CodeOf(err))
				return
			}
			cancel()
			_, err = stream.Next(ctx)
			require.ErrorIs(t, err, context.Canceled)
			_, err = stream.Next(t.Context())
			require.ErrorIs(t, err, context.Canceled)
			assert.Error(t, f.provider.Stop(t.Context()))
		})
	}
}

func TestClaudeRetainedDrift(t *testing.T) {
	for _, mode := range []string{"before read", "between batches", "mtime restored", "file replaced", "control appended"} {
		t.Run(mode, func(t *testing.T) {
			lines := []string{retainedRoot}
			if mode == "between batches" || mode == "mtime restored" {
				lines = retainedMessageChain(101)
			}
			f := newHistoryFixture(t, lines...)
			if mode == "mtime restored" {
				stableTime := time.Unix(1700000000, 0)
				require.NoError(t, os.Chtimes(f.path, stableTime, stableTime))
			}
			s := f.resume(t)
			data, err := os.ReadFile(f.path)
			require.NoError(t, err)
			info, err := os.Stat(f.path)
			require.NoError(t, err)
			// Change content in both batches without changing IDs, size, or line count.
			changed := strings.NewReplacer(`"saved"`, `"drift"`, `"more"`, `"edit"`).Replace(string(data))
			switch mode {
			case "before read":
				require.NoError(t, os.WriteFile(f.path, []byte(changed), 0o600))
			case "file replaced":
				require.NoError(t, os.WriteFile(f.path+".other", data, 0o600))
				require.NoError(t, os.Rename(f.path+".other", f.path))
			case "control appended":
				changed = string(data) + `{"type":"custom-title","customTitle":"new"}` + "\n"
			}
			count := 0
			result, err := historytest.Read(t.Context(), s, func(context.Context, agent.Event) error {
				count++
				if count != 1 {
					return nil
				}
				if err := os.WriteFile(f.path, []byte(changed), 0o600); err != nil {
					return err
				}
				switch mode {
				case "between batches":
					return os.Chtimes(f.path, info.ModTime(), info.ModTime().Add(time.Second))
				case "mtime restored":
					return os.Chtimes(f.path, info.ModTime(), info.ModTime())
				}
				return nil
			})
			require.Error(t, err)
			assert.Empty(t, result.Verification)
			switch mode {
			case "before read", "file replaced":
				assert.Zero(t, count)
			case "between batches":
				assert.Equal(t, 100, count)
			case "mtime restored":
				assert.Equal(t, 101, count)
				assert.ErrorContains(t, err, "changed during delivery")
			default:
				assert.Equal(t, 1, count)
			}
		})
	}
}

func TestClaudeRetainedSourceConflict(t *testing.T) {
	for _, mode := range []string{"cwd", "session", "config"} {
		t.Run(mode, func(t *testing.T) {
			second := `{"type":"user","uuid":"next","parentUuid":"root","sessionId":"SID","cwd":"CWD","message":{"role":"user","content":"next"}}`
			switch mode {
			case "cwd":
				second = strings.Replace(second, `"CWD"`, resumeFrame(t, t.TempDir()), 1)
			case "session":
				second = strings.Replace(second, "SID", "22222222-2222-4222-8222-222222222222", 1)
			}
			f := newHistoryFixture(t, retainedRoot, second)
			if mode == "config" {
				f.options.ProcessEnv["CLAUDE_CONFIG_DIR"] = t.TempDir()
			}
			s, err := f.provider.ResumeWithReplay(t.Context(), f.options)
			require.Error(t, err)
			assert.Nil(t, s)
			assert.NoFileExists(t, f.peer.SessionMark)
		})
	}
}

func TestClaudeRetainedToolOutputPresence(t *testing.T) {
	f := newHistoryFixture(t, retainedRoot,
		`{"type":"assistant","uuid":"calls","parentUuid":"root","sessionId":"SID","message":{"role":"assistant","content":[{"type":"tool_use","id":"absent","name":"Read","input":null},{"type":"tool_use","id":"null","name":"Read","input":{}},{"type":"tool_use","id":"empty","name":"Read","input":{}},{"type":"tool_use","id":"pending","name":"Read","input":{}}]}}`,
		`{"type":"user","uuid":"results","parentUuid":"calls","sessionId":"SID","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"absent"},{"type":"tool_result","tool_use_id":"null","content":null},{"type":"tool_result","tool_use_id":"empty","content":[]}]}}`)
	s := f.resume(t)
	results := map[string]agent.ToolResultPayload{}
	_, err := historytest.Read(t.Context(), s, func(_ context.Context, r agent.Event) error {
		if p, ok := r.Payload.(agent.ToolResultPayload); ok {
			results[p.ToolCallID] = p
		}
		return nil
	})
	require.NoError(t, err)
	require.Len(t, results, 3)
	assert.NotContains(t, results, "pending")
	assert.Nil(t, results["absent"].RawOutput)
	assert.Equal(t, "unavailable", results["absent"].Output.Availability)
	require.NotNil(t, results["null"].RawOutput)
	assert.Nil(t, *results["null"].RawOutput)
	require.NotNil(t, results["empty"].RawOutput)
	assert.Equal(t, []any{}, *results["empty"].RawOutput)
	assert.Equal(t, "provided", results["empty"].Output.Availability)
	assert.Equal(t, "completed", results["empty"].Status)
}

func TestClaudeRetainedInvalidConversation(t *testing.T) {
	for _, tc := range []struct{ name, role, extra, blocks string }{
		{"unsupported", "user", "", `[{"type":"unsupported"}]`},
		{"orphan", "user", "", `[{"type":"tool_result","tool_use_id":"missing","content":""}]`},
		{"duplicate call", "assistant", "", `[{"type":"tool_use","id":"a","name":"Read","input":{}},{"type":"tool_use","id":"a","name":"Read","input":{}}]`},
		{"invalid thinking", "assistant", "", `[{"type":"thinking","thinking":1,"signature":"s"}]`},
		{"wrong role", "user", "", `[{"type":"thinking","thinking":"x"}]`},
		{"string index", "assistant", `"apiBlockIndex":"1",`, `[{"type":"text","text":"x"}]`},
		{"conflicting index", "assistant", `"apiBlockIndex":7,`, `[{"type":"text","text":"x","index":3}]`},
		{"aborted", "assistant", `"aborted":true,`, `[{"type":"text","text":"partial"}]`},
		{"timestamp", "assistant", `"timestamp":"yesterday",`, `[{"type":"text","text":"x"}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			next := fmt.Sprintf(`{"type":%q,"uuid":"next","parentUuid":"root","sessionId":"SID",%s"message":{"role":%q,"id":"response","content":%s}}`, tc.role, tc.extra, tc.role, tc.blocks)
			f := newHistoryFixture(t, retainedRoot, next)
			s := f.resume(t)
			var ids []string
			result, err := historytest.Read(t.Context(), s, func(_ context.Context, r agent.Event) error {
				ids = append(ids, r.ItemID)
				return nil
			})
			require.Error(t, err)
			assert.Empty(t, result.Verification)
			require.NotEmpty(t, ids)
			assert.Equal(t, "root:0", ids[0])
		})
	}
}

func TestClaudeRetainedConsumerBackpressure(t *testing.T) {
	f := newHistoryFixture(t, retainedRoot, `{"type":"assistant","uuid":"next","parentUuid":"root","sessionId":"SID","message":{"role":"assistant","content":"answer"}}`)
	s := f.resume(t)
	entered, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	go func() {
		_, err := historytest.Read(ctx, s, func(ctx context.Context, r agent.Event) error {
			switch r.Replay.NativeRecordID {
			case "root":
				close(entered)
				select {
				case <-release:
				case <-ctx.Done():
					return ctx.Err()
				}
			case "next":
				select {
				case <-release:
				default:
					return errors.New("next record arrived before consumer returned")
				}
			default:
				return errors.New("unexpected record")
			}
			return nil
		})
		done <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// While the first callback is blocked, the attachment already owns the
	// only read. A concurrent claim must fail without invoking its consumer.
	_, err := historytest.Read(ctx, s, func(context.Context, agent.Event) error {
		return errors.New("second consumer invoked")
	})
	require.ErrorContains(t, err, "already been claimed")
	select {
	case err := <-done:
		t.Fatalf("read returned while consumer blocked: %v", err)
	default:
	}
	close(release)
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestClaudeRetainedMessageBound(t *testing.T) {
	f := newHistoryFixture(t, retainedMessageChain(10001)...)
	s, err := f.provider.ResumeWithReplay(t.Context(), f.options)
	require.ErrorContains(t, err, "exceeded its bound")
	assert.Nil(t, s)
	assert.NoFileExists(t, f.peer.SessionMark)
}

func TestClaudeRetainedScanCount(t *testing.T) {
	for _, size := range []int{101, 10000} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			f := newHistoryFixture(t, retainedMessageChain(size)...)
			start := time.Now()
			s := f.resume(t)
			var ids []string
			result, err := historytest.Read(t.Context(), s, func(_ context.Context, r agent.Event) error {
				ids = append(ids, r.Replay.NativeRecordID)
				return nil
			})
			elapsed := time.Since(start)
			require.NoError(t, err)
			require.Len(t, ids, size)
			assert.Equal(t, "root", ids[0])
			for i, id := range ids[1:] {
				require.Equal(t, fmt.Sprintf("row%d", i), id)
			}
			queries, ok := result.Meta["queries"].(int)
			require.True(t, ok)
			coverage, ok := result.Meta["coverage"].(map[string]any)
			require.True(t, ok)
			bytesPerQuery, ok := coverage["bytes"].(int64)
			require.True(t, ok)
			t.Logf("queries=%d bytes/query=%d transcript bytes read including native verification=%d elapsed=%s", queries, bytesPerQuery, 2*int64(queries)*bytesPerQuery, elapsed)
			assert.Equal(t, 3, queries)
		})
	}
}

func retainedMessageChain(size int) []string {
	lines := []string{retainedRoot}
	parent := "root"
	for i := range size - 1 {
		id := fmt.Sprintf("row%d", i)
		lines = append(lines, fmt.Sprintf(`{"type":"user","uuid":%q,"parentUuid":%q,"sessionId":"SID","message":{"role":"user","content":"more"}}`, id, parent))
		parent = id
	}
	return lines
}
