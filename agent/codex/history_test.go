package agentcodex_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentcodex "github.com/zoumo/agent-sdk-go/agent/codex"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/historytest"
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
	p.resume(cursorField)
	return p
}

func (p *historyPeer) resume(cursorField string) {
	resume := codexThreadStartResult("saved")
	begin := strings.Index(resume, `"thread":`)
	end := strings.Index(resume, `"approvalPolicy"`)
	resume = resume[:begin] + cursorField + `"thread":` + p.thread + "," + resume[end:]
	p.rpc("thread/resume", `{"threadId":"saved","cwd":"/synthetic","excludeTurns":true}`, resume)
	p.metadata()
}

func (p *historyPeer) metadata() {
	p.rpc("thread/read", readParams, `{"thread":`+p.thread+`}`)
}

func (p *historyPeer) open(t *testing.T) (context.Context, agent.ReplaySession) {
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
	s, err := replay.ResumeWithReplay(ctx, agent.ResumeOptions{SessionID: "saved", OpenOptions: agent.OpenOptions{Cwd: "/synthetic"}})
	require.NoError(t, err)
	closeSessionOnCleanup(t, s)
	require.Equal(t, "saved", s.ID())
	require.Equal(t, s.ID(), s.ReplaySource().SessionID)
	return ctx, s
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
	ctx, s := p.open(t)
	require.Implements(t, (*agent.ConfigController)(nil), s)
	require.Implements(t, (*agent.Injector)(nil), s)
	require.Implements(t, (*agent.Archiver)(nil), s)
	source := s.ReplaySource()
	require.Equal(t, agent.HistoryMainSession, source.Scope)
	var native agentcodex.HistorySource
	require.NoError(t, json.Unmarshal(source.Native, &native))
	require.Equal(t, "/synthetic", native.NativeHome)
	require.Equal(t, "saved", native.Thread.ID)
	stream, err := s.Events()
	require.NoError(t, err)
	var records []agent.Event
	result, err := historytest.Drain(ctx, stream, func(_ context.Context, r agent.Event) error { records = append(records, r); return nil })
	require.NoError(t, err)
	require.Equal(t, "resume_item_cursor", result.Verification)
	require.Equal(t, "bound", result.Meta["itemsBackwardsCursor"])
	require.Len(t, records, 3)
	assert.Equal(t, agent.EventAgentMessage, records[0].Type())
	assert.Equal(t, "import_observation", records[0].Meta["timeSource"])
	assert.False(t, records[0].Time.IsZero())
	for _, r := range records[1:] {
		assert.Equal(t, "cmd", r.Replay.NativeRecordID)
		assert.Equal(t, "cmd", r.Meta["codex"].(map[string]any)["itemId"].(string))
		assert.Equal(t, "t", r.Replay.NativeParentID)
		assert.JSONEq(t, call, string(r.Replay.Native))
		assert.Equal(t, time.UnixMilli(1234).UTC(), r.Time)
		assert.Equal(t, "page-2", r.Meta["pagination"].(map[string]any)["itemCursor"])
	}
	assert.Equal(t, records[1].ItemID, records[2].ItemID)
	tool := records[1].Payload.(agent.ToolCallPayload)
	output := records[2].Payload.(agent.ToolResultPayload)
	assert.Equal(t, tool.ToolCallID, output.ToolCallID)
	assert.Equal(t, "failed", tool.Status)
	assert.Equal(t, "failed", output.Status)
	assert.IsType(t, "", *output.RawOutput)
	assert.Empty(t, *output.RawOutput)
	assert.Equal(t, "truncated", output.Output.Completeness)
	assert.EqualValues(t, 2, *output.ExitCode)
	assert.InDelta(t, 5, *output.DurationMs, 0)
	ev, err := stream.Next(ctx)
	require.NoError(t, err)
	assert.Equal(t, "new", ev.Meta["codex"].(map[string]any)["itemId"].(string))
	receipt, err := s.StartOrSteer(ctx, textInput("continue"))
	require.NoError(t, err)
	assert.Equal(t, "live", receipt.Submission)
	require.NoError(t, s.Close(ctx))
	_, err = stream.Next(ctx)
	require.ErrorIs(t, err, io.EOF)
}

func TestResumeWithReplayLoadsDaybreakEnrollment(t *testing.T) {
	for _, enrollment := range []struct {
		name, wire string
		value      bool
	}{
		{"not enrolled", "false", false},
		{"enrolled", "true", true},
	} {
		t.Run(enrollment.name, func(t *testing.T) {
			p := attachedHistoryPeer("paginated", `"itemsBackwardsCursor":null,`)
			cold := strings.Replace(p.thread, `"idle"`, `"notLoaded"`, 1)
			cold = strings.Replace(cold, `"turns":`, `"daybreakProgramPropagationEnrolled":null,"turns":`, 1)
			p.frames[len(p.frames)-5] = strings.Replace(p.frames[len(p.frames)-5], p.thread, cold, 1)
			loaded := strings.Replace(p.thread, `"turns":`, `"daybreakProgramPropagationEnrolled":`+enrollment.wire+`,"turns":`, 1)
			p.frames[len(p.frames)-3] = strings.Replace(p.frames[len(p.frames)-3], p.thread, loaded, 1)
			p.frames[len(p.frames)-1] = strings.Replace(p.frames[len(p.frames)-1], p.thread, loaded, 1)
			p.thread = loaded
			p.metadata()

			ctx, s := p.open(t)
			var source agentcodex.HistorySource
			require.NoError(t, json.Unmarshal(s.ReplaySource().Native, &source))
			value, present := source.Thread.DaybreakProgramPropagationEnrolled.Get()
			require.True(t, present)
			require.Equal(t, enrollment.value, value)
			_, err := historytest.Read(ctx, s, func(context.Context, agent.Event) error { return nil })
			require.NoError(t, err)
			require.NoError(t, s.Close(ctx))
		})
	}
}

func TestResumeWithReplayChangedAnchorKeepsUpperBound(t *testing.T) {
	const prefix = `{"turnId":"earlier","item":{"id":"reply","type":"agentMessage","text":"prefix"}}`
	const later = `{"turnId":"t","item":{"id":"later","type":"agentMessage","text":"later"}}`
	const withEvidence = `{"turnId":"t","future":9007199254740992,"item":{"id":"reply","type":"agentMessage","text":"saved"}}`
	const withScore = `{"turnId":"t","item":{"id":"reply","type":"agentMessage","text":"saved","moderation":{"moderated":false,"promptWellbeingResults":[{"inputItemId":"input","labels":["label"],"scores":{"label":1.0}}]}}}`
	for _, tc := range []struct {
		name, anchor, changed string
		withPrefix            bool
	}{
		{"message", savedMessage, strings.Replace(savedMessage, "saved", "changed", 1), false},
		{"score literal", withScore, strings.Replace(withScore, "1.0", "1", 1), false},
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
			ctx, s := p.open(t)
			var records []agent.Event
			_, err := historytest.Read(ctx, s, func(_ context.Context, r agent.Event) error {
				records = append(records, r)
				return nil
			})
			require.ErrorContains(t, err, "resume boundary item changed")
			if tc.withPrefix {
				require.Len(t, records, 1)
				assert.JSONEq(t, prefix, string(records[0].Replay.Native))
			} else {
				assert.Empty(t, records)
			}
			require.NoError(t, s.Close(ctx))
		})
	}
}

func TestResumeWithReplayReadFailures(t *testing.T) {
	for _, mode := range []string{"unresolved boundary", "missing boundary identity", "boundary not reached", "missing cursor", "repeated cursor", "wrong parent", "read drift", "cancel", "closed", "empty", "unknown content"} {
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
			case "cancel":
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
			ctx, s := p.open(t)
			if mode == "closed" {
				require.NoError(t, s.Close(ctx))
				_, err := s.Events()
				require.Equal(t, agent.ErrorClosed, agent.CodeOf(err))
				return
			}
			stream, err := s.Events()
			require.NoError(t, err)
			read, cancel := context.WithCancel(ctx)
			defer cancel()
			count := 0
			result, err := historytest.Drain(read, stream, func(context.Context, agent.Event) error {
				count++
				if mode == "cancel" {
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
			if err != nil {
				_, again := stream.Next(ctx)
				require.Equal(t, err, again)
			}
			_, again := s.Events()
			require.ErrorContains(t, again, "already been claimed")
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
					thread := strings.Replace(p.thread, `"turns": []`, `"turns":[{"id":"t","clientTurnId":"client","status":"completed","items":[{"id":"reply","type":"agentMessage","text":"saved"}]}]`, 1)
					p.rpc("thread/read", strings.Replace(readParams, "false", "true", 1), `{"thread":`+thread+`}`)
				} else {
					turn := strings.Replace(historyTurn, `"id":"t"`, `"id":"t","clientTurnId":"client","metadata":{"data":[],"nextCursor":null}`, 1)
					p.rpc("thread/turns/list", turnParams, historyPage("null", turn))
					p.rpc("thread/items/list", turnItemsParams, historyPage("null", savedMessage))
				}
			}
			p.metadata()
			ctx, s := p.open(t)
			var ids []string
			result, err := historytest.Read(ctx, s, func(_ context.Context, record agent.Event) error {
				assert.Equal(t, "t", record.Replay.NativeParentID)
				ids = append(ids, record.Replay.NativeRecordID)
				return nil
			})
			require.NoError(t, err)
			assert.Equal(t, []string{"reply"}, ids)
			assert.Equal(t, want, result.Verification)
		})
	}
}

func TestResumeWithReplayTurnPageDrift(t *testing.T) {
	const turn = `{"id":"t","clientTurnId":"client","items":[],"itemsView":"full","status":"completed","metadata":{"data":[
		{"turnId":"t","firstSeenOrdinal":1,"record":{"type":"steerInlineImage","contentIndex":0,"future":9007199254740993}}
	],"nextCursor":null}}`
	for _, change := range []struct{ name, original, changed string }{
		{"client ID", `"client"`, `"another"`},
		{"metadata", `"contentIndex":0`, `"contentIndex":1`},
		{"unknown member", `9007199254740993`, `9007199254740992`},
	} {
		t.Run(change.name, func(t *testing.T) {
			peer := attachedHistoryPeer("paginated", "")
			for _, entry := range []string{turn, strings.Replace(turn, change.original, change.changed, 1)} {
				peer.rpc("thread/turns/list", turnParams, historyPage("null", entry))
				peer.rpc("thread/items/list", turnItemsParams, historyPage("null", savedMessage))
			}
			ctx, session := peer.open(t)
			var ids []string
			_, err := historytest.Read(ctx, session, func(_ context.Context, record agent.Event) error {
				ids = append(ids, record.Replay.NativeRecordID)
				return nil
			})
			require.ErrorContains(t, err, "ordered Codex history changed")
			assert.Equal(t, []string{"reply"}, ids)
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
		wrap(`{"type":"mcpToolCall","id":"mcp","tool":"","server":"files","arguments":{"n":9007199254740993},"status":"completed","error":{"message":"saved error"}}`),
		wrap(`{"type":"dynamicToolCall","id":"dynamic","tool":"","arguments":{"n":9007199254740993},"status":"inProgress","contentItems":[]}`),
		wrap(`{"type":"mcpToolCall","id":"mcp-both","tool":"read","server":"files","arguments":{},"status":"failed","result":{"content":[],"partial":true},"error":{"message":"saved error"},"truncated":true}`),
		wrap(`{"type":"reasoning","id":"think-empty","summary":[],"content":[]}`))
	for range 2 {
		p.rpc("thread/turns/list", turnParams, historyPage("null", historyTurn))
		p.rpc("thread/items/list", turnItemsParams, page)
	}
	p.metadata()
	ctx, s := p.open(t)
	entered, release := make(chan struct{}), make(chan struct{})
	type outcome struct {
		result  agent.ReplayCompletedPayload
		records []agent.Event
		err     error
	}
	done := make(chan outcome, 1)
	go func() {
		var records []agent.Event
		result, err := historytest.Read(ctx, s, func(ctx context.Context, r agent.Event) error {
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
	_, err := historytest.Read(ctx, s, nil)
	require.ErrorContains(t, err, "already been claimed")
	select {
	case <-done:
		t.Fatal("read returned while consumer blocked")
	default:
	}
	close(release)
	out := <-done
	require.NoError(t, out.err)
	require.Len(t, out.records, 11)
	assert.Len(t, out.result.Meta["controlRecords"], 1)
	assert.Equal(t, agent.EventUserMessage, out.records[0].Type())
	thought := out.records[1]
	assert.Equal(t, "summary", thought.Payload.(agent.AgentThinking).Content[0].Text.Text)
	assert.Equal(t, "summary", thought.Meta["reasoningRepresentation"])
	assert.Contains(t, string(thought.Replay.Native), `"summary":["summary"]`)
	assert.Contains(t, string(thought.Replay.Native), `"content":["full"]`)
	absent := out.records[2].Payload.(agent.ToolCallPayload)
	assert.Nil(t, absent.RawOutput)
	assert.Equal(t, "declined", absent.Status)
	explicitNull := out.records[3].Payload.(agent.ToolCallPayload)
	require.NotNil(t, explicitNull.RawOutput)
	assert.Nil(t, *explicitNull.RawOutput)
	mcp := out.records[4].Payload.(agent.ToolCallPayload)
	assert.Equal(t, agent.ToolProvider("mcp:files"), mcp.Provider)
	assert.Equal(t, json.Number("9007199254740993"), mcp.RawInput.(map[string]any)["n"])
	mcpResult := out.records[5].Payload.(agent.ToolResultPayload)
	assert.Equal(t, "mcpToolCall", mcp.ToolName)
	assert.Equal(t, mcp.ToolName, mcpResult.ToolName)
	assert.Equal(t, "completed", mcp.Status)
	assert.Equal(t, mcp.Status, mcpResult.Status)
	assert.Equal(t, mcp.ToolCallID, mcpResult.ToolCallID)
	assert.Equal(t, out.records[4].ItemID, out.records[5].ItemID)
	require.NotNil(t, mcpResult.RawOutput)
	assert.Equal(t, map[string]any{"message": "saved error"}, *mcpResult.RawOutput)
	assert.Equal(t, mcp.RawOutput, mcpResult.RawOutput)
	assert.Contains(t, string(out.records[5].Replay.Native), `"tool":""`)
	assert.Contains(t, string(out.records[5].Replay.Native), `"status":"completed"`)
	assert.Contains(t, string(out.records[5].Replay.Native), `"error":{"message":"saved error"}`)
	dynamicCall := out.records[6].Payload.(agent.ToolCallPayload)
	dynamic := out.records[7].Payload.(agent.ToolResultPayload)
	assert.Equal(t, "dynamicToolCall", dynamicCall.ToolName)
	assert.Equal(t, dynamicCall.ToolName, dynamic.ToolName)
	assert.Equal(t, dynamicCall.ToolCallID, dynamic.ToolCallID)
	assert.Equal(t, out.records[6].ItemID, out.records[7].ItemID)
	assert.Equal(t, json.Number("9007199254740993"), dynamicCall.RawInput.(map[string]any)["n"])
	assert.Equal(t, agent.ToolProviderDynamic, dynamic.Provider)
	assert.Equal(t, "in_progress", dynamic.Status)
	assert.Equal(t, []any{}, *dynamic.RawOutput)
	assert.Contains(t, string(out.records[7].Replay.Native), `"tool":""`)
	assert.Contains(t, string(out.records[7].Replay.Native), `"n":9007199254740993`)
	mcpBoth := out.records[9].Payload.(agent.ToolResultPayload)
	assert.Equal(t, "failed", mcpBoth.Status)
	require.NotNil(t, mcpBoth.RawOutput)
	assert.Equal(t, map[string]any{"message": "saved error"}, *mcpBoth.RawOutput)
	assert.Equal(t, &agent.ToolOutput{Availability: "provided", Completeness: "truncated"}, mcpBoth.Output)
	assert.Contains(t, string(out.records[9].Replay.Native), `"partial":true`)
	emptyThought := out.records[10]
	assert.Equal(t, agent.AgentThinking{MessageID: "think-empty", Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: ""}}}}, emptyThought.Payload)
	assert.Equal(t, "content", emptyThought.Meta["reasoningRepresentation"])
}

func TestResumeWithReplayRejectsChangedSourceAndReleasesAttachment(t *testing.T) {
	for _, difference := range []struct {
		name, original, changed string
	}{
		{"identity", `"sessionId": "synthetic"`, `"sessionId": "changed"`},
		{"unknown metadata", `"turns":`, `"futureMetadata":{"generation":9007199254740993},"turns":`},
	} {
		t.Run(difference.name, func(t *testing.T) {
			p := attachedHistoryPeer("", "")
			lastRead := len(p.frames) - 1
			p.frames[lastRead] = strings.Replace(p.frames[lastRead], difference.original, difference.changed, 1)
			p.rpc("thread/unsubscribe", `{"threadId":"saved"}`, `{"status":"unsubscribed"}`)
			core := newTestProvider(t, prepareCodexPeer(t, p.frames...))
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			_, err := core.Start(ctx)
			require.NoError(t, err)
			s, err := core.ResumeWithReplay(ctx, agent.ResumeOptions{SessionID: "saved", OpenOptions: agent.OpenOptions{Cwd: "/synthetic"}})
			require.ErrorContains(t, err, "changed")
			var failure *agent.OpenFailure
			require.ErrorAs(t, err, &failure)
			assert.True(t, failure.Released)
			assert.Nil(t, s)
			require.NoError(t, core.Stop(ctx))
		})
	}
}
