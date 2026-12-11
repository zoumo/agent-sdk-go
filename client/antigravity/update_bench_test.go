package antigravity

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func BenchmarkACPNotification(b *testing.B) {
	for _, size := range []int{2048, 8192} {
		params := fmt.Sprintf(`{"sessionId":"test-session","update":{"sessionUpdate":"agent_message_chunk","content":{"text":%q,"type":"text"}}}`, strings.Repeat("a", size))
		raw := json.RawMessage(`{"jsonrpc":"2.0","method":"session/update","params":` + params + `}`)
		b.Run(fmt.Sprintf("bytes=%d", size), func(b *testing.B) {
			frames := newGatedFrames()
			client, err := Connect(frames, ConnectionOptions{})
			require.NoError(b, err)
			b.Cleanup(func() { require.NoError(b, client.Close()) })
			ctx := b.Context()
			b.ReportAllocs()
			for b.Loop() {
				select {
				case frames.in <- raw:
				case <-client.Done():
					b.Fatal(client.Err())
				}
				event, err := client.Receive(ctx)
				if err != nil || event.Update == nil || len(event.Update.Content) < size {
					b.Fatal("missing update", err)
				}
			}
		})
	}
}
