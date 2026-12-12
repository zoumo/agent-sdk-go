// SPDX-License-Identifier: Apache-2.0

package types

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	deltaFrame   = "  " + `{"type":"stream_event","event" : { "type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"\uD83D\uDE00"} }, "parent_tool_use_id":"t","agent_id":"a","uuid":"u"}` + "\n"
	messageFrame = `{"type":"assistant","message" : { "id":"m","usage":null,"content" : [
		{"type":"text","text":"\u4e2d"},  {"type":"tool_use","input":{"n":1e10},"name":"Read","id":"t"},
		{"type":"tool_result","tool_use_id":"t","is_error":true,"content":"done"} ] }}`
)

func TestStreamAndMessageRawOwnership(t *testing.T) {
	for _, tc := range []struct {
		name  string
		parse func([]byte) (Event, error)
	}{
		{"public", ParseEvent},
		{"candidate", parseCandidate},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkRawOwnership(t, tc.parse)
		})
	}
}

func checkRawOwnership(t *testing.T, parse func([]byte) (Event, error)) {
	t.Helper()
	frame := []byte(deltaFrame)
	event, err := parse(frame)
	require.NoError(t, err)
	clear(frame)
	require.True(t, bytes.Equal([]byte(deltaFrame), event.Raw))
	require.NotNil(t, event.Stream)
	*event.ParentToolUseID = "changed"
	require.Equal(t, "t", *event.Stream.ParentToolUseID)
	clear(event.Raw)
	require.True(t, bytes.Equal([]byte(`{ "type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"\uD83D\uDE00"} }`), event.Stream.Event))
	clear(event.Stream.Event)
	require.True(t, bytes.Equal([]byte(`{"type":"text_delta","text":"\uD83D\uDE00"}`), event.Stream.Delta.Delta))

	frame = []byte(messageFrame)
	event, err = parse(frame)
	require.NoError(t, err)
	clear(frame)
	require.True(t, bytes.Equal([]byte(messageFrame), event.Raw))
	m := event.Assistant
	require.NotNil(t, m)
	b := m.Content.Blocks[2]
	for _, raw := range [][]byte{event.Raw, m.Raw, m.Content.Raw, b.Raw, b.ToolResult.Raw, b.ToolResult.Content} {
		require.Contains(t, string(raw), `"done"`)
		clear(raw)
	}
}

func FuzzParseEvent(f *testing.F) {
	for _, frame := range []string{
		deltaFrame, messageFrame,
		`{"type":"stream_event","event":{"type":"future","delta":{"x":1,"\u0078":2}}}`,
		`{"type":"stream_event","event":{"index":null,"delta":null,"content_block":null},"Type":"user","parent_tool_use_id":null}`,
		`{"type":"stream_event","event":null}`,
		`{"type":"stream_event","event":{"type":"unknown","other":[{"a":false,"a":true}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"\udfff"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"\z"}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","content":[null]}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_use","input":null}]}}`,
		`{"type":"user","message":{"content":[{"type":"future","value":12}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","content":null},{"type":"tool_use","input":{"x":1,"x":2}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","content":[{"a":1}]}]}}`,
		`{"type":"user","message":{"content":null}}`,
		`{"type":"stream_event","event":{"index":9223372036854775808}}`,
		`{"type":"stream_event","event":{"index":-0,"delta":null},"isReplay":false,"origin":{"kind":"cli"}}`,
		`{"type":"stream_event","event":{"type":"hello"},"future":{"id":1,"id":2}}`,
		`{"type":"stream_event","event":{"type":"hello"},"future":"` + "\xff" + `"}`,
		`{"type":"user","message":{"content":"test"}}`,
		`{"type":"user","message":{"Content":1,"content":[],"ID":2,"id":"a","usage":{}}}`,
		`{"type":"future","message":{}}`,
		`{"type":"assistant","message":{"content":[{"type":"text"}]}`,
		`{"type":"stream_event","event":{"delta":{}}}0`,
	} {
		f.Add([]byte(frame))
	}
	f.Fuzz(func(t *testing.T, frame []byte) {
		want, wantErr := ParseEvent(bytes.Clone(frame))
		got, err := parseCandidate(frame)
		require.Equal(t, wantErr, err)
		require.Equal(t, want, got)
	})
}
