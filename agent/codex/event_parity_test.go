package agentcodex_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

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
		agent.EventSessionUnsupportedNativeEvent,
		agent.EventAgentToolCallChunk,
		agent.EventAgentToolCallChunk,
		agent.EventAgentToolCall,
		agent.EventAgentToolResult,
		agent.EventAgentToolCall,
		agent.EventAgentToolResult,
		agent.EventAgentThinking,
		agent.EventAgentMessage,
		agent.EventSessionInfoUpdate,
		agent.EventSessionUsageUpdate,
		agent.EventSessionError,
		agent.EventSessionUnsupportedNativeEvent,
		agent.EventSessionUnsupportedNativeEvent,
		agent.EventSessionUnsupportedNativeEvent,
		agent.EventSessionUnsupportedNativeEvent,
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
	}, events[6].Payload)
	assert.Equal(t, agent.ToolChunkPayload{
		ToolCallID: "file",
		Content:    []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "patch"}}},
	}, events[7].Payload)

	call := payloadOf[agent.ToolCallPayload](t, events[8])
	assert.Equal(t, "cmd", call.ToolCallID)
	assert.Equal(t, agent.ToolKindExecute, call.Kind)
	assert.Equal(t, "commandExecution", call.ToolName)
	assert.Equal(t, agent.ToolProviderAgent, call.Provider)
	assert.Equal(t, "echo hello", call.Title)
	assert.Equal(t, "in_progress", call.Status)
	rawInput, ok := call.RawInput.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "echo hello", rawInput["command"])

	result := payloadOf[agent.ToolResultPayload](t, events[9])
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

	fileResult := payloadOf[agent.ToolResultPayload](t, events[11])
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
	}, events[12].Payload)
	assert.Equal(t, agent.AgentMessage{
		MessageID: "agent",
		Content:   []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "answer complete"}}},
		Phase:     "final_answer",
	}, events[13].Payload)
	assert.Equal(t, agent.InfoUpdatePayload{Title: new("Synthetic title")}, events[14].Payload)
	usage := payloadOf[agent.UsageUpdatePayload](t, events[15])
	require.NotNil(t, usage.Context)
	assert.Equal(t, events[15].Time, usage.Context.ObservedAt)
	assert.Equal(t, agent.ContextUsageAvailable, usage.Context.State)
	assert.Equal(t, int64(15), *usage.Context.UsedTokens)
	assert.Nil(t, usage.Context.WindowTokens)
	require.NotNil(t, usage.Totals)
	assert.Equal(t, agent.UsageScopeSession, usage.Totals.Scope)
	assert.Equal(t, agent.UsageCoverageMain, usage.Totals.Coverage)
	assert.Equal(t, int64(99), *usage.Totals.TotalTokens)
	assert.Nil(t, usage.Totals.Cost)
	assert.Nil(t, usage.Turn)

	assert.Equal(t, agent.UnsupportedNativeEventPayload{
		AgentType: "codex",
		Raw:       json.RawMessage(`{"method":"item/reasoning/summaryPartAdded","params":{"threadId":"root-a","turnId":"turn-a","itemId":"reason","future":null,"big":9007199254740993}}`),
	}, events[5].Payload)
	assert.Equal(t, "item/reasoning/summaryPartAdded", eventCodexMeta(t, events[5])["nativeType"])
	assert.Empty(t, eventCodexMeta(t, events[5])["nativeSubtype"])
	assert.Equal(t, "config_options_unsupported", sessionErrorReason(t, events[16]))
	assert.Equal(t, agent.UnsupportedNativeEventPayload{
		AgentType: "codex",
		Raw:       json.RawMessage(`{"method":"thread/archived","params":{"threadId":"root-a","future":null}}`),
	}, events[17].Payload)
	assert.Equal(t, "thread/archived", eventCodexMeta(t, events[17])["nativeType"])
	assert.Equal(t, agent.UnsupportedNativeEventPayload{
		AgentType: "codex",
		Raw:       json.RawMessage(`{"method":"item/started","params":{"threadId":"root-a","turnId":"turn-a","startedAtMs":1700000100800,"item":{"type":"futureTool","id":"future","payload":7}}}`),
	}, events[18].Payload)
	assert.Empty(t, events[18].ItemID)
	assert.Equal(t, "future", eventCodexMeta(t, events[18])["itemId"])
	assert.Equal(t, agent.UnsupportedNativeEventPayload{
		AgentType: "codex",
		Raw:       json.RawMessage(`{"method":"future/notification","params":{"threadId":"root-a"}}`),
	}, events[19].Payload)
	assert.Equal(t, agent.UnsupportedNativeEventPayload{
		AgentType: "codex",
		Raw:       json.RawMessage(`{"method":"item/completed","params":{"threadId":"root-a","turnId":"turn-a","completedAtMs":1700000100900,"item":{"type":"userMessage","id":"image-input","content":[{"type":"text","text":"partial"},{"type":"image","url":"https://example.test/image"}]}}}`),
	}, events[20].Payload)
	assert.NotContains(t, eventCodexMeta(t, events[20]), "raw")
	assert.Empty(t, events[20].ItemID)
	assert.Equal(t, "image-input", eventCodexMeta(t, events[20])["itemId"])
	assert.Equal(t, "native_error", sessionErrorReason(t, events[21]))

	idle := agent.StateIdle
	assert.Equal(t, agent.StateUpdatePayload{
		PreviousState: agent.StateRunning,
		State:         &idle,
		StopReason:    "completed",
	}, events[22].Payload)
	assert.Contains(t, rawCodexEvent(t, events[22]), `"rootTurnId":"root-turn"`)
	assert.Contains(t, rawCodexEvent(t, events[13]), `"big":9007199254740993`)
	require.NoError(t, session.Close(ctx))
	require.NoError(t, session.Wait(ctx))
	assertPublishedCodexEvents(t, ctx, reader, wantTypes)
	require.Len(t, recorder.Ended(), 9) // Four operation spans and five diagnostic spans.
	var diagnosticAttrs [][]attribute.KeyValue
	for _, span := range recorder.Ended() {
		if span.Name() == "agent.unsupported_native_event" {
			assert.False(t, span.Parent().IsValid())
			diagnosticAttrs = append(diagnosticAttrs, span.Attributes())
		}
	}
	require.Len(t, diagnosticAttrs, 5)
	for _, attrs := range diagnosticAttrs {
		assert.Contains(t, attrs, attribute.String("provider", "codex"))
		assert.Contains(t, attrs, attribute.String("session.id", session.ID()))
	}
	assert.Len(t, diagnosticAttrs[0], 4)
	assert.Contains(t, diagnosticAttrs[0], attribute.String("native.method", "item/reasoning/summaryPartAdded"))
	assert.Contains(t, diagnosticAttrs[0], attribute.String("native.type", "item/reasoning/summaryPartAdded"))
	assert.Len(t, diagnosticAttrs[1], 4)
	assert.Contains(t, diagnosticAttrs[1], attribute.String("native.method", "thread/archived"))
	assert.Contains(t, diagnosticAttrs[1], attribute.String("native.type", "thread/archived"))
	assert.Len(t, diagnosticAttrs[2], 4)
	assert.Contains(t, diagnosticAttrs[2], attribute.String("native.method", "item/started"))
	assert.Contains(t, diagnosticAttrs[2], attribute.String("native.type", "futureTool"))
	assert.Len(t, diagnosticAttrs[3], 4)
	assert.Contains(t, diagnosticAttrs[3], attribute.String("native.method", "future/notification"))
	assert.Contains(t, diagnosticAttrs[3], attribute.String("native.type", "future/notification"))
	assert.Len(t, diagnosticAttrs[4], 5)
	assert.Contains(t, diagnosticAttrs[4], attribute.String("native.method", "item/completed"))
	assert.Contains(t, diagnosticAttrs[4], attribute.String("native.type", "userMessage"))
	assert.Contains(t, diagnosticAttrs[4], attribute.String("native.subtype", "image"))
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
		State:         &requiresAction,
	}, active.Payload)
	idle := nextEvent(t, ctx, stream)
	require.Equal(t, agent.EventSessionStateUpdate, idle.Type())
	idleState := agent.StateIdle
	assert.Equal(t, agent.StateUpdatePayload{
		PreviousState: requiresAction,
		State:         &idleState,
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
	require.NotNil(t, running.State)
	assert.Equal(t, agent.StateRunning, *running.State)
	idleFromStatus := nextStatePayload(t, ctx, stream)
	require.NotNil(t, idleFromStatus.State)
	assert.Equal(t, agent.StateIdle, *idleFromStatus.State)

	completed := nextStatePayload(t, ctx, stream)
	require.NotNil(t, completed.State)
	assert.Equal(t, agent.StateIdle, completed.PreviousState)
	assert.Equal(t, agent.StateIdle, *completed.State)
	assert.Equal(t, "completed", completed.StopReason)
}

func TestSessionRejectsUnrelatedTurnAfterIdleObservation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	frames := append([]string(nil), mockCodexInit...)
	frames = append(frames,
		`>{"id":92,"method":"thread/start","params":{"cwd":"/synthetic"}}`,
		`<{"id":92,"result":`+codexThreadStartResult("root-a")+`}`,
		`>{"id":93,"method":"turn/start","params":{"input":[{"text":"run","type":"text"}],"threadId":"root-a"}}`,
		`<{"id":93,"result":{"turn":{"id":"turn-a","items":[],"status":"inProgress"}}}`,
		codexTurnStartedFrame,
		`<{"method":"thread/status/changed","params":{"threadId":"root-a","status":{"type":"idle"}}}`,
		`<{"method":"item/agentMessage/delta","params":{"threadId":"root-a","turnId":"other-turn","itemId":"other-item","delta":"unrelated"}}`,
		`<{"method":"turn/started","params":{"threadId":"root-a","turn":{"id":"other-turn","items":[],"status":"inProgress","startedAt":1700000201}}}`,
		`<{"method":"turn/completed","params":{"threadId":"root-a","turn":{"id":"turn-a","items":[],"status":"completed","startedAt":1700000200,"completedAt":1700000202}}}`,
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
	require.Equal(t, agent.StateIdle, nextState(t, ctx, stream))
	for index := range 2 {
		gap := nextEvent(t, ctx, stream)
		require.Equalf(t, agent.EventSessionError, gap.Type(), "unrelated event %d", index)
		assert.Equal(t, "stale_native_turn", sessionErrorReason(t, gap))
	}
	completed := nextStatePayload(t, ctx, stream)
	require.NotNil(t, completed.State)
	assert.Equal(t, agent.StateIdle, *completed.State)
	assert.Equal(t, "completed", completed.StopReason)
}

func TestSessionIgnoresCodexPlanNotifications(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	frames := interactionSessionFrames(
		`<{"method":"item/started","params":{"threadId":"root-a","turnId":"turn-a","startedAtMs":1700000300100,"item":{"type":"plan","id":"plan-item","text":"not authoritative yet"}}}`,
		`<{"method":"item/plan/delta","params":{"threadId":"root-a","turnId":"turn-a","itemId":"plan-item","delta":"draft"}}`,
		`<{"method":"item/completed","params":{"threadId":"root-a","turnId":"turn-a","completedAtMs":1700000300200,"item":{"type":"plan","id":"plan-item","text":"authoritative plan text"}}}`,
		`<{"method":"turn/plan/updated","params":{"threadId":"root-a","turnId":"turn-a","explanation":"working","plan":[{"step":"inspect","status":"completed"},{"step":"change","status":"inProgress"}]}}`,
		`<{"method":"turn/completed","params":{"threadId":"root-a","turn":{"id":"turn-a","items":[],"status":"completed","startedAt":1700000300,"completedAt":1700000302}}}`,
	)
	frames = append(frames, codexCloseFrames(94, "root-a")...)
	session, stream := openInteractionSession(t, ctx, frames, agent.ToolOptions{})

	submitInteractionTurn(t, ctx, session)
	require.Equal(t, agent.StateRunning, nextState(t, ctx, stream))
	require.Equal(t, agent.StateIdle, nextState(t, ctx, stream))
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
	for index := range 5 {
		gap := nextEvent(t, ctx, stream)
		require.Equalf(t, agent.EventSessionError, gap.Type(), "stale event %d", index)
		assert.Equal(t, "stale_native_turn", sessionErrorReason(t, gap))
		assert.Equal(t, "root-a", gap.SessionID)
	}
	completed := nextStatePayload(t, ctx, stream)
	require.NotNil(t, completed.State)
	assert.Equal(t, agent.StateIdle, *completed.State)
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
	assert.Equal(t, agent.EventSessionUnsupportedNativeEvent, threadStarted.Type())
	assert.Equal(t, "root-a", threadStarted.SessionID)
	assert.Equal(t, "child-a", eventCodexMeta(t, threadStarted)["sourceThreadId"])
	assert.Equal(t, "thread/started", eventCodexMeta(t, threadStarted)["nativeType"])
	assert.Equal(t, agent.UnsupportedNativeEventPayload{
		AgentType: "codex",
		Raw:       json.RawMessage(`{"method":"thread/started","params":{"thread":{"id":"child-a","parentThreadId":"root-a","future":{"big":9007199254740993}}}}`),
	}, threadStarted.Payload)

	childTurnStarted := nextEvent(t, ctx, stream)
	assert.Equal(t, agent.EventSessionUnsupportedNativeEvent, childTurnStarted.Type())
	assert.Equal(t, "child-a", eventCodexMeta(t, childTurnStarted)["sourceThreadId"])
	assert.Equal(t, "root-a", eventCodexMeta(t, childTurnStarted)["parentThreadId"])
	assert.Equal(t, agent.UnsupportedNativeEventPayload{
		AgentType: "codex",
		Raw:       json.RawMessage(`{"method":"turn/started","params":{"threadId":"child-a","turn":{"id":"turn-a","items":[],"status":"inProgress","startedAt":1700000101}}}`),
	}, childTurnStarted.Payload)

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
	assert.Equal(t, &agent.WorkEvidence{ID: "turn-a", Child: true}, childTurnCompleted.Work)
	assert.Equal(t, agent.EventSessionUnsupportedNativeEvent, childTurnCompleted.Type())
	assert.Equal(t, "root-a", childTurnCompleted.SessionID)
	assert.Equal(t, "child-a", eventCodexMeta(t, childTurnCompleted)["sourceThreadId"])
	assert.Equal(t, "root-a", eventCodexMeta(t, childTurnCompleted)["parentThreadId"])
	assert.Equal(t, agent.UnsupportedNativeEventPayload{
		AgentType: "codex",
		Raw:       json.RawMessage(`{"method":"turn/completed","params":{"threadId":"child-a","turn":{"id":"turn-a","items":[],"status":"completed","startedAt":1700000101,"completedAt":1700000102}}}`),
	}, childTurnCompleted.Payload)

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
	require.NotNil(t, idle.State)
	assert.Equal(t, agent.StateIdle, *idle.State)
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
	require.Equal(t, agent.EventSessionUnsupportedNativeEvent, archived.Type())
	assert.Equal(t, agent.UnsupportedNativeEventPayload{
		AgentType: "codex",
		Raw:       json.RawMessage(`{"method":"thread/archived","params":{"threadId":"root-a","future":null}}`),
	}, archived.Payload)
	assert.Equal(t, "thread/archived", eventCodexMeta(t, archived)["nativeType"])

	unarchived := nextEvent(t, ctx, stream)
	require.Equal(t, agent.EventSessionUnsupportedNativeEvent, unarchived.Type())
	assert.Equal(t, agent.UnsupportedNativeEventPayload{
		AgentType: "codex",
		Raw:       json.RawMessage(`{"method":"thread/unarchived","params":{"threadId":"root-a"}}`),
	}, unarchived.Payload)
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
			require.Equal(t, agent.EventSessionUnsupportedNativeEvent, event.Type())
			assert.Equal(t, agent.UnsupportedNativeEventPayload{
				AgentType: "codex",
				Raw:       json.RawMessage(raw),
			}, event.Payload)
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
