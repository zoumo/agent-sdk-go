// SPDX-License-Identifier: Apache-2.0

package types_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/client/claude/types"
)

func TestEventDoesNotExposeHistoryProjection(t *testing.T) {
	_, found := reflect.TypeFor[types.Event]().FieldByName("History")
	require.False(t, found, "Event.History must not expose a saved-history event projection")
}

// This test package deliberately imports only types, never the runtime client.
func TestParseEventViewsAndRawOwnership(t *testing.T) {
	frame := []byte(`{"type":"assistant","future":true,"message":{"id":"m1","role":"assistant","model":"fixture","content":[{"type":"text","text":"你好"},{"type":"thinking","thinking":"thought","signature":"s"},{"type":"tool_use","id":"t1","name":"Read","input":{"path":"p"}},{"type":"tool_result","tool_use_id":"t1","content":"done","is_error":true},{"type":"future","extra":42}],"usage":{"future_tokens":7},"unknown":"kept"}}`)
	want := bytes.Clone(frame)
	event, err := types.ParseEvent(frame)
	require.NoError(t, err)
	frame[0] = '!'
	require.True(t, bytes.Equal(event.Raw, want), "frame ownership or assistant view lost")
	require.NotNil(t, event.Assistant, "frame ownership or assistant view lost")
	m := event.Assistant
	b := m.Content.Blocks
	require.Lenf(t, b, 5, "content views = %#v", b)
	require.Equalf(t, "你好", b[0].Text.Text, "content views = %#v", b)
	require.Equalf(t, "s", b[1].Thinking.Signature, "content views = %#v", b)
	require.Equalf(t, "t1", b[2].ToolUse.ID, "content views = %#v", b)
	require.Truef(t, b[3].ToolResult.IsError, "content views = %#v", b)
	require.Equalf(t, "future", b[4].Type, "content views = %#v", b)
	require.Equal(t, `{"type":"future","extra":42}`, string(b[4].Raw), "unknown data lost") //nolint:testifylint // preserves exact protocol bytes
	require.Equal(t, `{"future_tokens":7}`, string(m.Usage), "unknown data lost")
	require.True(t, bytes.Contains(m.Raw, []byte(`"unknown":"kept"`)), "unknown data lost")
	for _, raw := range []json.RawMessage{event.Raw, m.Raw, m.Content.Raw, b[0].Raw, b[4].Raw} {
		t.Run(fmt.Sprintf("%T/%v", raw, raw), func(t *testing.T) {
			require.Truef(t, json.Valid(raw), "invalid retained raw JSON: %s", raw)
		})
	}
}

func TestParseOtherEventViews(t *testing.T) {
	tests := []struct {
		frame string
		check func(types.Event) bool
	}{
		{`{"type":"system","subtype":"init","session_id":"s","model":"m","tools":["Read"]}`, func(e types.Event) bool {
			return e.System != nil && e.System.SessionID == "s" && bytes.Equal(e.System.Raw, e.Raw)
		}},
		{`{"type":"user","message":{"role":"user","content":"hello"}}`, func(e types.Event) bool {
			return e.User != nil && e.User.Content.Text != nil && *e.User.Content.Text == "hello"
		}},
		{`{"type":"result","subtype":"success","result":"done","num_turns":2,"total_cost_usd":0,"structured_output":{"ok":true},"future":1}`, func(e types.Event) bool {
			return e.Result != nil && e.Result.NumTurns == 2 && e.Result.TotalCostUSD != nil && *e.Result.TotalCostUSD == 0 && bytes.Equal(e.Result.Raw, e.Raw)
		}},
		{`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"x"}},"parent_tool_use_id":null}`, func(e types.Event) bool {
			return e.Stream != nil && e.Stream.Delta != nil && e.Stream.Delta.Index != nil && *e.Stream.Delta.Index == 0 && bytes.Equal(e.Stream.Raw, e.Raw)
		}},
		{`{"type":"control_request","request_id":"r","request":{"subtype":"can_use_tool","tool_name":"Read","input":{},"future":1}}`, func(e types.Event) bool {
			return e.Control != nil && e.Control.RequestID == "r" && e.Control.Subtype == "can_use_tool"
		}},
		{`{"type":"control_cancel_request","request_id":"r","future":1}`, func(e types.Event) bool {
			return e.Cancel != nil && e.Cancel.RequestID == "r" && bytes.Equal(e.Cancel.Raw, e.Raw)
		}},
		{`{"type":"future","unknown":[1,2]}`, func(e types.Event) bool { return e.Type == "future" && e.Assistant == nil && e.Control == nil }},
	}
	for _, tt := range tests {
		t.Run(tt.frame, func(t *testing.T) {
			e, err := types.ParseEvent([]byte(tt.frame))
			require.NoErrorf(t, err, "event = %#v, error = %v", e, err)
			require.Truef(t, tt.check(e), "event = %#v, error = %v", e, err)
			require.Equalf(t, tt.frame, string(e.Raw), "event = %#v, error = %v", e, err)
		})
	}
}

func TestParseEventStrictDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name, frame, want string
	}{
		{"escaped duplicate in unknown field", `{"type":"future","data":[{"key":1,"k\u0065y":2}]}`, "protocol: duplicate JSON object member"},
		{"unpaired surrogate in unknown field", `{"type":"future","data":"\ud800"}`, "protocol: unpaired Unicode surrogate in JSON"},
		{"second value", `{"type":"future"} null`, "protocol: invalid JSON"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := types.ParseEvent([]byte(tc.frame))
			require.EqualError(t, err, tc.want)
		})
	}
}

func TestParseEventRejectsMalformedExistingShapes(t *testing.T) {
	for _, frame := range []string{
		"\xff", `{`, `{}`, `{"type":1}`,
		`{"type":"assistant","message":null}`,
		`{"type":"assistant","message":{}}`,
		`{"type":"user","message":{"content":{}}}`,
		`{"type":"user","message":{"content":[{}]}}`,
		`{"type":"control_request","request_id":"r","request":{}}`,
		`{"type":"control_cancel_request"}`,
	} {
		t.Run(frame, func(t *testing.T) {
			{
				_, err := types.ParseEvent([]byte(frame))
				require.Errorf(t, err, "accepted malformed frame %q", frame)
			}
		})
	}
}

func TestContentCodecsAvailableWithoutRuntime(t *testing.T) {
	var content types.Content
	{
		err := json.Unmarshal([]byte(`[{"type":"text","text":"hello"}]`), &content)
		require.NoErrorf(t, err, "content = %#v, error = %v", content, err)
		require.Lenf(t, content.Blocks, 1, "content = %#v, error = %v", content, err)
		require.Equalf(t, "hello", content.Blocks[0].Text.Text, "content = %#v, error = %v", content, err)
	}
	var block types.ContentBlock
	{
		err := json.Unmarshal([]byte(`{"type":"tool_use","id":"t","name":"Read","input":{}}`), &block)
		require.NoErrorf(t, err, "block = %#v, error = %v", block, err)
		require.NotNilf(t, block.ToolUse, "block = %#v, error = %v", block, err)
		require.Equalf(t, "Read", block.ToolUse.Name, "block = %#v, error = %v", block, err)
	}
}

func TestContentRejectsLossyJSON(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want string
	}{
		{"nested duplicate keys", `[{"type":"future","extra":{"key":1,"k\u0065y":2}}]`, "protocol: duplicate JSON object member"},
		{"invalid UTF-8", "\"\xff\"", "protocol: invalid UTF-8 in JSON"},
		{"unpaired surrogate", `"\ud800"`, "protocol: unpaired Unicode surrogate in JSON"},
		{"extra JSON value", `"text" []`, "protocol: invalid JSON"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var content types.Content
			require.EqualError(t, content.UnmarshalJSON([]byte(tc.raw)), tc.want)
		})
	}
	const raw = `[{"type":"future","text":"\ud83d\ude00","large":9007199254740993}]`
	var content types.Content
	require.NoError(t, content.UnmarshalJSON([]byte(raw)))
	require.Truef(t, bytes.Equal(content.Raw, []byte(raw)), "raw content changed: %s", content.Raw)
	encoded, err := json.Marshal(content)
	require.NoError(t, err)
	require.Truef(t, bytes.Equal(encoded, []byte(raw)), "encoded content changed: %s", encoded)
}
