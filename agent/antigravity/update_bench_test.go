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
	}{
		{"chunk", `{"sessionUpdate":"agent_message_chunk","content":{"text":"%s","type":"text"}}`, 2048},
		{"result", `{"sessionUpdate":"tool_call","toolCallId":"read1","title":"read","kind":"read","status":"completed","content":[{"type":"content","content":{"text":"%s","type":"text"}}]}`, 8192},
	} {
		b.Run(tc.name, func(b *testing.B) {
			envelope := eventenvelope.Envelope{SessionID: "test-session"}
			s := session{envelope: envelope, nativeEvents: eventenvelope.NativeSource{Envelope: envelope, AgentType: "antigravity"}, tools: make(map[string]toolIdentity), stream: eventstream.New(eventstream.Hooks{})}
			b.Cleanup(func() { s.stream.ObservationEnded(nil); <-s.stream.Done() })
			r, err := s.Events()
			require.NoError(b, err)
			raw := json.RawMessage(fmt.Sprintf(tc.format, strings.Repeat("a", tc.size)))
			u := native.SessionUpdate{Payload: raw}
			require.NoError(b, json.Unmarshal(raw, &u))
			ctx := b.Context()
			b.ReportAllocs()
			for b.Loop() {
				if err := s.projectUpdate(&u, raw); err != nil {
					b.Fatal(err)
				}
				ev, err := r.Next(ctx)
				if err != nil {
					b.Fatal(err)
				}
				switch ev.Payload.(type) {
				case agent.MessageChunk, agent.ToolResultPayload:
				default:
					b.Fatalf("unexpected payload %T", ev.Payload)
				}
			}
		})
	}
}
