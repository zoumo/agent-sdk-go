package agentcodex_test

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/metric"
	metricnoop "go.opentelemetry.io/otel/metric/noop"

	"github.com/zoumo/agent-sdk-go/agent"
	agentcodex "github.com/zoumo/agent-sdk-go/agent/codex"
	codextypes "github.com/zoumo/agent-sdk-go/client/codex/types"
)

func TestSessionSubmitsTextAndDeliversMinimalOrderedEvents(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	frames := append([]string(nil), mockCodexInit...)
	frames = append(frames,
		`>{"id":92,"method":"thread/start","params":{"cwd":"/synthetic"}}`,
		`<{"id":92,"result":`+codexThreadStartResult("root-a")+`}`,
		`>{"id":93,"method":"turn/start","params":{"input":[{"text":"hello","type":"text"}],"threadId":"root-a"}}`,
		`<{"id":93,"result":{"turn":{"id":"turn-a","items":[],"status":"inProgress"}}}`,
		`>{"id":94,"method":"turn/start","params":{"input":[{"text":"overlap","type":"text"}],"threadId":"root-a"}}`,
		`<{"id":94,"result":{"turn":{"id":"turn-a","items":[],"status":"inProgress"}}}`,
		`<{"method":"turn/started","params":{"threadId":"root-a","turn":{"id":"turn-a","items":[],"status":"inProgress","startedAt":1700000000,"future":true}},"futureEnvelope":1}`,
		`<{"method":"item/agentMessage/delta","params":{"threadId":"root-a","turnId":"turn-a","itemId":"item-a","delta":"hello","future":null}}`,
		`<{"method":"item/completed","params":{"threadId":"root-a","turnId":"turn-a","completedAtMs":1700000000123,"item":{"type":"agentMessage","id":"item-a","text":"hello","phase":"final_answer","future":{"big":9007199254740993}},"future":true}}`,
		`<{"method":"turn/completed","params":{"threadId":"root-a","turn":{"id":"turn-a","items":[],"status":"completed","startedAt":1700000000,"completedAt":1700000001,"future":null}}}`,
		`>{"id":95,"method":"thread/unsubscribe","params":{"threadId":"root-a"}}`,
		`<{"id":95,"result":{"status":"unsubscribed"}}`,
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
	canceled, cancelWait := context.WithCancel(ctx)
	cancelWait()
	_, err = stream.Next(canceled)
	require.ErrorIs(t, err, context.Canceled)
	probe, cancelProbe := context.WithCancel(t.Context())
	cancelProbe()
	require.ErrorIs(t, session.Wait(probe), context.Canceled)

	receipt, err := session.StartOrSteer(ctx, agent.Input{
		Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "hello"}}},
	})
	require.NoError(t, err)
	assert.Equal(t, agent.InputAppliedNewWork, receipt.Result)
	assert.Equal(t, "turn-a", receipt.Submission)
	require.NotNil(t, receipt.Acceptance.Sent)
	require.NotNil(t, receipt.Acceptance.NativeAccepted)
	assert.True(t, *receipt.Acceptance.Sent)
	assert.True(t, *receipt.Acceptance.NativeAccepted)
	overlap, err := session.StartOrSteer(ctx, agent.Input{
		Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "overlap"}}},
	})
	require.NoError(t, err)
	assert.Equal(t, agent.InputAppliedCurrentWork, overlap.Result)
	assert.Equal(t, receipt.Submission, overlap.Submission)

	events := make([]agent.Event, 0, 4)
	for range 4 {
		event, nextErr := stream.Next(ctx)
		require.NoError(t, nextErr)
		require.NoError(t, event.Validate())
		assert.Equal(t, "root-a", event.SessionID)
		events = append(events, event)
	}

	assert.Equal(t, agent.EventSessionStateUpdate, events[0].Type())
	running := agent.StateRunning
	assert.Equal(t, agent.StateUpdatePayload{PreviousState: agent.StateUnknown, SessionStatus: agent.SessionStatus{State: running, Background: []agent.BackgroundWork{}}}, events[0].Payload)
	assert.Equal(t, time.Unix(1700000000, 0).UTC(), events[0].Time)
	assert.Contains(t, rawCodexEvent(t, events[0]), `"future":true`)

	assert.Equal(t, agent.EventAgentMessageChunk, events[1].Type())
	assert.NotEqual(t, events[2].ItemID, events[1].ItemID)
	assert.Equal(t, agent.MessageChunk{
		MessageID: "item-a",
		Content:   []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "hello"}}},
	}, events[1].Payload)
	assert.Contains(t, rawCodexEvent(t, events[1]), `"future":null`)

	assert.Equal(t, agent.EventAgentMessage, events[2].Type())
	assert.Equal(t, "item-a", events[2].Meta["codex"].(map[string]any)["itemId"])
	assert.Equal(t, agent.AgentMessage{
		MessageID: "item-a",
		Content:   []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "hello"}}},
		Phase:     "final_answer",
	}, events[2].Payload)
	assert.Equal(t, time.UnixMilli(1700000000123).UTC(), events[2].Time)
	assert.Contains(t, rawCodexEvent(t, events[2]), `"big":9007199254740993`)

	assert.Equal(t, agent.EventSessionStateUpdate, events[3].Type())
	idle := agent.StateIdle
	assert.Equal(t, agent.StateUpdatePayload{
		PreviousState: running,
		SessionStatus: agent.SessionStatus{State: idle, Background: []agent.BackgroundWork{}},
		StopReason:    "completed",
	}, events[3].Payload)
	assert.Equal(t, time.Unix(1700000001, 0).UTC(), events[3].Time)

	require.NoError(t, session.Close(ctx))
	_, err = stream.Next(ctx)
	require.ErrorIs(t, err, io.EOF)
}

func TestSessionCloseDrainsAcceptedEventsBeforeEOF(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	frames := append([]string(nil), mockCodexInit...)
	frames = append(frames,
		`>{"id":92,"method":"thread/start","params":{"cwd":"/synthetic"}}`,
		`<{"id":92,"result":`+codexThreadStartResult("root-a")+`}`,
		`<{"method":"item/agentMessage/delta","params":{"threadId":"root-a","turnId":"turn-a","itemId":"item-a","delta":"drained"}}`,
		`>{"id":93,"method":"thread/unsubscribe","params":{"threadId":"root-a"}}`,
		`<{"id":93,"result":{"status":"unsubscribed"}}`,
	)
	peerSession := prepareCodexPeer(t, frames...)
	published := make(chan struct{}, 1)
	provider := newTestProviderWithWrappers(t, peerSession, codextypes.InitializeParams{
		ClientInfo: codextypes.ClientInfo{Name: "agent-codex-test", Version: "1"},
		Capabilities: codextypes.Some(codextypes.InitializeCapabilities{
			ExperimentalAPI: codextypes.Some(true),
		}),
	}, testStreamWrappers{configure: func(config *agentcodex.Config) {
		config.MeterProvider = eventPublicationMeterProvider{published: published}
	}})
	t.Cleanup(func() { assert.NoError(t, provider.Stop(context.Background())) })

	_, err := provider.Start(ctx)
	require.NoError(t, err)
	session, err := provider.Open(ctx, agent.OpenOptions{Cwd: "/synthetic"})
	require.NoError(t, err)
	closeSessionOnCleanup(t, session)
	stream, err := session.Events()
	require.NoError(t, err)
	// A native frame following the Open response may still be in transit.
	// Publication signals queue admission without reading the pending event.
	select {
	case <-published:
	case <-ctx.Done():
		require.NoError(t, ctx.Err(), "waiting for the message chunk to be queued")
	}
	require.NoError(t, session.Close(ctx))

	event, err := stream.Next(ctx)
	require.NoError(t, err)
	assert.Equal(t, agent.EventAgentMessageChunk, event.Type())
	assert.Equal(t, "root-a", event.SessionID)
	assert.Equal(t, agent.MessageChunk{
		MessageID: "item-a",
		Content:   []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "drained"}}},
	}, event.Payload)
	_, err = stream.Next(ctx)
	require.ErrorIs(t, err, io.EOF)
}

type eventPublicationMeterProvider struct {
	metricnoop.MeterProvider
	published chan<- struct{}
}

func (p eventPublicationMeterProvider) Meter(string, ...metric.MeterOption) metric.Meter {
	return eventPublicationMeter{published: p.published}
}

type eventPublicationMeter struct {
	metricnoop.Meter
	published chan<- struct{}
}

func (m eventPublicationMeter) Int64Counter(name string, options ...metric.Int64CounterOption) (metric.Int64Counter, error) {
	if name == "agent.sdk.event.published" {
		return eventPublicationCounter{published: m.published}, nil
	}
	return m.Meter.Int64Counter(name, options...)
}

type eventPublicationCounter struct {
	metricnoop.Int64Counter
	published chan<- struct{}
}

func (c eventPublicationCounter) Add(_ context.Context, _ int64, options ...metric.AddOption) {
	attrs := metric.NewAddConfig(options).Attributes()
	kind, _ := attrs.Value("event.type")
	if kind.AsString() == string(agent.EventAgentMessageChunk) {
		select {
		case c.published <- struct{}{}:
		default:
		}
	}
}

func rawCodexEvent(t *testing.T, event agent.Event) string {
	t.Helper()
	codexMeta, ok := event.Meta["codex"].(map[string]any)
	require.True(t, ok)
	require.NotContains(t, codexMeta, "raw")
	require.NotNil(t, event.Native)
	return string(event.Native.Raw)
}
