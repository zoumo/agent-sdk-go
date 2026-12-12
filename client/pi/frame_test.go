package pi

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/pirpc"
)

func TestAdapterFrameMatchesNative(t *testing.T) {
	for name, text := range map[string]string{
		"unknown":                  `{"type":"future","value":[1,true]}`,
		"response fields on event": `{"type":"message_end","id":9,"error":{},"message":{"role":"user","content":"ok"}}`,
		"event fields on response": `{"type":"response","id":"1","command":"prompt","success":true,"message":42,"data":{"x":3}}`,
		"rejection":                `{"type":"response","id":"1","command":"prompt","success":false,"error":"bad"}`,
		"duplicate":                `{"type":"future","TYPE":"message_update","assistantMessageEvent":{"delta":"a"},"assistantMessageEvent":{"delta":"b","contentIndex":3}}`,
		"wrong delta":              `{"type":"message_update","assistantMessageEvent":{"delta":3}}`,
		"missing type":             `{"message":"x"}`,
		"bad type":                 `{"type":2,"type":"x"}`,
		"bad response":             `{"type":"response","id":23,"success":false}`,
		"incomplete response":      `{"type":"response","id":"1"}`,
		"trailing":                 `{"type":"event"}x`,
	} {
		t.Run(name, func(t *testing.T) {
			var reader pirpc.Reader
			ctx := reader.Context(t.Context())
			line := []byte(text)
			deliver := func(adapter bool) (Event, *pirpc.Fields, response, error) {
				replies := make(chan response, 1)
				s := &Session{decodeEvent: adapter, pending: map[string]chan response{"1": replies}}
				err := s.deliver(line)
				require.NoError(t, s.events.Close(nil))
				if err != nil {
					return Event{}, nil, response{}, err
				}
				select {
				case reply := <-replies:
					return Event{}, nil, reply, nil
				default:
					event, err := s.Receive(ctx)
					require.NoError(t, err)
					fields := reader.Fields
					if !adapter {
						fields = new(pirpc.Fields)
						if json.Unmarshal(event.Raw, fields) != nil {
							fields = nil
						}
					}
					return event, fields, response{}, nil
				}
			}
			native, want, reply, err := deliver(false)
			event, got, result, other := deliver(true)
			require.Equal(t, err, other)
			require.Equal(t, native, event)
			require.Equal(t, want, got)
			require.Equal(t, reply, result)
		})
	}
}

// Include native FIFO admission and receipt in both paths. The control
// decodes the same event schema on the consumer after native delivery.
func BenchmarkPiFrame(b *testing.B) {
	for name, line := range map[string][]byte{
		"preview": []byte(`{"assistantMessageEvent":{"contentIndex":0,"delta":"` + strings.Repeat("a", 2048) + `","type":"text_delta"},"type":"message_update"}`),
		"result":  []byte(`{"result":{"content":[{"text":"` + strings.Repeat("b", 8192) + `","type":"text"}]},"toolCallId":"t1","toolName":"read","type":"tool_execution_end"}`),
	} {
		for _, mode := range []string{"separate", "combined"} {
			b.Run(name+"/"+mode, func(b *testing.B) {
				combined := mode == "combined"
				s := &Session{decodeEvent: combined}
				defer s.events.Close(nil)
				var reader pirpc.Reader
				ctx := reader.Context(b.Context())
				b.ReportAllocs()
				for b.Loop() {
					if err := s.deliver(line); err != nil {
						b.Fatal(err)
					}
					event, err := s.Receive(ctx)
					if err != nil {
						b.Fatal(err)
					}
					if !combined {
						reader.Fields = new(pirpc.Fields)
						if err := json.Unmarshal(event.Raw, reader.Fields); err != nil {
							b.Fatal(err)
						}
					}
					if reader.Fields == nil {
						b.Fatal("missing event fields")
					}
				}
			})
		}
	}
}
