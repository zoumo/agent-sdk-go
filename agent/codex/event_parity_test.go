package agentcodex_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/zoumo/agent-sdk-go/agent"
	agentcodex "github.com/zoumo/agent-sdk-go/agent/codex"
	codextypes "github.com/zoumo/agent-sdk-go/client/codex/types"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/codexstream"
)

func TestSessionConvertsCodexEventSurfaceInNativeOrder(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	frames := append([]string(nil), mockCodexInit...)
	frames = append(frames,
		`>{"id":92,"method":"thread/start","params":{"cwd":"/synthetic"}}`,
		`<{"id":92,"result":`+codexThreadStartResult("root-a")+`}`,
		`>{"id":93,"method":"turn/start","params":{"input":[{"text":"run","type":"text"}],"threadId":"root-a"},"trace":{"traceparent":"00-01000000000000000000000000000000-0000000000000003-01"}}`,
		`<{"id":93,"result":{"turn":{"id":"turn-a","items":[],"status":"inProgress"}}}`,
		`<{"method":"turn/started","params":{"threadId":"root-a","turn":{"id":"turn-a","rootTurnId":"root-turn","items":[],"status":"inProgress","startedAt":1700000100},"future":true}}`,
		`<{"method":"item/completed","params":{"threadId":"root-a","turnId":"turn-a","completedAtMs":1700000100123,"item":{"type":"userMessage","id":"user","content":[{"type":"text","text":"question"}]}}}`,
		`<{"method":"item/agentMessage/delta","params":{"threadId":"root-a","turnId":"turn-a","itemId":"agent","delta":"answer"}}`,
		`<{"method":"item/reasoning/summaryTextDelta","params":{"threadId":"root-a","turnId":"turn-a","itemId":"reason","delta":"summary"}}`,
		`<{"method":"item/reasoning/textDelta","params":{"threadId":"root-a","turnId":"turn-a","itemId":"reason","delta":"raw"}}`,
		`<{"method":"item/reasoning/summaryPartAdded","params":{"threadId":"root-a","turnId":"turn-a","itemId":"reason","future":null,"big":9007199254740993}}`,
		`<{"method":"item/plan/delta","params":{"threadId":"root-a","turnId":"turn-a","itemId":"plan","delta":"step"}}`,
		`<{"method":"item/commandExecution/outputDelta","params":{"threadId":"root-a","turnId":"turn-a","itemId":"cmd","delta":"out"}}`,
		`<{"method":"item/fileChange/outputDelta","params":{"threadId":"root-a","turnId":"turn-a","itemId":"file","delta":"patch"}}`,
		`<{"method":"item/started","params":{"threadId":"root-a","turnId":"turn-a","startedAtMs":1700000100200,"item":{"type":"commandExecution","id":"cmd","command":"echo hello","commandActions":[],"cwd":"/synthetic","status":"inProgress"}}}`,
		`<{"method":"item/completed","params":{"threadId":"root-a","turnId":"turn-a","completedAtMs":1700000100300,"item":{"type":"commandExecution","id":"cmd","command":"echo hello","commandActions":[],"cwd":"/synthetic","status":"completed","aggregatedOutput":"hello\n","exitCode":0,"durationMs":12}}}`,
		`<{"method":"item/started","params":{"threadId":"root-a","turnId":"turn-a","startedAtMs":1700000100400,"item":{"type":"fileChange","id":"file","changes":[{"path":"/synthetic/a.txt","kind":{"type":"add"},"diff":"hello\n"}],"status":"inProgress"}}}`,
		`<{"method":"item/completed","params":{"threadId":"root-a","turnId":"turn-a","completedAtMs":1700000100500,"item":{"type":"fileChange","id":"file","changes":[{"path":"/synthetic/a.txt","kind":{"type":"add"},"diff":"hello\n"}],"status":"completed"}}}`,
		`<{"method":"item/completed","params":{"threadId":"root-a","turnId":"turn-a","completedAtMs":1700000100600,"item":{"type":"reasoning","id":"reason","summary":["think-1","think-2"],"content":["raw thought"]}}}`,
		`<{"method":"item/completed","params":{"threadId":"root-a","turnId":"turn-a","completedAtMs":1700000100610,"item":{"type":"reasoning","id":"empty-reasoning","summary":[],"content":[]}}}`,
		`<{"method":"item/completed","params":{"threadId":"root-a","turnId":"turn-a","completedAtMs":1700000100620,"item":{"type":"reasoning","id":"omitted-reasoning"}}}`,
		`<{"method":"item/completed","params":{"threadId":"root-a","turnId":"turn-a","completedAtMs":1700000100700,"item":{"type":"agentMessage","id":"agent","text":"answer complete","phase":"final_answer","future":{"big":9007199254740993}}}}`,
		`<{"method":"turn/plan/updated","params":{"threadId":"root-a","turnId":"turn-a","explanation":"working","plan":[{"step":"inspect","status":"completed"},{"step":"change","status":"inProgress"}]}}`,
		`<{"method":"thread/name/updated","params":{"threadId":"root-a","threadName":"Synthetic title"}}`,
		`<{"method":"thread/tokenUsage/updated","params":{"threadId":"root-a","turnId":"turn-a","tokenUsage":{"total":{"totalTokens":99},"last":{"totalTokens":15},"modelContextWindow":0}}}`,
		`<{"method":"thread/settings/updated","params":{"threadId":"root-a","threadSettings":{"cwd":"/synthetic","approvalPolicy":"on-request","approvalsReviewer":"user","sandboxPolicy":{"type":"readOnly"},"model":"synthetic-model","modelProvider":"mock","collaborationMode":{"mode":"default","settings":{"model":"synthetic-model"}}}}}`,
		`<{"method":"thread/archived","params":{"threadId":"root-a","future":null}}`,
		`<{"method":"item/started","params":{"threadId":"root-a","turnId":"turn-a","startedAtMs":1700000100800,"item":{"type":"futureTool","id":"future","payload":7}}}`,
		`<{"method":"future/notification","params":{"threadId":"root-a"}}`,
		`<{"method":"item/completed","params":{"threadId":"root-a","turnId":"turn-a","completedAtMs":1700000100900,"item":{"type":"userMessage","id":"image-input","content":[{"type":"text","text":"partial"},{"type":"image","url":"https://example.test/image"}]}}}`,
		`<{"method":"error","params":{"threadId":"root-a","turnId":"turn-a","willRetry":false,"error":{"message":"native failure"}}}`,
		`<{"method":"turn/completed","params":{"threadId":"root-a","turn":{"id":"turn-a","rootTurnId":"root-turn","items":[],"status":"completed","startedAt":1700000100,"completedAt":1700000102}}}`,
		`>{"id":94,"method":"thread/unsubscribe","params":{"threadId":"root-a"}}`,
		`<{"id":94,"result":{"status":"unsubscribed"}}`,
	)
	peerSession := prepareCodexPeer(t, frames...)
	recorder := tracetest.NewSpanRecorder()
	traces := sdktrace.NewTracerProvider(
		sdktrace.WithSpanProcessor(recorder),
		sdktrace.WithIDGenerator(&telemetryIDs{}),
	)
	reader := sdkmetric.NewManualReader()
	meters := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	provider := newTestProviderWithWrappers(t, peerSession, codextypes.InitializeParams{
		ClientInfo: codextypes.ClientInfo{Name: "agent-codex-test", Version: "1"},
		Capabilities: codextypes.Some(codextypes.InitializeCapabilities{
			ExperimentalAPI: codextypes.Some(true),
		}),
	}, testStreamWrappers{configure: func(config *agentcodex.Config) {
		config.TracerProvider = traces
		config.MeterProvider = meters
	}})
	t.Cleanup(func() { assert.NoError(t, provider.Stop(context.Background())) })

	_, err := provider.Start(ctx)
	require.NoError(t, err)
	session, err := provider.Open(ctx, agent.OpenOptions{Cwd: "/synthetic"})
	require.NoError(t, err)
	closeSessionOnCleanup(t, session)
	stream, err := session.Events()
	require.NoError(t, err)
	_, err = session.StartOrSteer(ctx, agent.Input{
		Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "run"}}},
	})
	require.NoError(t, err)

	wantTypes := []agent.EventType{
		agent.EventSessionStateUpdate,
		agent.EventUserMessage,
		agent.EventAgentMessageChunk,
		agent.EventAgentThinkingChunk,
		agent.EventAgentThinkingChunk,
		agent.EventSessionNativeEvent,
		agent.EventSessionNativeEvent,
		agent.EventAgentToolCallChunk,
		agent.EventAgentToolCallChunk,
		agent.EventAgentToolCall,
		agent.EventAgentToolResult,
		agent.EventAgentToolCall,
		agent.EventAgentToolResult,
		agent.EventAgentThinking,
		agent.EventSessionNativeEvent,
		agent.EventSessionNativeEvent,
		agent.EventAgentMessage,
		agent.EventSessionNativeEvent,
		agent.EventSessionInfoUpdate,
		agent.EventSessionUsageUpdate,
		agent.EventSessionNativeEvent,
		agent.EventSessionError,
		agent.EventSessionNativeEvent,
		agent.EventSessionNativeEvent,
		agent.EventSessionNativeEvent,
		agent.EventSessionNativeEvent,
		agent.EventUserMessage,
		agent.EventSessionError,
		agent.EventSessionStateUpdate,
	}
	events := make([]agent.Event, 0, len(wantTypes))
	for index, wantType := range wantTypes {
		event, nextErr := stream.Next(ctx)
		require.NoErrorf(t, nextErr, "event %d (%s)", index, wantType)
		require.NoError(t, event.Validate())
		require.Equal(t, wantType, event.Type())
		events = append(events, event)
	}

	var rawInputs, observed []string
	for _, frame := range frames {
		if strings.HasPrefix(frame, `<{"method":`) {
			rawInputs = append(rawInputs, frame[1:])
		}
	}
	for _, event := range events {
		if event.Native != nil {
			observed = append(observed, string(event.Native.Raw))
		}
		assert.NotContains(t, eventCodexMeta(t, event), "raw")
	}
	require.Equal(t, rawInputs, observed)

	assert.Equal(t, agent.UserMessage{
		MessageID: "user",
		Content:   []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "question"}}},
	}, events[1].Payload)
	assert.Equal(t, time.UnixMilli(1700000100123).UTC(), events[1].Time)
	assert.Equal(t, agent.MessageChunk{
		MessageID: "agent",
		Content:   []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "answer"}}},
	}, events[2].Payload)
	assert.Equal(t, agent.ThinkingChunk{
		MessageID: "reason",
		Content:   []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "summary"}}},
	}, events[3].Payload)
	assert.Equal(t, agent.ToolChunkPayload{
		ToolCallID: "cmd",
		Content:    []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "out"}}},
	}, events[7].Payload)
	assert.Equal(t, agent.ToolChunkPayload{
		ToolCallID: "file",
		Content:    []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "patch"}}},
	}, events[8].Payload)

	call := payloadOf[agent.ToolCallPayload](t, events[9])
	assert.Equal(t, "cmd", call.ToolCallID)
	assert.Equal(t, agent.ToolKindExecute, call.Kind)
	assert.Equal(t, "commandExecution", call.ToolName)
	assert.Equal(t, agent.ToolProviderAgent, call.Provider)
	assert.Equal(t, "echo hello", call.Title)
	assert.Equal(t, "in_progress", call.Status)
	rawInput, ok := call.RawInput.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "echo hello", rawInput["command"])

	result := payloadOf[agent.ToolResultPayload](t, events[10])
	assert.Equal(t, "completed", result.Status)
	require.NotNil(t, result.ExitCode)
	assert.Equal(t, int32(0), *result.ExitCode)
	require.NotNil(t, result.DurationMs)
	assert.InDelta(t, float64(12), *result.DurationMs, 0)
	require.NotNil(t, result.Output)
	assert.Equal(t, "provided", result.Output.Availability)
	assert.Equal(t, "retained", result.Output.Completeness)
	assert.Equal(t, []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "hello\n"}}}, result.Content)
	require.NotNil(t, result.RawOutput)
	assert.Equal(t, "hello\n", *result.RawOutput)

	fileResult := payloadOf[agent.ToolResultPayload](t, events[12])
	assert.Equal(t, agent.ToolKindEdit, fileResult.Kind)
	assert.Equal(t, "fileChange", fileResult.ToolName)
	assert.Equal(t, agent.ToolProviderAgent, fileResult.Provider)
	assert.Equal(t, "completed", fileResult.Status)

	assert.Equal(t, agent.AgentThinking{
		MessageID: "reason",
		Content: []agent.ContentBlock{
			{Text: &agent.ContentBlockText{Text: "think-1"}},
			{Text: &agent.ContentBlockText{Text: "think-2"}},
		},
	}, events[13].Payload)
	assert.Equal(t, agent.AgentMessage{
		MessageID: "agent",
		Content:   []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "answer complete"}}},
		Phase:     "final_answer",
	}, events[16].Payload)
	assert.Equal(t, agent.InfoUpdatePayload{Title: new("Synthetic title")}, events[18].Payload)
	usage := payloadOf[agent.UsageUpdatePayload](t, events[19])
	require.NotNil(t, usage.Context)
	assert.Equal(t, events[19].Time, usage.Context.ObservedAt)
	assert.Equal(t, agent.ContextUsageAvailable, usage.Context.State)
	assert.Equal(t, int64(15), *usage.Context.UsedTokens)
	assert.Nil(t, usage.Context.WindowTokens)
	require.NotNil(t, usage.Totals)
	assert.Equal(t, agent.UsageScopeSession, usage.Totals.Scope)
	assert.Equal(t, agent.UsageCoverageMain, usage.Totals.Coverage)
	assert.Equal(t, int64(99), *usage.Totals.TotalTokens)
	assert.Nil(t, usage.Totals.Cost)
	assert.Nil(t, usage.Turn)

	assert.Equal(t, &agent.NativeEvent{
		AgentType: "codex",
		Raw:       json.RawMessage(`{"method":"item/reasoning/summaryPartAdded","params":{"threadId":"root-a","turnId":"turn-a","itemId":"reason","future":null,"big":9007199254740993}}`),
	}, events[5].Native)
	assert.Equal(t, "item/reasoning/summaryPartAdded", eventCodexMeta(t, events[5])["nativeType"])
	assert.Empty(t, eventCodexMeta(t, events[5])["nativeSubtype"])
	assert.Equal(t, "config_options_unsupported", sessionErrorReason(t, events[21]))
	assert.Equal(t, &agent.NativeEvent{
		AgentType: "codex",
		Raw:       json.RawMessage(`{"method":"thread/archived","params":{"threadId":"root-a","future":null}}`),
	}, events[22].Native)
	assert.Equal(t, "thread/archived", eventCodexMeta(t, events[22])["nativeType"])
	assert.Equal(t, &agent.NativeEvent{
		AgentType: "codex",
		Raw:       json.RawMessage(`{"method":"item/started","params":{"threadId":"root-a","turnId":"turn-a","startedAtMs":1700000100800,"item":{"type":"futureTool","id":"future","payload":7}}}`),
	}, events[23].Native)
	assert.Empty(t, events[23].ItemID)
	assert.Equal(t, "future", eventCodexMeta(t, events[23])["itemId"])
	assert.Equal(t, &agent.NativeEvent{
		AgentType: "codex",
		Raw:       json.RawMessage(`{"method":"future/notification","params":{"threadId":"root-a"}}`),
	}, events[24].Native)
	assert.Equal(t, &agent.NativeEvent{
		AgentType: "codex",
		Raw:       json.RawMessage(`{"method":"item/completed","params":{"threadId":"root-a","turnId":"turn-a","completedAtMs":1700000100900,"item":{"type":"userMessage","id":"image-input","content":[{"type":"text","text":"partial"},{"type":"image","url":"https://example.test/image"}]}}}`),
	}, events[25].Native)
	assert.NotContains(t, eventCodexMeta(t, events[25]), "raw")
	assert.Empty(t, events[25].ItemID)
	assert.Equal(t, "image-input", eventCodexMeta(t, events[25])["itemId"])
	assert.Nil(t, events[26].Native)
	assert.Equal(t, agent.UserMessage{
		MessageID: "image-input",
		Content:   []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "partial"}}},
	}, events[26].Payload)
	assert.Equal(t, "native_error", sessionErrorReason(t, events[27]))

	idle := agent.StateIdle
	assert.Equal(t, agent.StateUpdatePayload{
		PreviousState: agent.StateRunning,
		SessionStatus: agent.SessionStatus{State: idle, Background: []agent.BackgroundWork{}},
		StopReason:    "completed",
	}, events[28].Payload)
	assert.Contains(t, rawCodexEvent(t, events[28]), `"rootTurnId":"root-turn"`)
	assert.Contains(t, rawCodexEvent(t, events[16]), `"big":9007199254740993`)
	require.NoError(t, session.Close(ctx))
	require.NoError(t, session.Wait(ctx))
	_, err = stream.Next(ctx)
	require.ErrorIs(t, err, io.EOF)
	assertPublishedCodexEvents(t, ctx, reader, wantTypes)
	require.Len(t, recorder.Ended(), 10) // Four operation spans and six diagnostic spans.
	var diagnosticAttrs [][]attribute.KeyValue
	for _, span := range recorder.Ended() {
		if span.Name() == "agent.unsupported_native_event" {
			assert.False(t, span.Parent().IsValid())
			diagnosticAttrs = append(diagnosticAttrs, span.Attributes())
		}
	}
	require.Len(t, diagnosticAttrs, 6)
	for _, attrs := range diagnosticAttrs {
		assert.Contains(t, attrs, attribute.String("provider", "codex"))
		assert.Contains(t, attrs, attribute.String("session.id", session.ID()))
	}
	assert.Len(t, diagnosticAttrs[0], 4)
	assert.Contains(t, diagnosticAttrs[0], attribute.String("native.method", "item/reasoning/summaryPartAdded"))
	assert.Contains(t, diagnosticAttrs[0], attribute.String("native.type", "item/reasoning/summaryPartAdded"))
	assert.Len(t, diagnosticAttrs[1], 4)
	assert.Contains(t, diagnosticAttrs[1], attribute.String("native.method", "thread/settings/updated"))
	assert.Contains(t, diagnosticAttrs[1], attribute.String("native.type", "thread/settings/updated"))
	assert.Len(t, diagnosticAttrs[2], 4)
	assert.Contains(t, diagnosticAttrs[2], attribute.String("native.method", "thread/archived"))
	assert.Contains(t, diagnosticAttrs[2], attribute.String("native.type", "thread/archived"))
	assert.Len(t, diagnosticAttrs[3], 4)
	assert.Contains(t, diagnosticAttrs[3], attribute.String("native.method", "item/started"))
	assert.Contains(t, diagnosticAttrs[3], attribute.String("native.type", "futureTool"))
	assert.Len(t, diagnosticAttrs[4], 4)
	assert.Contains(t, diagnosticAttrs[4], attribute.String("native.method", "future/notification"))
	assert.Contains(t, diagnosticAttrs[4], attribute.String("native.type", "future/notification"))
	assert.Len(t, diagnosticAttrs[5], 5)
	assert.Contains(t, diagnosticAttrs[5], attribute.String("native.method", "item/completed"))
	assert.Contains(t, diagnosticAttrs[5], attribute.String("native.type", "userMessage"))
	assert.Contains(t, diagnosticAttrs[5], attribute.String("native.subtype", "image"))
}

func assertPublishedCodexEvents(t *testing.T, ctx context.Context, reader *sdkmetric.ManualReader, wantTypes []agent.EventType) {
	t.Helper()
	want := make(map[agent.EventType]int64)
	for _, kind := range wantTypes {
		want[kind]++
	}
	var data metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(ctx, &data))
	require.Len(t, data.ScopeMetrics, 1)
	got := make(map[agent.EventType]int64)
	for _, m := range data.ScopeMetrics[0].Metrics {
		if m.Name != "agent.sdk.event.published" {
			continue
		}
		sum, ok := m.Data.(metricdata.Sum[int64])
		require.True(t, ok)
		assert.True(t, sum.IsMonotonic)
		for _, point := range sum.DataPoints {
			assert.Len(t, point.Attributes.ToSlice(), 2)
			assert.Contains(t, point.Attributes.ToSlice(), attribute.String("provider", "codex"))
			kind, ok := point.Attributes.Value("event.type")
			require.True(t, ok)
			got[agent.EventType(kind.AsString())] += point.Value
		}
	}
	assert.Equal(t, want, got)
}

func TestThreadStatusChangeExpiresInteractions(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	frames := append([]string(nil), mockCodexInit...)
	frames = append(frames,
		`>{"id":92,"method":"thread/start","params":{"cwd":"/synthetic"}}`,
		`<{"id":92,"result":`+codexThreadStartResult("root-a")+`}`,
		`>{"id":93,"method":"turn/start","params":{"input":[{"text":"status","type":"text"}],"threadId":"root-a"}}`,
		`<{"id":93,"result":{"turn":{"id":"turn-a","items":[],"status":"inProgress"}}}`,
		`<{"method":"turn/started","params":{"threadId":"root-a","turn":{"id":"turn-a","items":[],"status":"inProgress","startedAt":1700000200}}}`,
		`<{"method":"thread/status/changed","params":{"threadId":"root-a","status":{"type":"active","activeFlags":["waitingOnApproval"]}}}`,
		`<{"method":"thread/status/changed","params":{"threadId":"root-a","status":{"type":"idle"}}}`,
		`>{"id":94,"method":"thread/unsubscribe","params":{"threadId":"root-a"}}`,
		`<{"id":94,"result":{"status":"unsubscribed"}}`,
	)
	peerSession := prepareCodexPeer(t, frames...)
	provider := newTestProvider(t, peerSession)
	t.Cleanup(func() { assert.NoError(t, provider.Stop(context.Background())) })

	_, err := provider.Start(ctx)
	require.NoError(t, err)
	session, err := provider.Open(ctx, agent.OpenOptions{Cwd: "/synthetic"})
	require.NoError(t, err)
	closeSessionOnCleanup(t, session)
	stream, err := session.Events()
	require.NoError(t, err)
	_, err = session.StartOrSteer(ctx, agent.Input{
		Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "status"}}},
	})
	require.NoError(t, err)

	started := nextEvent(t, ctx, stream)
	require.Equal(t, agent.EventSessionStateUpdate, started.Type())
	active := nextEvent(t, ctx, stream)
	require.Equal(t, agent.EventSessionStateUpdate, active.Type())
	requiresAction := agent.StateRequiresAction
	assert.Equal(t, agent.StateUpdatePayload{
		PreviousState: agent.StateRunning,
		SessionStatus: agent.SessionStatus{State: requiresAction, Background: []agent.BackgroundWork{}},
	}, active.Payload)
	idle := nextEvent(t, ctx, stream)
	require.Equal(t, agent.EventSessionStateUpdate, idle.Type())
	idleState := agent.StateIdle
	assert.Equal(t, agent.StateUpdatePayload{
		PreviousState: requiresAction,
		SessionStatus: agent.SessionStatus{State: idleState, Background: []agent.BackgroundWork{}},
	}, idle.Payload)
}

func TestThreadIdleBeforeTurnCompletionPreservesTerminalFact(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	frames := append([]string(nil), mockCodexInit...)
	frames = append(frames,
		`>{"id":92,"method":"thread/start","params":{"cwd":"/synthetic"}}`,
		`<{"id":92,"result":`+codexThreadStartResult("root-a")+`}`,
		`>{"id":93,"method":"turn/start","params":{"input":[{"text":"run","type":"text"}],"threadId":"root-a"}}`,
		`<{"id":93,"result":{"turn":{"id":"turn-a","items":[],"status":"inProgress"}}}`,
		`<{"method":"turn/started","params":{"threadId":"root-a","turn":{"id":"turn-a","items":[],"status":"inProgress","startedAt":1700000100}}}`,
		`<{"method":"thread/status/changed","params":{"threadId":"root-a","status":{"type":"idle"}}}`,
		`<{"method":"turn/completed","params":{"threadId":"root-a","turn":{"id":"turn-a","items":[],"status":"completed","startedAt":1700000100,"completedAt":1700000102}}}`,
	)
	frames = append(frames, codexCloseFrames(94, "root-a")...)
	peerSession := prepareCodexPeer(t, frames...)
	provider := newTestProvider(t, peerSession)
	t.Cleanup(func() { assert.NoError(t, provider.Stop(context.Background())) })

	_, err := provider.Start(ctx)
	require.NoError(t, err)
	session, err := provider.Open(ctx, agent.OpenOptions{Cwd: "/synthetic"})
	require.NoError(t, err)
	closeSessionOnCleanup(t, session)
	stream, err := session.Events()
	require.NoError(t, err)
	_, err = session.StartOrSteer(ctx, agent.Input{
		Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "run"}}},
	})
	require.NoError(t, err)

	running := nextStatePayload(t, ctx, stream)
	assert.Equal(t, agent.StateRunning, running.State)
	idleFromStatus := nextStatePayload(t, ctx, stream)
	assert.Equal(t, agent.StateIdle, idleFromStatus.State)

	completed := nextStatePayload(t, ctx, stream)
	assert.Equal(t, agent.StateIdle, completed.PreviousState)
	assert.Equal(t, agent.StateIdle, completed.State)
	assert.Equal(t, "completed", completed.StopReason)
}

type sharedTurnRPC struct {
	ID     json.RawMessage
	Method string
	Error  json.RawMessage
	Params struct {
		ThreadID string
		TurnID   string
		Input    []struct{ Text string }
	}
}

type sharedTurnPeer struct {
	agent.Session
	stream agent.EventStream
	frames chan sharedTurnRPC
	output *io.PipeWriter
}

func (peer *sharedTurnPeer) serve(ctx context.Context, input *io.PipeReader) error {
	defer peer.output.Close()
	defer input.Close()
	decoder := json.NewDecoder(input)
	encoder := json.NewEncoder(peer.output)
	for {
		var frame sharedTurnRPC
		if err := decoder.Decode(&frame); err != nil {
			return err
		}
		var result string
		switch frame.Method {
		case "initialize":
			result = `{"userAgent":"synthetic","codexHome":"/synthetic","platformFamily":"unix","platformOs":"linux"}`
		case "initialized":
			continue
		case "config/read":
			result = configuredCodexFeature
		case "thread/start":
			result = codexThreadStartResult("root-a")
		case "thread/unsubscribe":
			result = `{"status":"unsubscribed"}`
		default:
			select {
			case peer.frames <- frame:
			case <-ctx.Done():
				return ctx.Err()
			}
			continue
		}
		if err := encoder.Encode(map[string]json.RawMessage{"id": frame.ID, "result": json.RawMessage(result)}); err != nil {
			return err
		}
	}
}

func (peer *sharedTurnPeer) send(t *testing.T, frame string) {
	t.Helper()
	_, err := fmt.Fprintln(peer.output, frame)
	require.NoError(t, err)
	synctest.Wait()
}

func (peer *sharedTurnPeer) expectNoActiveWork(t *testing.T, ctx context.Context) {
	t.Helper()
	receipt, err := peer.Interrupt(ctx, agent.InterruptOptions{})
	require.NoError(t, err)
	require.Equal(t, agent.InterruptReceipt{
		Result:     agent.InterruptNoActiveWork,
		Acceptance: agent.Acceptance{Sent: new(false)},
	}, receipt)
	require.Empty(t, peer.frames)
}

func (peer *sharedTurnPeer) interruptTurn(t *testing.T, ctx context.Context, target string) {
	t.Helper()
	type interrupted struct {
		receipt agent.InterruptReceipt
		err     error
	}
	done := make(chan interrupted, 1)
	go func() {
		receipt, err := peer.Interrupt(ctx, agent.InterruptOptions{})
		done <- interrupted{receipt, err}
	}()
	synctest.Wait()
	require.Len(t, peer.frames, 1, "expected turn/interrupt frame for %s", target)
	frame := <-peer.frames
	require.Equal(t, "turn/interrupt", frame.Method)
	require.Equal(t, "root-a", frame.Params.ThreadID)
	require.Equal(t, target, frame.Params.TurnID)
	_, err := fmt.Fprintf(peer.output, `{"id":%s,"result":{}}`+"\n", frame.ID)
	require.NoError(t, err)
	synctest.Wait()
	require.Len(t, done, 1)
	got := <-done
	require.NoError(t, got.err)
	require.Equal(t, agent.InterruptReceipt{
		Target:     target,
		Result:     agent.InterruptAcknowledged,
		Acceptance: agent.Acceptance{Sent: new(true), NativeAccepted: new(true)},
	}, got.receipt)
}

func withSharedTurnPeer(t *testing.T, run func(*testing.T, context.Context, *sharedTurnPeer)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		reader, output := io.Pipe()
		input, writer := io.Pipe()
		peer := &sharedTurnPeer{frames: make(chan sharedTurnRPC, 8), output: output}
		done := make(chan error, 1)
		go func() { done <- peer.serve(ctx, input) }()
		stop := context.AfterFunc(ctx, func() { reader.Close(); writer.Close() })
		defer stop()
		core := codexstream.NewCore(agentcodex.Config{}, codexstream.Transport{Reader: reader, Writer: writer}, nil)
		_, err := core.Start(ctx)
		require.NoError(t, err)
		defer func() {
			assert.NoError(t, core.Stop(ctx))
			writer.Close()
			reader.Close()
			synctest.Wait()
			require.Len(t, done, 1)
			assert.ErrorIs(t, <-done, io.EOF)
			assert.Empty(t, peer.frames)
		}()
		peer.Session, err = core.Open(ctx, agent.OpenOptions{Cwd: "/synthetic", DisableNativeEvents: true})
		require.NoError(t, err)
		defer func() {
			assert.NoError(t, peer.Close(ctx))
			for {
				if _, err := peer.stream.Next(ctx); err != nil {
					assert.ErrorIs(t, err, io.EOF)
					break
				}
			}
		}()
		peer.stream, err = peer.Events()
		require.NoError(t, err)
		run(t, ctx, peer)
	})
}

func sharedTurnStarted(threadID, turnID string, startedAt int64) string {
	return fmt.Sprintf(
		`{"method":"turn/started","params":{"threadId":%q,"turn":{"id":%q,"items":[],"status":"inProgress","startedAt":%d}}}`,
		threadID, turnID, startedAt,
	)
}

func sharedTurnCompleted(threadID, turnID string, startedAt, completedAt int64) string {
	return fmt.Sprintf(
		`{"method":"turn/completed","params":{"threadId":%q,"turn":{"id":%q,"items":[],"status":"completed","startedAt":%d,"completedAt":%d}}}`,
		threadID, turnID, startedAt, completedAt,
	)
}

func sharedTurnDelta(threadID, turnID, itemID, delta string) string {
	return fmt.Sprintf(
		`{"method":"item/agentMessage/delta","params":{"threadId":%q,"turnId":%q,"itemId":%q,"delta":%q}}`,
		threadID, turnID, itemID, delta,
	)
}

func sharedTurnApproval(id, threadID, turnID string) string {
	return fmt.Sprintf(
		`{"id":%q,"method":"item/commandExecution/requestApproval","params":{"threadId":%q,"turnId":%q,"itemId":"cmd-1","startedAtMs":1700000200000,"command":"echo hi","cwd":"/synthetic","availableDecisions":["accept","decline"]}}`,
		id, threadID, turnID,
	)
}

func TestSessionObservesSharedTurns(t *testing.T) {
	t.Run("ZeroInput", func(t *testing.T) {
		withSharedTurnPeer(t, func(t *testing.T, ctx context.Context, peer *sharedTurnPeer) {
			peer.send(t, sharedTurnDelta("root-a", "turn-y", "msg-y", "hello from B"))
			chunk := nextEvent(t, ctx, peer.stream)
			require.Nil(t, chunk.Native)
			require.Equal(t, agent.EventAgentMessageChunk, chunk.Type())
			require.Equal(t, &agent.WorkEvidence{ID: "turn-y"}, chunk.Work)
			require.Equal(t, "hello from B", payloadOf[agent.MessageChunk](t, chunk).Content[0].Text.Text)
			peer.expectNoActiveWork(t, ctx)

			peer.send(t, sharedTurnStarted("root-a", "turn-y", 1700000201))
			started := nextEvent(t, ctx, peer.stream)
			require.Nil(t, started.Native)
			require.Equal(t, &agent.WorkEvidence{ID: "turn-y", Status: agent.WorkActive}, started.Work)
			require.Equal(t, agent.StateRunning, payloadOf[agent.StateUpdatePayload](t, started).State)
			peer.interruptTurn(t, ctx, "turn-y")

			peer.send(t, sharedTurnCompleted("root-a", "turn-y", 1700000201, 1700000202))
			completed := nextEvent(t, ctx, peer.stream)
			require.Nil(t, completed.Native)
			require.Equal(t, &agent.WorkEvidence{ID: "turn-y", Status: agent.WorkTerminal}, completed.Work)
			payload := payloadOf[agent.StateUpdatePayload](t, completed)
			require.Equal(t, agent.StateIdle, payload.State)
			require.Equal(t, "completed", payload.StopReason)
			peer.expectNoActiveWork(t, ctx)
		})
	})

	t.Run("AfterXIdle", func(t *testing.T) {
		withSharedTurnPeer(t, func(t *testing.T, ctx context.Context, peer *sharedTurnPeer) {
			peer.send(t, sharedTurnStarted("root-a", "turn-x", 1700000100))
			require.Equal(t, agent.StateRunning, nextState(t, ctx, peer.stream))
			peer.send(t, `{"method":"thread/status/changed","params":{"threadId":"root-a","status":{"type":"idle"}}}`)
			idle := nextEvent(t, ctx, peer.stream)
			require.Nil(t, idle.Native)
			require.Equal(t, agent.StateIdle, payloadOf[agent.StateUpdatePayload](t, idle).State)
			require.Equal(t, &agent.WorkEvidence{ID: "turn-x", Status: agent.WorkInactive}, idle.Work)

			peer.send(t, sharedTurnDelta("root-a", "turn-y", "msg-y", "from-y"))
			chunk := nextEvent(t, ctx, peer.stream)
			require.Nil(t, chunk.Native)
			require.Equal(t, agent.EventAgentMessageChunk, chunk.Type())
			require.Equal(t, &agent.WorkEvidence{ID: "turn-y"}, chunk.Work)
			require.Equal(t, "from-y", payloadOf[agent.MessageChunk](t, chunk).Content[0].Text.Text)
			peer.expectNoActiveWork(t, ctx)

			peer.send(t, sharedTurnStarted("root-a", "turn-y", 1700000201))
			startedY := nextEvent(t, ctx, peer.stream)
			require.Nil(t, startedY.Native)
			require.Equal(t, &agent.WorkEvidence{ID: "turn-y", Status: agent.WorkActive}, startedY.Work)
			require.Equal(t, agent.StateRunning, payloadOf[agent.StateUpdatePayload](t, startedY).State)
			peer.interruptTurn(t, ctx, "turn-y")

			peer.send(t, sharedTurnCompleted("root-a", "turn-x", 1700000100, 1700000202))
			settledX := nextEvent(t, ctx, peer.stream)
			require.Nil(t, settledX.Native)
			require.Equal(t, &agent.WorkEvidence{ID: "turn-x", Status: agent.WorkTerminal}, settledX.Work)
			settledXPayload := payloadOf[agent.StateUpdatePayload](t, settledX)
			require.Equal(t, agent.StateRunning, settledXPayload.State)
			require.Equal(t, "completed", settledXPayload.StopReason)
			require.Equal(t, agent.StateRunning, peer.Status().State)
			peer.interruptTurn(t, ctx, "turn-y")

			peer.send(t, sharedTurnCompleted("root-a", "turn-y", 1700000201, 1700000203))
			settledY := nextEvent(t, ctx, peer.stream)
			require.Nil(t, settledY.Native)
			require.Equal(t, &agent.WorkEvidence{ID: "turn-y", Status: agent.WorkTerminal}, settledY.Work)
			require.Equal(t, agent.StateIdle, payloadOf[agent.StateUpdatePayload](t, settledY).State)
			require.Equal(t, agent.StateIdle, peer.Status().State)
			peer.expectNoActiveWork(t, ctx)
		})
	})

	t.Run("AfterXCompleted", func(t *testing.T) {
		withSharedTurnPeer(t, func(t *testing.T, ctx context.Context, peer *sharedTurnPeer) {
			peer.send(t, sharedTurnStarted("root-a", "turn-x", 1700000100))
			require.Equal(t, agent.StateRunning, nextState(t, ctx, peer.stream))
			peer.send(t, sharedTurnCompleted("root-a", "turn-x", 1700000100, 1700000101))
			require.Equal(t, agent.StateIdle, nextState(t, ctx, peer.stream))

			peer.send(t, sharedTurnDelta("root-a", "turn-y", "msg-y", "after-x"))
			chunk := nextEvent(t, ctx, peer.stream)
			require.Nil(t, chunk.Native)
			require.Equal(t, agent.EventAgentMessageChunk, chunk.Type())
			require.Equal(t, "after-x", payloadOf[agent.MessageChunk](t, chunk).Content[0].Text.Text)
			peer.expectNoActiveWork(t, ctx)

			peer.send(t, sharedTurnStarted("root-a", "turn-y", 1700000201))
			require.Equal(t, agent.StateRunning, nextState(t, ctx, peer.stream))
			peer.interruptTurn(t, ctx, "turn-y")

			peer.send(t, sharedTurnCompleted("root-a", "turn-y", 1700000201, 1700000202))
			require.Equal(t, agent.StateIdle, nextState(t, ctx, peer.stream))
		})
	})

	t.Run("XYZStaleAndFresh", func(t *testing.T) {
		withSharedTurnPeer(t, func(t *testing.T, ctx context.Context, peer *sharedTurnPeer) {
			for i, id := range []string{"turn-x", "turn-y"} {
				at := int64(1700000100 + i*10)
				peer.send(t, sharedTurnStarted("root-a", id, at))
				require.Equal(t, agent.StateRunning, nextState(t, ctx, peer.stream))
				peer.send(t, sharedTurnCompleted("root-a", id, at, at+1))
				require.Equal(t, agent.StateIdle, nextState(t, ctx, peer.stream))
			}

			peer.send(t, sharedTurnDelta("root-a", "turn-x", "msg-x", "late"))
			require.Equal(t, "stale_native_turn", sessionErrorReason(t, nextEvent(t, ctx, peer.stream)))
			peer.send(t, sharedTurnStarted("root-a", "turn-x", 1700000100))
			require.Equal(t, "stale_native_turn", sessionErrorReason(t, nextEvent(t, ctx, peer.stream)))
			peer.send(t, sharedTurnCompleted("root-a", "turn-x", 1700000100, 1700000101))
			require.Equal(t, "stale_native_turn", sessionErrorReason(t, nextEvent(t, ctx, peer.stream)))
			peer.send(t, sharedTurnApproval("stale-x", "root-a", "turn-x"))
			require.Len(t, peer.frames, 1)
			require.JSONEq(t, `"stale-x"`, string((<-peer.frames).ID))
			require.Equal(t, "stale_native_request", sessionErrorReason(t, nextEvent(t, ctx, peer.stream)))
			peer.expectNoActiveWork(t, ctx)

			peer.send(t, sharedTurnDelta("root-a", "turn-z", "msg-z", "fresh-z"))
			chunk := nextEvent(t, ctx, peer.stream)
			require.Nil(t, chunk.Native)
			require.Equal(t, agent.EventAgentMessageChunk, chunk.Type())
			require.Equal(t, "fresh-z", payloadOf[agent.MessageChunk](t, chunk).Content[0].Text.Text)
			peer.expectNoActiveWork(t, ctx)

			peer.send(t, sharedTurnStarted("root-a", "turn-z", 1700000300))
			require.Equal(t, agent.StateRunning, nextState(t, ctx, peer.stream))
			peer.interruptTurn(t, ctx, "turn-z")
			peer.send(t, sharedTurnCompleted("root-a", "turn-z", 1700000300, 1700000301))
			require.Equal(t, agent.StateIdle, nextState(t, ctx, peer.stream))
		})
	})

	t.Run("WrongThreadIgnored", func(t *testing.T) {
		withSharedTurnPeer(t, func(t *testing.T, ctx context.Context, peer *sharedTurnPeer) {
			peer.send(t, sharedTurnDelta("other-thread", "turn-foreign", "msg-f", "foreign"))
			peer.send(t, sharedTurnStarted("other-thread", "turn-foreign", 1700000100))
			peer.send(t, sharedTurnCompleted("other-thread", "turn-foreign", 1700000100, 1700000101))
			peer.expectNoActiveWork(t, ctx)

			peer.send(t, sharedTurnDelta("root-a", "turn-y", "msg-y", "mine"))
			chunk := nextEvent(t, ctx, peer.stream)
			require.Nil(t, chunk.Native)
			require.Equal(t, agent.EventAgentMessageChunk, chunk.Type())
			require.Equal(t, "mine", payloadOf[agent.MessageChunk](t, chunk).Content[0].Text.Text)
		})
	})

	t.Run("SameGenerationCompleted", func(t *testing.T) {
		withSharedTurnPeer(t, func(t *testing.T, ctx context.Context, peer *sharedTurnPeer) {
			peer.send(t, sharedTurnStarted("root-a", "turn-x", 1700000100))
			require.Equal(t, agent.StateRunning, nextState(t, ctx, peer.stream))
			peer.send(t, sharedTurnCompleted("root-a", "turn-x", 1700000100, 1700000101))
			require.Equal(t, agent.StateIdle, nextState(t, ctx, peer.stream))

			peer.send(t, sharedTurnDelta("root-a", "turn-x", "msg-x", "dup"))
			require.Equal(t, "stale_native_turn", sessionErrorReason(t, nextEvent(t, ctx, peer.stream)))
			peer.send(t, sharedTurnStarted("root-a", "turn-x", 1700000100))
			require.Equal(t, "stale_native_turn", sessionErrorReason(t, nextEvent(t, ctx, peer.stream)))
			peer.send(t, sharedTurnCompleted("root-a", "turn-x", 1700000100, 1700000101))
			require.Equal(t, "stale_native_turn", sessionErrorReason(t, nextEvent(t, ctx, peer.stream)))
			peer.send(t, sharedTurnApproval("dup-x", "root-a", "turn-x"))
			require.Len(t, peer.frames, 1)
			require.JSONEq(t, `"dup-x"`, string((<-peer.frames).ID))
			require.Equal(t, "stale_native_request", sessionErrorReason(t, nextEvent(t, ctx, peer.stream)))
			peer.expectNoActiveWork(t, ctx)
		})
	})

	t.Run("SameIDGenuineReuse", func(t *testing.T) {
		withSharedTurnPeer(t, func(t *testing.T, ctx context.Context, peer *sharedTurnPeer) {
			peer.send(t, sharedTurnStarted("root-a", "turn-x", 1700000100))
			require.Equal(t, agent.StateRunning, nextState(t, ctx, peer.stream))
			peer.send(t, sharedTurnCompleted("root-a", "turn-x", 1700000100, 1700000101))
			require.Equal(t, agent.StateIdle, nextState(t, ctx, peer.stream))

			type submitOut struct {
				receipt agent.InputReceipt
				err     error
			}
			submitted := make(chan submitOut, 1)
			go func() {
				r, err := peer.StartOrSteer(ctx, textInput("reuse"))
				submitted <- submitOut{r, err}
			}()
			synctest.Wait()
			require.Len(t, peer.frames, 1)
			startFrame := <-peer.frames
			require.Equal(t, "turn/start", startFrame.Method)

			peer.send(t, sharedTurnStarted("root-a", "turn-x", 1700000200))
			require.Equal(t, agent.StateRunning, nextState(t, ctx, peer.stream))
			_, err := fmt.Fprintf(peer.output, `{"id":%s,"result":{"turn":{"id":"turn-x","items":[],"status":"inProgress"}}}`+"\n", startFrame.ID)
			require.NoError(t, err)
			synctest.Wait()
			got := <-submitted
			require.NoError(t, got.err)
			require.Equal(t, agent.InputAppliedNewWork, got.receipt.Result)
			require.Equal(t, "turn-x", got.receipt.WorkID)
			peer.interruptTurn(t, ctx, "turn-x")

			// Stale gen-1 completion cannot end the genuinely reused gen-2 turn.
			peer.send(t, sharedTurnCompleted("root-a", "turn-x", 1700000100, 1700000101))
			require.Equal(t, "stale_native_turn", sessionErrorReason(t, nextEvent(t, ctx, peer.stream)))
			peer.interruptTurn(t, ctx, "turn-x")

			peer.send(t, sharedTurnCompleted("root-a", "turn-x", 1700000200, 1700000201))
			require.Equal(t, agent.StateIdle, nextState(t, ctx, peer.stream))
			peer.expectNoActiveWork(t, ctx)
		})
	})

	t.Run("OldAttachmentIsolated", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		var connections atomic.Int32
		conn1Ready := make(chan *websocket.Conn, 1)
		conn2Resumed := make(chan *websocket.Conn, 1)
		interruptTargets := make(chan string, 2)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer conn.CloseNow()
			num := connections.Add(1)
			send := func(msg string) error {
				return conn.Write(ctx, websocket.MessageText, []byte(msg))
			}
			for {
				_, data, err := conn.Read(ctx)
				if err != nil {
					return
				}
				var frame sharedTurnRPC
				if json.Unmarshal(data, &frame) != nil {
					return
				}
				var result string
				switch frame.Method {
				case "initialize":
					result = `{"userAgent":"synthetic","codexHome":"/synthetic","platformFamily":"unix","platformOs":"linux"}`
				case "initialized":
					continue
				case "config/read":
					result = configuredCodexFeature
				case "thread/start":
					result = codexThreadStartResult("root-a")
					if err := send(fmt.Sprintf(`{"id":%s,"result":%s}`, frame.ID, result)); err != nil {
						return
					}
					if num == 1 {
						conn1Ready <- conn
					}
					continue
				case "thread/resume":
					// Send a stale pre-resume start for turn-x before answering resume.
					_ = send(sharedTurnStarted("root-a", "turn-x", 1700000100))
					result = strings.Replace(
						codexThreadResumeResult("root-a"),
						`"thread":`,
						`"initialTurnsPage":{"data":[{"id":"turn-x","status":"completed","startedAt":1700000100,"items":[]}]},"thread":`,
						1,
					)
					if err := send(fmt.Sprintf(`{"id":%s,"result":%s}`, frame.ID, result)); err != nil {
						return
					}
					conn2Resumed <- conn
					continue
				case "turn/interrupt":
					interruptTargets <- frame.Params.TurnID
					result = `{}`
				case "thread/unsubscribe":
					result = `{"status":"unsubscribed"}`
				default:
					return
				}
				if send(fmt.Sprintf(`{"id":%s,"result":%s}`, frame.ID, result)) != nil {
					return
				}
			}
		}))
		defer server.Close()

		core := agentcodex.New(agentcodex.Config{Connect: agentcodex.Endpoint("ws" + strings.TrimPrefix(server.URL, "http"))})
		_, err := core.Start(ctx)
		require.NoError(t, err)
		defer func() { assert.NoError(t, core.Stop(context.Background())) }()

		session, err := core.Open(ctx, agent.OpenOptions{Cwd: "/synthetic", DisableNativeEvents: true})
		require.NoError(t, err)
		defer func() { assert.NoError(t, session.Close(context.Background())) }()
		stream, err := session.Events()
		require.NoError(t, err)

		conn1 := <-conn1Ready
		require.NoError(t, conn1.Write(ctx, websocket.MessageText, []byte(sharedTurnStarted("root-a", "turn-x", 1700000100))))
		require.Equal(t, agent.StateRunning, nextState(t, ctx, stream))
		require.NoError(t, conn1.Write(ctx, websocket.MessageText, []byte(sharedTurnCompleted("root-a", "turn-x", 1700000100, 1700000101))))
		require.Equal(t, agent.StateIdle, nextState(t, ctx, stream))

		// Drop old attachment conn1; new attachment conn2 reattaches.
		_ = conn1.CloseNow()
		conn2 := <-conn2Resumed

		// Stale turn-x from before recovery cannot restart on conn2.
		require.NoError(t, conn2.Write(ctx, websocket.MessageText, []byte(sharedTurnStarted("root-a", "turn-x", 1700000100))))
		require.Equal(t, "stale_native_turn", sessionErrorReason(t, nextEvent(t, ctx, stream)))

		// New shared turn-y on conn2 is visible from its first delta and interruptible after started.
		require.NoError(t, conn2.Write(ctx, websocket.MessageText, []byte(sharedTurnDelta("root-a", "turn-y", "msg-y", "after-recovery"))))
		chunk := nextEvent(t, ctx, stream)
		require.Nil(t, chunk.Native)
		require.Equal(t, agent.EventAgentMessageChunk, chunk.Type())
		require.Equal(t, "after-recovery", payloadOf[agent.MessageChunk](t, chunk).Content[0].Text.Text)

		idleInterrupt, err := session.Interrupt(ctx, agent.InterruptOptions{})
		require.NoError(t, err)
		require.Equal(t, agent.InterruptNoActiveWork, idleInterrupt.Result)

		require.NoError(t, conn2.Write(ctx, websocket.MessageText, []byte(sharedTurnStarted("root-a", "turn-y", 1700000201))))
		require.Equal(t, agent.StateRunning, nextState(t, ctx, stream))
		acked, err := session.Interrupt(ctx, agent.InterruptOptions{})
		require.NoError(t, err)
		require.Equal(t, agent.InterruptAcknowledged, acked.Result)
		require.Equal(t, "turn-y", acked.Target)
		require.Equal(t, "turn-y", <-interruptTargets)

		require.NoError(t, conn2.Write(ctx, websocket.MessageText, []byte(sharedTurnCompleted("root-a", "turn-y", 1700000201, 1700000202))))
		require.Equal(t, agent.StateIdle, nextState(t, ctx, stream))
	})
}

func TestSessionDeliversNativePlansAndApprovalBatches(t *testing.T) {
	const planDelta = `<{"method":"item/plan/delta","params":{"threadId":"root-a","turnId":"turn-a","itemId":"plan-item","delta":"draft"}}`
	const messageDelta = `<{"method":"item/agentMessage/delta","params":{"threadId":"root-a","turnId":"turn-a","itemId":"message","delta":"hello"}}`
	const completed = `<{"method":"turn/completed","params":{"threadId":"root-a","turn":{"id":"turn-a","rootTurnId":"root-turn","items":[],"status":"completed","startedAt":1700000300,"completedAt":1700000302}}}`
	planFrames := []string{
		`<{"method":"item/started","params":{"threadId":"root-a","turnId":"turn-a","startedAtMs":1700000300100,"item":{"type":"plan","id":"plan-item","text":"not authoritative yet"}}}`,
		planDelta,
		planDelta,
		`<{"method":"item/completed","params":{"threadId":"root-a","turnId":"turn-a","completedAtMs":1700000300200,"item":{"type":"plan","id":"plan-item","text":"authoritative plan text"}}}`,
		`<{"method":"turn/plan/updated","params":{"threadId":"root-a","turnId":"turn-a","explanation":"working","plan":[{"step":"inspect","status":"completed"},{"step":"change","status":"inProgress"}]}}`,
	}
	resolutions := []string{
		`<{"method":"serverRequest/resolved","params":{"threadId":"root-a","requestId":"expire-1"}}`,
		`<{"method":"serverRequest/resolved","params":{"threadId":"root-a","requestId":"expire-2"}}`,
	}
	approvals := []string{commandApprovalRequest("answer"), commandApprovalRequest("expire-1"), commandApprovalRequest("expire-2")}
	for _, entry := range []string{"open", "resume"} {
		for _, option := range []struct {
			name    string
			disable *bool
		}{{"default", nil}, {"false", new(false)}, {"true", new(true)}} {
			t.Run(entry+"/"+option.name, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				options := agent.OpenOptions{Cwd: "/synthetic"}
				if option.disable != nil {
					options.DisableNativeEvents = *option.disable
				}
				frames := interactionSessionFrames(planFrames...)
				if entry == "resume" {
					frames[len(mockCodexInit)] = `>{"id":92,"method":"thread/resume","params":{"cwd":"/synthetic","excludeTurns":true,"threadId":"root-a"}}`
					frames[len(mockCodexInit)+1] = `<{"id":92,"result":` + codexThreadResumeResult("root-a") + `}`
				}
				frames = append(frames, messageDelta)
				frames = append(frames, approvals...)
				frames = append(frames, `>{"id":"answer","result":{"decision":"accept"}}`, completed)
				frames = append(frames, resolutions...)
				frames = append(frames, codexCloseFrames(94, "root-a")...)

				provider := newTestProvider(t, prepareCodexPeer(t, frames...))
				t.Cleanup(func() { assert.NoError(t, provider.Stop(context.Background())) })
				_, err := provider.Start(ctx)
				require.NoError(t, err)
				var session agent.Session
				if entry == "resume" {
					session, err = provider.Resume(ctx, agent.ResumeOptions{SessionID: "root-a", OpenOptions: options})
				} else {
					session, err = provider.Open(ctx, options)
				}
				require.NoError(t, err)
				closeSessionOnCleanup(t, session)
				stream, err := session.Events()
				require.NoError(t, err)
				submitInteractionTurn(t, ctx, session)

				business := func(frame string) agent.Event {
					event := nextEvent(t, ctx, stream)
					if frame != "" && !options.DisableNativeEvents {
						requireCodexRaw(t, event, frame)
					} else {
						require.Nil(t, event.Native)
					}
					require.NotContains(t, eventCodexMeta(t, event), "raw")
					require.NotContains(t, eventCodexMeta(t, event), "request")
					return event
				}
				source := func(frame string, reason agent.NativeEventReason) agent.Event {
					event := nextEvent(t, ctx, stream)
					require.Equal(t, agent.NativeEventPayload{Reason: reason}, event.Payload)
					requireCodexRaw(t, event, frame)
					require.Empty(t, event.ItemID)
					require.Nil(t, event.Work)
					require.Nil(t, event.Replay)
					return event
				}
				started := business(codexTurnStartedFrame)
				require.Equal(t, &agent.WorkEvidence{ID: "turn-a", Status: agent.WorkActive}, started.Work)
				require.Equal(t, agent.StateRunning, payloadOf[agent.StateUpdatePayload](t, started).State)
				if !options.DisableNativeEvents {
					for _, frame := range planFrames {
						event := source(frame, agent.NativeEventConsumed)
						require.Equal(t, "turn-a", eventCodexMeta(t, event)["turnId"])
						if frame == planDelta {
							require.Equal(t, "plan-item", eventCodexMeta(t, event)["itemId"])
						}
					}
				}
				delta := business(messageDelta)
				require.Equal(t, "hello", payloadOf[agent.MessageChunk](t, delta).Content[0].Text.Text)
				var refs []agent.InteractionRef
				for _, frame := range approvals {
					if !options.DisableNativeEvents {
						event := source(frame, agent.NativeEventExpanded)
						require.Equal(t, "turn-a", eventCodexMeta(t, event)["turnId"])
						require.Equal(t, "cmd-1", eventCodexMeta(t, event)["itemId"])
					}
					require.Equal(t, agent.StateRequiresAction, payloadOf[agent.StateUpdatePayload](t, business("")).State)
					request := payloadOf[agent.InteractionRequestedPayload](t, business(""))
					require.Equal(t, "cmd-1", request.Request.ToolCallID)
					refs = append(refs, request.Interaction)
				}
				require.Len(t, pendingInteractionEvents(t, session), len(refs))
				receipt, err := session.Answer(ctx, refs[0], agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "allow-once"})
				require.NoError(t, err)
				require.Equal(t, refs[0], receipt.Interaction)
				require.Equal(t, new(true), receipt.Acceptance.Sent)

				if !options.DisableNativeEvents {
					event := source(completed, agent.NativeEventExpanded)
					require.Equal(t, "root-turn", eventCodexMeta(t, event)["rootTurnId"])
				}
				for i, ref := range refs {
					closed := payloadOf[agent.InteractionClosedPayload](t, business(""))
					require.Equal(t, ref, closed.Interaction)
					outcome := agent.InteractionExpired
					if i == 0 {
						outcome = agent.InteractionAnswered
					}
					require.Equal(t, outcome, closed.Outcome)
				}
				terminal := business("")
				require.Equal(t, &agent.WorkEvidence{ID: "turn-a", Status: agent.WorkTerminal}, terminal.Work)
				require.Equal(t, agent.StateIdle, payloadOf[agent.StateUpdatePayload](t, terminal).State)
				require.Empty(t, pendingInteractionEvents(t, session))
				if !options.DisableNativeEvents {
					for _, frame := range resolutions {
						source(frame, agent.NativeEventConsumed)
					}
				}
				require.NoError(t, session.Close(ctx))
				_, err = stream.Next(ctx)
				require.ErrorIs(t, err, io.EOF)
			})
		}
	}
}

func requireCodexRaw(t *testing.T, event agent.Event, frame string) {
	t.Helper()
	require.NotNil(t, event.Native)
	require.Equal(t, "codex", event.Native.AgentType)
	require.JSONEq(t, strings.TrimPrefix(frame, "<"), string(event.Native.Raw))
}

func TestSessionRejectsStaleMainTurnEvents(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	frames := append([]string(nil), mockCodexInit...)
	frames = append(frames,
		`>{"id":92,"method":"thread/start","params":{"cwd":"/synthetic"}}`,
		`<{"id":92,"result":`+codexThreadStartResult("root-a")+`}`,
		`>{"id":93,"method":"turn/start","params":{"input":[{"text":"run","type":"text"}],"threadId":"root-a"}}`,
		`<{"id":93,"result":{"turn":{"id":"turn-a","items":[],"status":"inProgress"}}}`,
		codexTurnStartedFrame,
		`<{"method":"item/agentMessage/delta","params":{"threadId":"root-a","turnId":"old-turn","itemId":"old-message","delta":"stale"}}`,
		`<{"method":"item/started","params":{"threadId":"root-a","turnId":"old-turn","startedAtMs":1700000200100,"item":{"type":"commandExecution","id":"old-command","command":"false","commandActions":[],"cwd":"/synthetic","status":"inProgress"}}}`,
		`<{"method":"item/completed","params":{"threadId":"root-a","turnId":"old-turn","completedAtMs":1700000200200,"item":{"type":"commandExecution","id":"old-command","command":"false","commandActions":[],"cwd":"/synthetic","status":"completed","aggregatedOutput":"stale","exitCode":1}}}`,
		`<{"method":"turn/plan/updated","params":{"threadId":"root-a","turnId":"old-turn","plan":[{"step":"stale","status":"pending"}]}}`,
		`<{"method":"turn/started","params":{"threadId":"root-a","turn":{"id":"other-turn","items":[],"status":"inProgress","startedAt":1700000200}}}`,
		`<{"method":"turn/completed","params":{"threadId":"root-a","turn":{"id":"old-turn","items":[],"status":"completed","startedAt":1700000199,"completedAt":1700000199}}}`,
		`<{"method":"turn/completed","params":{"threadId":"root-a","turn":{"id":"turn-a","items":[],"status":"completed","startedAt":1700000200,"completedAt":1700000201}}}`,
	)
	frames = append(frames, codexCloseFrames(94, "root-a")...)
	peerSession := prepareCodexPeer(t, frames...)
	provider := newTestProvider(t, peerSession)
	t.Cleanup(func() { assert.NoError(t, provider.Stop(context.Background())) })

	_, err := provider.Start(ctx)
	require.NoError(t, err)
	session, err := provider.Open(ctx, agent.OpenOptions{Cwd: "/synthetic"})
	require.NoError(t, err)
	closeSessionOnCleanup(t, session)
	stream, err := session.Events()
	require.NoError(t, err)
	_, err = session.StartOrSteer(ctx, agent.Input{
		Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "run"}}},
	})
	require.NoError(t, err)

	require.Equal(t, agent.StateRunning, nextState(t, ctx, stream))
	for index := range 6 {
		gap := nextEvent(t, ctx, stream)
		require.NotNil(t, gap.Native)
		if index == 3 {
			require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventConsumed}, gap.Payload)
			require.Equal(t, "old-turn", eventCodexMeta(t, gap)["turnId"])
			continue
		}
		require.Equalf(t, agent.EventSessionError, gap.Type(), "stale event %d", index)
		assert.Equal(t, "stale_native_turn", sessionErrorReason(t, gap))
		assert.Equal(t, "root-a", gap.SessionID)
	}
	completed := nextStatePayload(t, ctx, stream)
	assert.Equal(t, agent.StateIdle, completed.State)
	assert.Equal(t, "completed", completed.StopReason)
}

func TestSessionPreservesChildEvidenceAndLineage(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	frames := append([]string(nil), mockCodexInit...)
	frames = append(frames,
		`>{"id":92,"method":"thread/start","params":{"cwd":"/synthetic"}}`,
		`<{"id":92,"result":`+codexThreadStartResult("root-a")+`}`,
		`>{"id":93,"method":"turn/start","params":{"input":[{"text":"delegate","type":"text"}],"threadId":"root-a"}}`,
		`<{"id":93,"result":{"turn":{"id":"turn-a","items":[],"status":"inProgress"}}}`,
		codexTurnStartedFrame,
		`<{"method":"thread/started","params":{"thread":{"id":"child-a","parentThreadId":"root-a","future":{"big":9007199254740993}}}}`,
		`<{"method":"turn/started","params":{"threadId":"child-a","turn":{"id":"turn-a","items":[],"status":"inProgress","startedAt":1700000101}}}`,
		`<{"method":"item/agentMessage/delta","params":{"threadId":"child-a","turnId":"turn-a","itemId":"child-message","delta":"child "}}`,
		`<{"method":"item/completed","params":{"threadId":"child-a","turnId":"turn-a","completedAtMs":1700000101200,"item":{"type":"agentMessage","id":"child-message","text":"child complete","phase":"final_answer"}}}`,
		`<{"method":"item/completed","params":{"threadId":"root-a","turnId":"turn-a","completedAtMs":1700000101201,"item":{"type":"agentMessage","id":"child-message","text":"root complete"}}}`,
		`<{"method":"turn/completed","params":{"threadId":"child-a","turn":{"id":"turn-a","items":[],"status":"completed","startedAt":1700000101,"completedAt":1700000102}}}`,
		`<{"method":"item/completed","params":{"threadId":"root-a","turnId":"turn-a","completedAtMs":1700000101300,"item":{"type":"collabAgentToolCall","id":"collab-root","agentsStates":{},"receiverThreadIds":["outside"],"senderThreadId":"root-a","status":"completed","tool":"sendInput"}}}`,
		`<{"method":"turn/completed","params":{"threadId":"root-a","turn":{"id":"turn-a","items":[],"status":"completed","startedAt":1700000100,"completedAt":1700000102}}}`,
	)
	frames = append(frames, codexCloseFrames(94, "root-a")...)
	peerSession := prepareCodexPeer(t, frames...)
	provider := newTestProvider(t, peerSession)
	t.Cleanup(func() { assert.NoError(t, provider.Stop(context.Background())) })

	_, err := provider.Start(ctx)
	require.NoError(t, err)
	session, err := provider.Open(ctx, agent.OpenOptions{Cwd: "/synthetic"})
	require.NoError(t, err)
	closeSessionOnCleanup(t, session)
	stream, err := session.Events()
	require.NoError(t, err)
	_, err = session.StartOrSteer(ctx, agent.Input{
		Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "delegate"}}},
	})
	require.NoError(t, err)

	require.Equal(t, agent.StateRunning, nextState(t, ctx, stream))

	threadStarted := nextEvent(t, ctx, stream)
	assert.Equal(t, agent.EventSessionNativeEvent, threadStarted.Type())
	assert.Equal(t, "root-a", threadStarted.SessionID)
	assert.Equal(t, "child-a", eventCodexMeta(t, threadStarted)["sourceThreadId"])
	assert.Equal(t, "thread/started", eventCodexMeta(t, threadStarted)["nativeType"])
	assert.Equal(t, &agent.NativeEvent{
		AgentType: "codex",
		Raw:       json.RawMessage(`{"method":"thread/started","params":{"thread":{"id":"child-a","parentThreadId":"root-a","future":{"big":9007199254740993}}}}`),
	}, threadStarted.Native)

	childTurnStarted := nextEvent(t, ctx, stream)
	assert.Equal(t, agent.EventSessionNativeEvent, childTurnStarted.Type())
	assert.Equal(t, "child-a", eventCodexMeta(t, childTurnStarted)["sourceThreadId"])
	assert.Equal(t, "root-a", eventCodexMeta(t, childTurnStarted)["parentThreadId"])
	assert.Equal(t, &agent.NativeEvent{
		AgentType: "codex",
		Raw:       json.RawMessage(`{"method":"turn/started","params":{"threadId":"child-a","turn":{"id":"turn-a","items":[],"status":"inProgress","startedAt":1700000101}}}`),
	}, childTurnStarted.Native)

	chunk := nextEvent(t, ctx, stream)
	assert.Equal(t, agent.EventAgentMessageChunk, chunk.Type())
	assert.Equal(t, "root-a", chunk.SessionID)
	assert.Equal(t, "child-message", chunk.Payload.(agent.MessageChunk).MessageID)
	assert.Equal(t, "child-a", eventCodexMeta(t, chunk)["sourceThreadId"])
	assert.Equal(t, "root-a", eventCodexMeta(t, chunk)["parentThreadId"])
	assert.Equal(t, agent.MessageChunk{
		MessageID: "child-message",
		Content:   []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "child "}}},
	}, chunk.Payload)

	message := nextEvent(t, ctx, stream)
	assert.Equal(t, agent.EventAgentMessage, message.Type())
	assert.Equal(t, "root-a", message.SessionID)
	assert.Equal(t, "child-a", eventCodexMeta(t, message)["sourceThreadId"])
	assert.Equal(t, "root-a", eventCodexMeta(t, message)["parentThreadId"])
	assert.Equal(t, agent.AgentMessage{
		MessageID: "child-message",
		Content:   []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "child complete"}}},
		Phase:     "final_answer",
	}, message.Payload)

	root := nextEvent(t, ctx, stream)
	require.Equal(t, message.Type(), root.Type())
	assert.Equal(t, &agent.WorkEvidence{ID: "turn-a", Child: true}, message.Work)
	assert.Equal(t, &agent.WorkEvidence{ID: "turn-a"}, root.Work)
	assert.Equal(t, message.Payload.(agent.AgentMessage).MessageID, root.Payload.(agent.AgentMessage).MessageID)
	assert.NotEqual(t, message.ItemID, root.ItemID)

	childTurnCompleted := nextEvent(t, ctx, stream)
	assert.Nil(t, childTurnCompleted.Work)
	assert.Equal(t, "turn-a", eventCodexMeta(t, childTurnCompleted)["turnId"])
	assert.Equal(t, agent.EventSessionNativeEvent, childTurnCompleted.Type())
	assert.Equal(t, "root-a", childTurnCompleted.SessionID)
	assert.Equal(t, "child-a", eventCodexMeta(t, childTurnCompleted)["sourceThreadId"])
	assert.Equal(t, "root-a", eventCodexMeta(t, childTurnCompleted)["parentThreadId"])
	assert.Equal(t, &agent.NativeEvent{
		AgentType: "codex",
		Raw:       json.RawMessage(`{"method":"turn/completed","params":{"threadId":"child-a","turn":{"id":"turn-a","items":[],"status":"completed","startedAt":1700000101,"completedAt":1700000102}}}`),
	}, childTurnCompleted.Native)

	collaboration := payloadOf[agent.ToolResultPayload](t, nextEvent(t, ctx, stream))
	assert.Equal(t, "collab-root", collaboration.ToolCallID)
	assert.Equal(t, agent.ToolKindOther, collaboration.Kind)
	assert.Equal(t, "sendInput", collaboration.ToolName)

	observation := nextEvent(t, ctx, stream)
	assert.Equal(t, agent.EventSessionError, observation.Type())
	assert.Equal(t, "native_observation", sessionErrorReason(t, observation))
	observationMeta := eventCodexMeta(t, observation)
	assert.Equal(t, "outside", observationMeta["threadId"])
	assert.Equal(t, "communication-target-outside-confirmed-scope", observationMeta["observationReason"])

	completed := nextEvent(t, ctx, stream)
	assert.Equal(t, &agent.WorkEvidence{ID: "turn-a", Status: agent.WorkTerminal}, completed.Work)
	encoded, err := json.Marshal(completed)
	require.NoError(t, err)
	var decoded agent.Event
	require.NoError(t, json.Unmarshal(encoded, &decoded))
	assert.Equal(t, completed.Work, decoded.Work)
	idle := payloadOf[agent.StateUpdatePayload](t, completed)
	assert.Equal(t, agent.StateIdle, idle.State)
	assert.Equal(t, "completed", idle.StopReason)
}

func TestThreadArchiveNotificationsRemainUnsupported(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	frames := interactionSessionFrames(
		`<{"method":"thread/archived","params":{"threadId":"root-a","future":null}}`,
		`<{"method":"thread/unarchived","params":{"threadId":"root-a"}}`,
		`<{"method":"turn/completed","params":{"threadId":"root-a","turn":{"id":"turn-a","items":[],"status":"completed","startedAt":1700000200,"completedAt":1700000201}}}`,
	)
	frames = append(frames, codexCloseFrames(94, "root-a")...)
	session, stream := openInteractionSession(t, ctx, frames, agent.ToolOptions{})

	submitInteractionTurn(t, ctx, session)
	require.Equal(t, agent.StateRunning, nextState(t, ctx, stream))

	archived := nextEvent(t, ctx, stream)
	require.Equal(t, agent.EventSessionNativeEvent, archived.Type())
	assert.Equal(t, &agent.NativeEvent{
		AgentType: "codex",
		Raw:       json.RawMessage(`{"method":"thread/archived","params":{"threadId":"root-a","future":null}}`),
	}, archived.Native)
	assert.Equal(t, "thread/archived", eventCodexMeta(t, archived)["nativeType"])

	unarchived := nextEvent(t, ctx, stream)
	require.Equal(t, agent.EventSessionNativeEvent, unarchived.Type())
	assert.Equal(t, &agent.NativeEvent{
		AgentType: "codex",
		Raw:       json.RawMessage(`{"method":"thread/unarchived","params":{"threadId":"root-a"}}`),
	}, unarchived.Native)
	assert.Equal(t, "thread/unarchived", eventCodexMeta(t, unarchived)["nativeType"])

	require.Equal(t, agent.StateIdle, nextState(t, ctx, stream))
}

func TestThreadNameNotificationWithoutTitleRemainsUnsupported(t *testing.T) {
	tests := []struct {
		name   string
		params string
	}{
		{name: "null title", params: `{"threadId":"root-a","threadName":null,"future":null}`},
		{name: "absent title", params: `{"threadId":"root-a"}`},
		{name: "empty title", params: `{"threadId":"root-a","threadName":""}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			raw := `{"method":"thread/name/updated","params":` + test.params + `}`
			frames := interactionSessionFrames(
				"<"+raw,
				`<{"method":"turn/completed","params":{"threadId":"root-a","turn":{"id":"turn-a","items":[],"status":"completed","startedAt":1700000200,"completedAt":1700000201}}}`,
			)
			frames = append(frames, codexCloseFrames(94, "root-a")...)
			session, stream := openInteractionSession(t, ctx, frames, agent.ToolOptions{})

			submitInteractionTurn(t, ctx, session)
			require.Equal(t, agent.StateRunning, nextState(t, ctx, stream))

			event := nextEvent(t, ctx, stream)
			require.Equal(t, agent.EventSessionNativeEvent, event.Type())
			assert.Equal(t, &agent.NativeEvent{
				AgentType: "codex",
				Raw:       json.RawMessage(raw),
			}, event.Native)
			assert.Equal(t, "thread/name/updated", eventCodexMeta(t, event)["nativeType"])
			assert.Empty(t, eventCodexMeta(t, event)["nativeSubtype"])

			require.Equal(t, agent.StateIdle, nextState(t, ctx, stream))
		})
	}
}

func nextEvent(t *testing.T, ctx context.Context, stream agent.EventStream) agent.Event {
	t.Helper()
	event, err := stream.Next(ctx)
	require.NoError(t, err)
	require.NoError(t, event.Validate())
	return event
}

func sessionErrorReason(t *testing.T, event agent.Event) string {
	t.Helper()
	return payloadOf[agent.SessionErrorPayload](t, event).Reason
}

func payloadOf[T any](t *testing.T, event agent.Event) T {
	t.Helper()
	payload, ok := event.Payload.(T)
	require.Truef(t, ok, "payload %T is not %T", event.Payload, *new(T))
	return payload
}

func eventCodexMeta(t *testing.T, event agent.Event) map[string]any {
	t.Helper()
	meta, ok := event.Meta["codex"].(map[string]any)
	require.True(t, ok)
	return meta
}
