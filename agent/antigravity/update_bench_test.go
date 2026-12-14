package antigravity

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventenvelope"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventstream"
	native "github.com/zoumo/agent-sdk-go/client/antigravity"
)

func BenchmarkACPProjectUpdate(b *testing.B) {
	for _, tc := range []struct {
		name, format string
		size         int
		kind         agent.EventType
	}{
		{"chunk", `{"sessionUpdate":"agent_message_chunk","content":{"text":"%s","type":"text"}}`, 2048, agent.EventAgentMessageChunk},
		{"result", `{"sessionUpdate":"tool_call","toolCallId":"read1","title":"read","kind":"read","status":"completed","content":[{"type":"content","content":{"text":"%s","type":"text"}}]}`, 8192, agent.EventAgentToolResult},
	} {
		raw := json.RawMessage(fmt.Sprintf(tc.format, strings.Repeat("a", tc.size)))
		update := native.SessionUpdate{Payload: raw}
		require.NoError(b, json.Unmarshal(raw, &update))
		b.Run(tc.name+"/native_enabled", func(b *testing.B) {
			benchmarkACPUpdate(b, &update, raw, tc.kind, false)
		})
		b.Run(tc.name+"/native_disabled", func(b *testing.B) {
			benchmarkACPUpdate(b, &update, raw, tc.kind, true)
		})
	}
}

func benchmarkACPUpdate(b *testing.B, update *native.SessionUpdate, raw json.RawMessage, kind agent.EventType, disabled bool) {
	envelope := eventenvelope.Envelope{SessionID: "test-session"}
	s := session{
		envelope: envelope, nativeEvents: eventenvelope.NativeSource{Envelope: envelope, AgentType: "antigravity", Disabled: disabled},
		tools: make(map[string]toolIdentity), stream: eventstream.New(eventstream.Hooks{}),
	}
	b.Cleanup(func() { s.stream.ObservationEnded(nil); <-s.stream.Done() })
	r, err := s.Events()
	require.NoError(b, err)
	ctx := b.Context()
	b.ReportAllocs()
	for b.Loop() {
		if err := s.projectUpdate(update, raw); err != nil {
			b.Fatal(err)
		}
		ev, err := r.Next(ctx)
		if err != nil {
			b.Fatal(err)
		}
		if ev.Type() != kind || (ev.Native == nil) != disabled {
			b.Fatalf("unexpected event %s with native=%t", ev.Type(), ev.Native != nil)
		}
	}
	b.ReportMetric(1, "events/op")
}
