package eventenvelope_test

import (
	"errors"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventenvelope"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventstream"
)

func TestNativeBatchDelivery(t *testing.T) {
	for _, mode := range []struct {
		name     string
		disabled bool
	}{
		{name: "default"},
		{name: "disabled", disabled: true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			ctx := t.Context()
			gaps := 0
			source := eventenvelope.NativeSource{
				Envelope:  eventenvelope.Envelope{SessionID: "s1"},
				AgentType: "test-agent",
				Disabled:  mode.disabled,
				ReportGap: func(sessionID string, _ map[string]any) {
					assert.Equal(t, "s1", sessionID)
					gaps++
				},
			}
			stream := eventstream.New(eventstream.Hooks{})
			reader, err := stream.Claim()
			require.NoError(t, err)
			event := func(message string) agent.Event {
				t.Helper()
				ev, err := source.Event("", agent.SessionErrorPayload{Message: message}, time.Time{}, nil)
				require.NoError(t, err)
				return ev
			}
			publish := func(raw []byte, projected ...agent.Event) {
				t.Helper()
				batch, err := source.Batch(raw, projected)
				require.NoError(t, err)
				require.NoError(t, stream.Publish(batch))
				// A native reader can reuse the same backing buffer at each receive.
				clear(raw)
			}
			gap := eventenvelope.NativeGap(time.Time{}, nil)
			publish([]byte(`{"type":"A","future":[null,9007199254740993]}`), event("a"))
			publish([]byte(`{"type":"B"}`), event("b1"), event("b2"))
			publish([]byte(`{"type":"C"}`))
			publish([]byte(`{"type":"D"}`), gap)
			publish(nil, event("synthetic"))
			publish([]byte(`{"type":"D"}`), event("partial"), gap, gap, event("rest"))

			terminal := errors.New("native observation ended")
			stream.ObservationEnded(terminal)
			<-stream.Done()

			var raw []string
			var order []string
			for {
				event, err := reader.Next(ctx)
				if err != nil {
					require.ErrorIs(t, err, terminal)
					require.NotErrorIs(t, err, io.EOF)
					break
				}
				require.NoError(t, event.Validate())
				if event.Native != nil {
					require.Equal(t, "test-agent", event.Native.AgentType)
					raw = append(raw, string(event.Native.Raw))
				}
				switch payload := event.Payload.(type) {
				case agent.NativeEventPayload:
					order = append(order, string(payload.Reason))
				case agent.SessionErrorPayload:
					order = append(order, payload.Message)
				}
			}
			assert.Equal(t, 2, gaps, "a partial conversion can have multiple gaps in one frame")
			if mode.disabled {
				assert.Empty(t, raw)
				assert.Equal(t, []string{"a", "b1", "b2", "synthetic", "partial", "rest"}, order)
			} else {
				assert.Equal(t, []string{"a", "expanded", "b1", "b2", "consumed", "unsupported", "synthetic", "unsupported", "partial", "rest"}, order)
				assert.Equal(t, []string{`{"type":"A","future":[null,9007199254740993]}`, `{"type":"B"}`, `{"type":"C"}`, `{"type":"D"}`, `{"type":"D"}`}, raw)
			}
		})
	}
}
