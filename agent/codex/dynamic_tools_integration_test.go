package agentcodex_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentcodex "github.com/zoumo/agent-sdk-go/agent/codex"
	codextypes "github.com/zoumo/agent-sdk-go/client/codex/types"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/historytest"
)

const dynamicRegistration = `{"cwd":"/synthetic","dynamicTools":[{"type":"namespace","name":"sdk_dynamic","description":"Application-hosted tools","tools":[{"type":"function","name":"lookup","description":"Look up a number","inputSchema":{"type":"object","properties":{"n":{"type":"integer"}}}}]}]}`

func TestCodexDynamicToolsOpenAndLiveTurn(t *testing.T) {
	const thread, turn = "dynamic-thread", "live-turn"
	p := dynamicToolPeer()
	p.rpc("thread/start", dynamicRegistration, codexThreadStartResult(thread))
	p.dynamicTurn(thread, turn)
	p.sendToolCall(`"panicking-request"`, thread, turn, "lookup", `{"n":-1}`)
	p.expectToolResult(`"panicking-request"`, "Tool execution failed.", false)
	p.frames = append(p.frames, `<{"method":"item/started","params":{"threadId":"dynamic-thread","turnId":"live-turn","startedAtMs":1700000200500,"item":{"type":"dynamicToolCall","id":"call-tool","arguments":{"n":9007199254740993},"namespace":"sdk_dynamic","status":"inProgress","tool":"lookup"}}}`)
	p.sendToolCall(`"live-request"`, thread, turn, "lookup", `{"n":9007199254740993}`)
	p.expectToolResult(`"live-request"`, "found", true)
	p.frames = append(p.frames,
		`<{"method":"serverRequest/resolved","params":{"threadId":"dynamic-thread","requestId":"live-request"}}`,
		`<{"method":"item/completed","params":{"threadId":"dynamic-thread","turnId":"live-turn","completedAtMs":1700000200510,"item":{"type":"dynamicToolCall","id":"call-tool","arguments":{"n":9007199254740993},"namespace":"sdk_dynamic","contentItems":[{"type":"inputText","text":"found"}],"durationMs":11,"status":"completed","success":true,"tool":"lookup"}}}`,
	)
	completed := p.frames[len(p.frames)-1]
	p.frames = append(p.frames, completed, strings.Replace(completed, `"found"`, `"corrected"`, 1))
	p.sendToolCall("1", thread, turn, "lookup", `{"n":1}`)
	p.expectToolResult("1", "lookup denied", false)
	p.sendToolCall("2", thread, turn, "lookup", `{"n":2}`)
	p.expectToolResult("2", "Tool execution failed.", false)
	p.sendToolCall("3", thread, turn, "missing", "{}")
	p.expectToolResult("3", "Tool is unavailable in this session.", false)
	p.sendToolCall("4", thread, turn, "lookup", "[]")
	p.expectToolResult("4", "Tool arguments must be a JSON object.", false)
	p.frames = append(p.frames,
		// The same method without a native request ID is a notification.
		`<{"method":"item/tool/call","params":{"threadId":"dynamic-thread","turnId":"live-turn","callId":"notify","namespace":"sdk_dynamic","tool":"lookup","arguments":{}}}`,
		`<{"method":"item/agentMessage/delta","params":{"threadId":"dynamic-thread","turnId":"live-turn","itemId":"after","delta":"after tool result"}}`,
		`<{"method":"turn/completed","params":{"threadId":"dynamic-thread","turn":{"id":"live-turn","items":[],"status":"completed"}}}`,
	)
	p.detach(thread)
	ctx, provider := p.startDynamic(t, testStreamWrappers{})
	var calls atomic.Int32
	executed := make(chan struct{})
	options := codexDynamicToolOptions(func(_ context.Context, args json.RawMessage) (string, error) {
		calls.Add(1)
		switch string(args) {
		case `{"n":-1}`:
			panic("private handler panic")
		case `{"n":9007199254740993}`:
			close(executed)
			return "found", nil
		case `{"n":1}`:
			return "lookup denied", errors.New("private cause")
		case `{"n":2}`:
			return "", errors.New("private cause")
		default:
			return "", errors.New("unexpected input")
		}
	})
	session, err := provider.Open(ctx, options)
	require.NoError(t, err)
	closeSessionOnCleanup(t, session)
	require.True(t, session.Capabilities().Supports(agent.CapabilityToolDynamicTools))
	options.DynamicTools[0].Name = "new-name"
	options.DynamicTools[0].Handler = nil
	options.DynamicTools[0].InputSchema[0] = '['

	receipt, err := session.StartOrSteer(ctx, textInput("lookup"))
	require.NoError(t, err)
	require.Equal(t, turn, receipt.Submission)
	waitForToolSignal(t, ctx, executed)
	stream, err := session.Events()
	require.NoError(t, err)
	call := nextCodexDynamicEvent(t, ctx, stream, agent.EventAgentToolCall)
	result := nextCodexDynamicEvent(t, ctx, stream, agent.EventAgentToolResult)
	assert.Equal(t, call.ItemID, result.ItemID)
	assert.Equal(t, call.Payload.(agent.ToolCallPayload).ToolCallID, result.Payload.(agent.ToolResultPayload).ToolCallID)
	duplicate := nextCodexDynamicEvent(t, ctx, stream, agent.EventAgentToolResult)
	update := nextCodexDynamicEvent(t, ctx, stream, agent.EventAgentToolResult)
	assert.Equal(t, result.Payload, duplicate.Payload)
	assert.NotEqual(t, result.EventID, duplicate.EventID)
	assert.Equal(t, result.ItemID, update.ItemID)
	assert.NotEqual(t, result.Payload, update.Payload)
	message := nextCodexDynamicEvent(t, ctx, stream, agent.EventAgentMessageChunk)
	assert.Equal(t, "after", message.Meta["codex"].(map[string]any)["itemId"].(string))
	assert.Equal(t, []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "after tool result"}}}, message.Payload.(agent.MessageChunk).Content)
	waitForCodexCompletedTurn(t, ctx, stream)
	require.NoError(t, session.Close(ctx))
	assert.EqualValues(t, 4, calls.Load())
}

func TestCodexDynamicToolsResumeRebindsNativeDefinitions(t *testing.T) {
	const thread, turn = "saved", "resumed-turn"
	p := dynamicToolPeer()
	saved := strings.Replace(codexThreadResumeResult(thread), `{"type": "agentMessage", "id": "saved-item", "text": "saved history"}`,
		`{"type":"dynamicToolCall","id":"saved-item","namespace":"sdk_dynamic","tool":"lookup","arguments":{},"status":"completed","contentItems":[{"type":"inputText","text":"saved result"}],"success":true}`, 1)
	p.rpc("thread/resume", dynamicResumeParams, saved)
	p.dynamicTurn(thread, turn)
	p.sendToolCall("1", thread, turn, "lookup", "{}")
	p.expectToolResult("1", "cold binding", true)
	p.sendToolContinuation(thread, turn)
	p.detach(thread)

	// A loaded thread can begin delivering requests during re-attachment.
	p.rpc("thread/resume", dynamicResumeParams, saved)
	resumeResponse := p.frames[len(p.frames)-1]
	p.frames = p.frames[:len(p.frames)-1]
	p.sendToolCall("2", thread, "already-active", "lookup", "{}")
	p.frames = append(p.frames, resumeResponse)
	p.expectToolResult("2", "rebound", true)
	p.sendToolContinuation(thread, "already-active")
	p.detach(thread)

	p.rpc("thread/resume", dynamicResumeParams, saved)
	p.sendToolCall("3", thread, turn, "lookup", "{}")
	p.expectToolResult("3", "Tool is unavailable in this session.", false)
	p.sendToolContinuation(thread, turn)
	p.detach(thread)

	ctx, provider := p.startDynamic(t, testStreamWrappers{})
	for index, output := range []string{"cold binding", "rebound", ""} {
		bound := make(chan struct{})
		opts := agent.OpenOptions{Cwd: "/synthetic"}
		if output != "" {
			opts = codexDynamicToolOptions(func(_ context.Context, args json.RawMessage) (string, error) {
				assert.JSONEq(t, "{}", string(args))
				close(bound)
				return output, nil
			})
		}
		session, err := provider.Resume(ctx, agent.ResumeOptions{SessionID: thread, OpenOptions: opts})
		require.NoError(t, err)
		closeSessionOnCleanup(t, session)
		assert.True(t, session.Capabilities().Supports(agent.CapabilityToolDynamicTools))
		if index == 0 {
			_, err = session.StartOrSteer(ctx, textInput("lookup"))
			require.NoError(t, err)
		}
		stream, err := session.Events()
		require.NoError(t, err)
		assert.Equal(t, "continued", nextCodexDynamicEvent(t, ctx, stream, agent.EventAgentMessageChunk).Meta["codex"].(map[string]any)["itemId"].(string))
		if output != "" {
			waitForToolSignal(t, ctx, bound)
		}
		require.NoError(t, session.Close(ctx))
	}
}

func TestCodexDynamicToolsResumeWithReplayOnlyExecutesLiveRequest(t *testing.T) {
	const savedTool = `{"turnId":"t","item":{"type":"dynamicToolCall","id":"old-call","namespace":"sdk_dynamic","tool":"lookup","arguments":{},"status":"completed","contentItems":[{"type":"inputText","text":"saved"}],"success":true}}`
	p := attachedHistoryPeer("paginated", `"itemsBackwardsCursor":"bound",`)
	p.rpc("thread/items/list", boundaryParams, historyPage("null", savedTool))
	p.rpc("thread/items/list", itemParams, historyPage("null", savedTool))
	p.metadata()
	p.dynamicTurn("saved", "live")
	p.sendToolCall("1", "saved", "live", "lookup", "{}")
	p.expectToolResult("1", "live", true)
	p.frames = append(p.frames, `<{"method":"turn/completed","params":{"threadId":"saved","turn":{"id":"live","items":[],"status":"completed"}}}`)
	p.detach("saved")
	ctx, provider := p.startDynamic(t, testStreamWrappers{})
	var calls atomic.Int32
	options := codexDynamicToolOptions(func(context.Context, json.RawMessage) (string, error) {
		calls.Add(1)
		return "live", nil
	})
	session, err := provider.ResumeWithReplay(ctx, agent.ResumeOptions{SessionID: "saved", OpenOptions: options})
	require.NoError(t, err)
	closeSessionOnCleanup(t, session)
	stream, err := session.Events()
	require.NoError(t, err)
	var records []agent.Event
	_, err = historytest.Drain(ctx, stream, func(_ context.Context, event agent.Event) error {
		records = append(records, event)
		return nil
	})
	require.NoError(t, err)
	require.Len(t, records, 2)
	assert.Equal(t, agent.EventAgentToolCall, records[0].Type())
	assert.Equal(t, agent.EventAgentToolResult, records[1].Type())
	assert.Equal(t, records[0].ItemID, records[1].ItemID)
	assert.NotEqual(t, records[0].EventID, records[1].EventID)
	assert.Equal(t, "old-call", records[1].Payload.(agent.ToolResultPayload).ToolCallID)
	assert.Zero(t, calls.Load())

	_, err = session.StartOrSteer(ctx, textInput("lookup"))
	require.NoError(t, err)
	waitForCodexCompletedTurn(t, ctx, stream)
	require.NoError(t, session.Close(ctx))
	assert.EqualValues(t, 1, calls.Load())
}

const dynamicResumeParams = `{"threadId":"saved","cwd":"/synthetic","excludeTurns":true}`

func codexDynamicToolOptions(handler func(context.Context, json.RawMessage) (string, error)) agent.OpenOptions {
	return agent.OpenOptions{Cwd: "/synthetic", DynamicTools: []agent.DynamicTool{{
		Name:        "lookup",
		Description: "Look up a number",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"n":{"type":"integer"}}}`),
		Handler:     handler,
	}}}
}

func dynamicToolPeer() *historyPeer {
	return &historyPeer{frames: append([]string(nil), mockCodexInit...)}
}

func (p *historyPeer) dynamicTurn(thread, turn string) {
	p.rpc("turn/start", fmt.Sprintf(`{"threadId":%q,"input":[{"type":"text","text":"lookup"}]}`, thread),
		fmt.Sprintf(`{"turn":{"id":%q,"items":[],"status":"inProgress"}}`, turn))
	p.frames = append(p.frames, fmt.Sprintf(`<{"method":"turn/started","params":{"threadId":%q,"turn":{"id":%q,"items":[],"status":"inProgress"}}}`, thread, turn))
}

func (p *historyPeer) sendToolCall(id, thread, turn, tool, arguments string) {
	p.frames = append(p.frames, fmt.Sprintf(`<{"id":%s,"method":"item/tool/call","params":{"threadId":%q,"turnId":%q,"callId":"call-tool","namespace":"sdk_dynamic","tool":%q,"arguments":%s}}`, id, thread, turn, tool, arguments))
}

func (p *historyPeer) expectToolResult(id, text string, success bool) {
	p.frames = append(p.frames, fmt.Sprintf(`>{"id":%s,"result":{"contentItems":[{"type":"inputText","text":%q}],"success":%t}}`, id, text, success))
}

func (p *historyPeer) sendToolContinuation(thread, turn string) {
	p.frames = append(p.frames, fmt.Sprintf(`<{"method":"item/agentMessage/delta","params":{"threadId":%q,"turnId":%q,"itemId":"continued","delta":"continued"}}`, thread, turn))
}

func (p *historyPeer) detach(thread string) {
	p.rpc("thread/unsubscribe", fmt.Sprintf(`{"threadId":%q}`, thread), `{"status":"unsubscribed"}`)
}

func (p *historyPeer) startDynamic(t *testing.T, wrappers testStreamWrappers) (context.Context, *agentcodex.Core) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	init := codextypes.InitializeParams{ClientInfo: codextypes.ClientInfo{Name: "agent-codex-test", Version: "1"}}
	provider := newTestProviderWithWrappers(t, prepareCodexPeer(t, p.frames...), init, wrappers)
	t.Cleanup(func() { assert.NoError(t, provider.Stop(context.Background())) })
	capabilities, err := provider.Start(ctx)
	require.NoError(t, err)
	assert.True(t, capabilities.Supports(agent.CapabilityToolDynamicTools))
	return ctx, provider
}

func nextCodexDynamicEvent(t *testing.T, ctx context.Context, stream agent.EventStream, eventType agent.EventType) agent.Event {
	t.Helper()
	for {
		event, err := stream.Next(ctx)
		require.NoError(t, err)
		if event.Type() == eventType {
			return event
		}
	}
}

func waitForToolSignal(t *testing.T, ctx context.Context, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func waitForCodexCompletedTurn(t *testing.T, ctx context.Context, stream agent.EventStream) {
	t.Helper()
	for {
		event := nextCodexDynamicEvent(t, ctx, stream, agent.EventSessionStateUpdate)
		if event.Payload.(agent.StateUpdatePayload).StopReason == "completed" {
			return
		}
	}
}

func TestCodexDynamicToolsCancelAndIsolateThreadsOnSharedConnection(t *testing.T) {
	const leftThread, rightThread, leftTurn, rightTurn = "left", "right", "left-turn", "right-turn"
	p := dynamicToolPeer()
	p.rpc("thread/start", dynamicRegistration, codexThreadStartResult(leftThread))
	p.rpc("thread/start", dynamicRegistration, codexThreadStartResult(rightThread))
	p.dynamicTurn(leftThread, leftTurn)
	p.sendToolCall("1", leftThread, leftTurn, "lookup", `{"mode":"cancel"}`)
	p.sendToolCall("2", "foreign", leftTurn, "lookup", "{}")
	p.frames = append(p.frames, `<{"method":"serverRequest/resolved","params":{"threadId":"foreign","requestId":2}}`)
	p.dynamicTurn(rightThread, rightTurn)
	p.sendToolCall("3", rightThread, rightTurn, "lookup", "{}")
	p.expectToolResult("3", "right", true)
	p.sendToolContinuation(rightThread, rightTurn)
	p.frames = append(p.frames, `<{"method":"serverRequest/resolved","params":{"threadId":"left","requestId":1}}`)
	p.sendToolCall("4", leftThread, leftTurn, "lookup", `{"mode":"close"}`)
	p.detach(leftThread)
	p.detach(rightThread)
	p.frames = append(p.frames, `<{"method":"serverRequest/resolved","params":{"threadId":"left","requestId":4}}`)

	ctx, provider := p.startDynamic(t, testStreamWrappers{reader: func(reader io.ReadCloser) io.ReadCloser {
		return &duplicateToolRequestReader{Reader: bufio.NewReader(reader), Closer: reader}
	}})
	entered, nativeCanceled := make(chan struct{}), make(chan struct{})
	beforeClose, closeCanceled, returnedLate := make(chan struct{}), make(chan struct{}), make(chan struct{})
	late, releaseLate := context.WithCancel(ctx)
	defer releaseLate()
	var leftCalls, rightCalls atomic.Int32
	left, err := provider.Open(ctx, codexDynamicToolOptions(func(requestCtx context.Context, args json.RawMessage) (string, error) {
		leftCalls.Add(1)
		switch string(args) {
		case `{"mode":"cancel"}`:
			close(entered)
			<-requestCtx.Done()
			close(nativeCanceled)
		case `{"mode":"close"}`:
			close(beforeClose)
			<-requestCtx.Done()
			close(closeCanceled)
			<-late.Done()
			close(returnedLate)
		default:
			return "unexpected", errors.New("unexpected invocation")
		}
		return "late result", nil
	}))
	require.NoError(t, err)
	closeSessionOnCleanup(t, left)
	right, err := provider.Open(ctx, codexDynamicToolOptions(func(context.Context, json.RawMessage) (string, error) {
		rightCalls.Add(1)
		return "right", nil
	}))
	require.NoError(t, err)
	closeSessionOnCleanup(t, right)

	_, err = left.StartOrSteer(ctx, textInput("lookup"))
	require.NoError(t, err)
	waitForToolSignal(t, ctx, entered)
	_, err = right.StartOrSteer(ctx, textInput("lookup"))
	require.NoError(t, err)
	rightEvents, err := right.Events()
	require.NoError(t, err)
	assert.Equal(t, "continued", nextCodexDynamicEvent(t, ctx, rightEvents, agent.EventAgentMessageChunk).Meta["codex"].(map[string]any)["itemId"].(string))
	waitForToolSignal(t, ctx, nativeCanceled)
	waitForToolSignal(t, ctx, beforeClose)
	require.NoError(t, left.Close(ctx))
	waitForToolSignal(t, ctx, closeCanceled)
	// Close completes even while the handler is still running. The strict peer
	// expects right's unsubscribe as the only subsequent outbound message.
	select {
	case <-returnedLate:
		t.Fatal("handler returned before release")
	default:
	}
	releaseLate()
	waitForToolSignal(t, ctx, returnedLate)
	require.NoError(t, right.Close(ctx))
	assert.EqualValues(t, 2, leftCalls.Load())
	assert.EqualValues(t, 1, rightCalls.Load())
}

// Strict replay rejects duplicate server IDs. Inject the same native frame at
// the stream boundary to exercise both pending and resolved request deliveries.
type duplicateToolRequestReader struct {
	*bufio.Reader
	io.Closer
	pending, original []byte
}

func (r *duplicateToolRequestReader) Read(dest []byte) (int, error) {
	if len(r.pending) == 0 {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return copy(dest, line), err
		}
		r.pending = line
		if bytes.Contains(line, []byte(`"method":"item/tool/call"`)) &&
			bytes.Contains(line, []byte(`"mode":"cancel"`)) {
			r.original = bytes.Clone(line)
			r.pending = append(r.pending, r.original...)
		}
		if bytes.Contains(line, []byte(`"method":"serverRequest/resolved"`)) &&
			bytes.Contains(line, []byte(`"requestId":1`)) {
			r.pending = append(r.pending, r.original...)
		}
	}
	n := copy(dest, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}
