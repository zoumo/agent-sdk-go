// SPDX-License-Identifier: Apache-2.0

package types

import (
	"strings"
	"testing"
)

func BenchmarkParseEvent(b *testing.B) {
	benchmarkParser(b, ParseEvent)
}

func BenchmarkParseCandidate(b *testing.B) {
	benchmarkParser(b, parseCandidate)
}

func benchmarkParser(b *testing.B, parse func([]byte) (Event, error)) {
	const envelope = `,"session_id":"00000000-0000-4000-8000-000000000001","uuid":"20000000-0000-4000-8000-000000000001"}`
	for _, tc := range []struct{ name, frame string }{
		{"Delta", `{"event":{"delta":{"text":"` + strings.Repeat("a", 2048) + `","type":"text_delta"},"index":0,"type":"content_block_delta"},"type":"stream_event"` + envelope},
		{"ToolUse", `{"message":{"content":[{"apiBlockIndex":0,"id":"t","input":{"file_path":"synthetic.txt"},"name":"Read","type":"tool_use"}],"id":"m"},"type":"assistant"` + envelope},
		{"ToolResult", `{"message":{"content":[{"content":"` + strings.Repeat("a", 8192) + `","is_error":false,"tool_use_id":"t","type":"tool_result"}]},"type":"user"` + envelope},
	} {
		b.Run(tc.name, func(b *testing.B) {
			frame := []byte(tc.frame)
			b.ReportAllocs()
			for b.Loop() {
				if _, err := parse(frame); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
