package agentcodex_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentcodex "github.com/zoumo/agent-sdk-go/agent/codex"
)

const (
	readParams      = `{"threadId":"saved","includeTurns":false}`
	turnParams      = `{"threadId":"saved","itemsView":"full","sortDirection":"asc","limit":100}`
	itemParams      = `{"threadId":"saved","sortDirection":"asc","limit":100}`
	boundaryParams  = `{"threadId":"saved","sortDirection":"desc","limit":1,"cursor":"bound"}`
	turnItemsParams = `{"threadId":"saved","turnId":"t","sortDirection":"asc","limit":100}`
	historyTurn     = `{"id":"t","items":[],"itemsView":"full","status":"completed"}`
	savedMessage    = `{"turnId":"t","item":{"id":"reply","type":"agentMessage","text":"saved"}}`
)

type historyPeer struct {
	frames []string
	thread string
}

func (p *historyPeer) rpc(method, params, result string) {
	id := 100 + len(p.frames)
	p.frames = append(p.frames, fmt.Sprintf(`>{"id":%d,"method":%q,"params":%s}`, id, method, params), fmt.Sprintf(`<{"id":%d,"result":%s}`, id, result))
}

func historyPage(next string, entries ...string) string {
	return `{"data":[` + strings.Join(entries, ",") + `],"nextCursor":` + next + `}`
}

func attachedHistoryPeer(mode, cursorField string) *historyPeer {
	thread := strings.Replace(codexThread("saved", ""), `"updatedAt": 2`, `"updatedAt": 1`, 1)
	if mode != "" {
		thread = strings.Replace(thread, `"turns":`, `"historyMode":"`+mode+`","turns":`, 1)
	}
	p := &historyPeer{frames: append([]string(nil), mockCodexInit...), thread: thread}
	p.metadata()
	resume := codexThreadStartResult("saved")
	begin := strings.Index(resume, `"thread":`)
	end := strings.Index(resume, `"approvalPolicy"`)
	resume = resume[:begin] + cursorField + `"thread":` + thread + "," + resume[end:]
	p.rpc("thread/resume", `{"threadId":"saved","cwd":"/synthetic","excludeTurns":true}`, resume)
	p.metadata()
	return p
}

func (p *historyPeer) metadata() {
	p.rpc("thread/read", readParams, `{"thread":`+p.thread+`}`)
}

func (p *historyPeer) open(t *testing.T) (context.Context, agent.Session, agent.HistoryReader) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	p.rpc("thread/unsubscribe", `{"threadId":"saved"}`, `{"status":"unsubscribed"}`)
	provider := newTestProvider(t, prepareCodexPeer(t, p.frames...))
	t.Cleanup(func() { assert.NoError(t, provider.Stop(context.Background())) })
	_, err := provider.Start(ctx)
	require.NoError(t, err)
	var core agent.Core = provider
	replay, ok := core.(agent.ReplayCore)
	require.True(t, ok)
	s, h, err := replay.ResumeWithReplay(ctx, agent.ResumeOptions{SessionID: "saved", OpenOptions: agent.OpenOptions{Cwd: "/synthetic"}})
	require.NoError(t, err)
	closeSessionOnCleanup(t, s)
	require.Equal(t, "saved", s.ID())
	require.Equal(t, s.ID(), h.Source().SessionID)
	return ctx, s, h
}

func TestResumeWithReplayCursorBoundaryAndLiveContinuation(t *testing.T) {
	const call = `{"turnId":"t","completedAtMs":1234,"future":9007199254740993,"item":{"id":"cmd","type":"commandExecution","command":"saved","cwd":"/synthetic","commandActions":[],"aggregatedOutput":"","truncated":true,"exitCode":2,"durationMs":5,"status":"failed"}}`
	p := attachedHistoryPeer("paginated", `"itemsBackwardsCursor":"bound",`)
	p.rpc("thread/items/list", boundaryParams, historyPage("null", call))
	p.rpc("thread/items/list", itemParams, historyPage(`"page-2"`, savedMessage))
	p.rpc("thread/items/list", strings.Replace(itemParams, "}", `,"cursor":"page-2"}`, 1), historyPage("null", call, savedMessage))
	p.metadata()
	p.frames = append(p.frames, `<{"method":"item/agentMessage/delta","params":{"threadId":"saved","turnId":"live","itemId":"new","delta":"live only"}}`)
	p.rpc("turn/start", `{"input":[{"text":"continue","type":"text"}],"threadId":"saved"}`, `{"turn":{"id":"live","items":[],"status":"inProgress"}}`)
	ctx, s, h := p.open(t)
	source := h.Source()
	require.Equal(t, agent.HistoryMainSession, source.Scope)
	var native agentcodex.HistorySource
	require.NoError(t, json.Unmarshal(source.Native, &native))
	require.Equal(t, "/synthetic", native.NativeHome)
	require.Equal(t, "saved", native.Thread.ID)
	stream, err := s.Events()
	require.NoError(t, err)
	var records []agent.HistoryRecord
	result, err := h.Read(ctx, func(_ context.Context, r agent.HistoryRecord) error { records = append(records, r); return nil })
	require.NoError(t, err)
	require.Equal(t, "resume_item_cursor", result.Verification)
	require.Equal(t, "bound", result.Meta["itemsBackwardsCursor"])
	require.Len(t, records, 3)
	assert.Equal(t, agent.EventAgentMessage, records[0].Type())
	assert.Nil(t, records[0].Time)
	for _, r := range records[1:] {
		assert.Equal(t, "cmd", r.NativeRecordID)
		assert.Equal(t, "cmd", r.ItemID)
		assert.Equal(t, "t", r.NativeParentID)
		assert.JSONEq(t, call, string(r.Native))
		assert.Equal(t, time.UnixMilli(1234).UTC(), *r.Time)
		assert.Equal(t, "page-2", r.Meta["pagination"].(map[string]any)["itemCursor"])
	}
	tool := records[1].Payload.(agent.ToolCallPayload)
	output := records[2].Payload.(agent.ToolResultPayload)
	assert.Equal(t, tool.ID, output.ID)
	assert.Equal(t, "failed", tool.Status)
	assert.Equal(t, "failed", output.Status)
	assert.IsType(t, "", *output.RawOutput)
	assert.Empty(t, *output.RawOutput)
	assert.Equal(t, "truncated", output.Output.Completeness)
	assert.EqualValues(t, 2, *output.ExitCode)
	assert.InDelta(t, 5, *output.DurationMs, 0)
	ev, err := stream.Next(ctx)
	require.NoError(t, err)
	assert.Equal(t, "new", ev.ItemID)
	receipt, err := s.StartOrSteer(ctx, textInput("continue"))
	require.NoError(t, err)
	assert.Equal(t, "live", receipt.Submission)
	require.NoError(t, s.Close(ctx))
	_, err = stream.Next(ctx)
	require.ErrorIs(t, err, io.EOF)
}

func TestResumeWithReplayChangedAnchorKeepsUpperBound(t *testing.T) {
	const prefix = `{"turnId":"earlier","item":{"id":"reply","type":"agentMessage","text":"prefix"}}`
	const later = `{"turnId":"t","item":{"id":"later","type":"agentMessage","text":"later"}}`
	const withEvidence = `{"turnId":"t","future":9007199254740992,"item":{"id":"reply","type":"agentMessage","text":"saved"}}`
	for _, tc := range []struct {
		name, anchor, changed string
		withPrefix            bool
	}{
		{"message", savedMessage, strings.Replace(savedMessage, "saved", "changed", 1), false},
		{"native evidence after prefix", withEvidence, strings.Replace(withEvidence, "9007199254740992", "9007199254740993", 1), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := attachedHistoryPeer("paginated", `"itemsBackwardsCursor":"bound",`)
			p.rpc("thread/items/list", boundaryParams, historyPage("null", tc.anchor))
			entries := []string{tc.changed, later}
			if tc.withPrefix {
				entries = append([]string{prefix}, entries...)
			}
			p.rpc("thread/items/list", itemParams, historyPage(`"more"`, entries...))
			ctx, s, h := p.open(t)
			var records []agent.HistoryRecord
			_, err := h.Read(ctx, func(_ context.Context, r agent.HistoryRecord) error {
				records = append(records, r)
				return nil
			})
			require.ErrorContains(t, err, "resume boundary item changed")
			if tc.withPrefix {
				require.Len(t, records, 1)
				assert.JSONEq(t, prefix, string(records[0].Native))
			} else {
				assert.Empty(t, records)
			}
			require.NoError(t, s.Close(ctx))
		})
	}
}

func TestResumeWithReplayReadFailures(t *testing.T) {
	for _, mode := range []string{"unresolved boundary", "missing boundary identity", "boundary not reached", "missing cursor", "repeated cursor", "wrong parent", "read drift", "consumer", "cancel", "closed", "empty", "unknown content"} {
		t.Run(mode, func(t *testing.T) {
			p := attachedHistoryPeer("paginated", `"itemsBackwardsCursor":"bound",`)
			switch mode {
			case "closed", "empty":
				p = attachedHistoryPeer("paginated", `"itemsBackwardsCursor":null,`)
				if mode == "empty" {
					p.metadata()
				}
			case "missing boundary identity":
				p.rpc("thread/items/list", boundaryParams, historyPage("null", strings.Replace(savedMessage, `"id":"reply"`, `"id":""`, 1)))
			case "unresolved boundary":
				p.rpc("thread/items/list", boundaryParams, historyPage("null"))
			case "boundary not reached", "missing cursor", "repeated cursor", "unknown content":
				p.rpc("thread/items/list", boundaryParams, historyPage("null", savedMessage))
				switch mode {
				case "boundary not reached":
					p.rpc("thread/items/list", itemParams, historyPage("null"))
				case "missing cursor":
					p.rpc("thread/items/list", itemParams, `{"data":[]}`)
				case "unknown content":
					p.rpc("thread/items/list", itemParams, historyPage("null", `{"turnId":"t","item":{"id":"future","type":"future","text":"x"}}`))
				case "repeated cursor":
					p.rpc("thread/items/list", itemParams, historyPage(`"repeat"`))
					p.rpc("thread/items/list", strings.Replace(itemParams, "}", `,"cursor":"repeat"}`, 1), historyPage(`"repeat"`))
				}
			case "consumer", "cancel":
				p.rpc("thread/items/list", boundaryParams, historyPage("null", savedMessage))
				p.rpc("thread/items/list", itemParams, historyPage("null", savedMessage))
			case "wrong parent", "read drift":
				p = attachedHistoryPeer("", "")
				p.rpc("thread/turns/list", turnParams, historyPage("null", historyTurn))
				if mode == "wrong parent" {
					p.rpc("thread/items/list", turnItemsParams, historyPage("null", strings.Replace(savedMessage, `"t"`, `"other"`, 1)))
				} else {
					p.rpc("thread/items/list", turnItemsParams, historyPage("null", savedMessage))
					p.rpc("thread/turns/list", turnParams, historyPage("null", historyTurn))
					p.rpc("thread/items/list", turnItemsParams, historyPage("null", strings.Replace(savedMessage, "reply", "changed", 1)))
				}
			}
			ctx, s, h := p.open(t)
			if mode == "closed" {
				require.NoError(t, s.Close(ctx))
			}
			read, cancel := context.WithCancel(ctx)
			defer cancel()
			stop := errors.New("storage failed")
			count := 0
			result, err := h.Read(read, func(_ context.Context, _ agent.HistoryRecord) error {
				count++
				switch mode {
				case "consumer":
					return stop
				case "cancel":
					cancel()
				}
				return nil
			})
			switch mode {
			case "empty":
				require.NoError(t, err)
				assert.Contains(t, result.Meta, "itemsBackwardsCursor")
				assert.Nil(t, result.Meta["itemsBackwardsCursor"])
				assert.Zero(t, count)
			case "consumer":
				assert.Same(t, stop, err)
				assert.Equal(t, 1, count)
			case "cancel":
				assert.ErrorIs(t, err, context.Canceled)
				assert.Equal(t, 1, count)
			case "missing boundary identity":
				assert.ErrorContains(t, err, "resume cursor item has no identity")
				assert.Zero(t, count)
			case "read drift":
				assert.ErrorContains(t, err, "changed")
				assert.Equal(t, 1, count)
			default:
				require.Error(t, err)
				assert.Zero(t, count)
			}
			_, again := h.Read(ctx, nil)
			require.ErrorContains(t, again, "already claimed")
			require.NoError(t, s.Close(ctx))
		})
	}
}

func TestResumeWithReplayMissingCursorAndLegacy(t *testing.T) {
	for _, mode := range []string{"paginated", "legacy"} {
		t.Run(mode, func(t *testing.T) {
			p := attachedHistoryPeer(mode, "")
			want := "ordered_second_read"
			for range 2 {
				if mode == "legacy" {
					want = "ordered_legacy_second_read"
					thread := strings.Replace(p.thread, `"turns": []`, `"turns":[{"id":"t","status":"completed","items":[{"id":"reply","type":"agentMessage","text":"saved"}]}]`, 1)
					p.rpc("thread/read", strings.Replace(readParams, "false", "true", 1), `{"thread":`+thread+`}`)
				} else {
					p.rpc("thread/turns/list", turnParams, historyPage("null", historyTurn))
					p.rpc("thread/items/list", turnItemsParams, historyPage("null", savedMessage))
				}
			}
			p.metadata()
			ctx, _, h := p.open(t)
			var ids []string
			result, err := h.Read(ctx, func(_ context.Context, r agent.HistoryRecord) error { ids = append(ids, r.NativeRecordID); return nil })
			require.NoError(t, err)
			assert.Equal(t, []string{"reply"}, ids)
			assert.Equal(t, want, result.Verification)
		})
	}
}

func TestResumeWithReplayToolEvidenceAndBackpressure(t *testing.T) {
	p := attachedHistoryPeer("", "")
	wrap := func(item string) string { return `{"turnId":"t","item":` + item + `}` }
	command := func(id, output string) string {
		return wrap(`{"type":"commandExecution","id":"` + id + `","command":"saved","cwd":"/synthetic","commandActions":[],"status":"declined"` + output + `}`)
	}
	page := historyPage("null",
		wrap(`{"type":"contextCompaction","id":"compact","extra":true}`),
		wrap(`{"type":"userMessage","id":"msg","content":[{"type":"text","text":"question","text_elements":[]}]}`),
		wrap(`{"type":"reasoning","id":"think","summary":["summary"],"content":["full"]}`),
		command("absent", ""), command("null", `,"aggregatedOutput":null`),
		wrap(`{"type":"mcpToolCall","id":"mcp","tool":"read","server":"files","arguments":{"n":9007199254740993},"status":"completed","error":{"message":"saved error"}}`),
		wrap(`{"type":"dynamicToolCall","id":"dynamic","tool":"find","arguments":null,"status":"inProgress","contentItems":[]}`))
	for range 2 {
		p.rpc("thread/turns/list", turnParams, historyPage("null", historyTurn))
		p.rpc("thread/items/list", turnItemsParams, page)
	}
	p.metadata()
	ctx, _, h := p.open(t)
	entered, release := make(chan struct{}), make(chan struct{})
	type outcome struct {
		result  agent.HistoryResult
		records []agent.HistoryRecord
		err     error
	}
	done := make(chan outcome, 1)
	go func() {
		var records []agent.HistoryRecord
		result, err := h.Read(ctx, func(ctx context.Context, r agent.HistoryRecord) error {
			if len(records) == 0 {
				close(entered)
				select {
				case <-release:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			records = append(records, r)
			return nil
		})
		done <- outcome{result, records, err}
	}()
	select {
	case <-entered:
	case out := <-done:
		t.Fatalf("read ended early: %v", out.err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	_, err := h.Read(ctx, nil)
	require.ErrorContains(t, err, "already claimed")
	select {
	case <-done:
		t.Fatal("read returned while consumer blocked")
	default:
	}
	close(release)
	out := <-done
	require.NoError(t, out.err)
	require.Len(t, out.records, 8)
	assert.Len(t, out.result.Meta["controlRecords"], 1)
	assert.Equal(t, agent.EventUserMessage, out.records[0].Type())
	thought := out.records[1]
	assert.Equal(t, "full", thought.Payload.(agent.AgentThinking).Content[0].Text.Text)
	assert.Equal(t, "content", thought.Meta["reasoningRepresentation"])
	assert.Contains(t, string(thought.Native), `"summary":["summary"]`)
	absent := out.records[2].Payload.(agent.ToolCallPayload)
	assert.Nil(t, absent.RawOutput)
	assert.Equal(t, "declined", absent.Status)
	explicitNull := out.records[3].Payload.(agent.ToolCallPayload)
	require.NotNil(t, explicitNull.RawOutput)
	assert.Nil(t, *explicitNull.RawOutput)
	mcp := out.records[4].Payload.(agent.ToolCallPayload)
	assert.Equal(t, agent.ToolProvider("mcp:files"), mcp.Provider)
	assert.Equal(t, json.Number("9007199254740993"), mcp.RawInput.(map[string]any)["n"])
	assert.Equal(t, "failed", out.records[5].Payload.(agent.ToolResultPayload).Status)
	dynamic := out.records[7].Payload.(agent.ToolResultPayload)
	assert.Equal(t, agent.ToolProviderDynamic, dynamic.Provider)
	assert.Equal(t, "in_progress", dynamic.Status)
	assert.Equal(t, []any{}, *dynamic.RawOutput)
}

func TestResumeWithReplayRejectsChangedSourceAndReleasesAttachment(t *testing.T) {
	p := attachedHistoryPeer("", "")
	p.frames[len(p.frames)-1] = strings.Replace(p.frames[len(p.frames)-1], `"sessionId": "synthetic"`, `"sessionId": "changed"`, 1)
	p.rpc("thread/unsubscribe", `{"threadId":"saved"}`, `{"status":"unsubscribed"}`)
	core := newTestProvider(t, prepareCodexPeer(t, p.frames...))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, err := core.Start(ctx)
	require.NoError(t, err)
	s, h, err := core.ResumeWithReplay(ctx, agent.ResumeOptions{SessionID: "saved", OpenOptions: agent.OpenOptions{Cwd: "/synthetic"}})
	require.ErrorContains(t, err, "changed")
	assert.Nil(t, s)
	assert.Nil(t, h)
	require.NoError(t, core.Stop(ctx))
}
