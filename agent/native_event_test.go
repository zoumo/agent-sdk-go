package agent_test

import (
	"bytes"
	"encoding/json"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

func nativeEnvelopeForTest(reason agent.NativeEventReason, native *agent.NativeEvent) agent.Event {
	event := validEvent("", agent.NativeEventPayload{Reason: reason})
	event.Native = native
	return event
}

func TestNativeEventJSON(t *testing.T) {
	raw := json.RawMessage(`{"future":[null,9007199254740993,{"text":"原文\uD83D\uDE80"}]}`)
	native := &agent.NativeEvent{AgentType: "codex", Raw: raw}
	business := validEvent("", agent.SessionErrorPayload{Message: "example"})
	business.Native = native
	status := validEvent("", agent.StateUpdatePayload{
		PreviousState: agent.StateIdle,
		SessionStatus: agent.SessionStatus{
			State:      agent.StateIdle,
			Background: []agent.BackgroundWork{{Type: agent.BackgroundTerminal, TerminalID: "pty-1", Title: "build"}},
		},
	})
	status.Native = native
	events := []agent.Event{
		business,
		status,
		nativeEnvelopeForTest(agent.NativeEventConsumed, native),
		nativeEnvelopeForTest(agent.NativeEventUnsupported, native),
		nativeEnvelopeForTest(agent.NativeEventExpanded, native),
	}
	for _, original := range events {
		wire, err := json.Marshal(original)
		require.NoError(t, err)
		var decoded agent.Event
		require.NoError(t, json.Unmarshal(wire, &decoded))
		assert.Equal(t, original.Payload, decoded.Payload)
		require.NotNil(t, decoded.Native)
		for i := range wire {
			wire[i] = ' '
		}
		assert.Equal(t, native.AgentType, decoded.Native.AgentType)
		decoder := json.NewDecoder(bytes.NewReader(decoded.Native.Raw))
		decoder.UseNumber()
		var fields map[string]any
		require.NoError(t, decoder.Decode(&fields))
		assert.Equal(t, []any{nil, json.Number("9007199254740993"), map[string]any{"text": "原文🚀"}}, fields["future"])
	}
}

func TestNativeEventRejectsMalformedUTF8(t *testing.T) {
	event := nativeEnvelopeForTest(agent.NativeEventConsumed, &agent.NativeEvent{
		AgentType: "codex",
		Raw:       json.RawMessage("{\"key\":\"\xff\"}"),
	})
	require.Error(t, event.Validate())
}

func TestNativeEventValidateRawObject(t *testing.T) {
	tests := []struct {
		name  string
		raw   string
		valid bool
	}{
		{name: "JSON whitespace and unknown fields", raw: " \t\r\n{\"future\":\"\u00a0\"}\n\r\t ", valid: true},
		{name: "leading non-breaking space", raw: "\u00a0{}"},
		{name: "trailing non-breaking space", raw: "{}\u00a0"},
		{name: "whitespace only", raw: " \t\r\n"},
		{name: "incomplete object", raw: `{"future":`},
		{name: "array", raw: " [] "},
		{name: "null", raw: " null "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			native := &agent.NativeEvent{AgentType: "codex", Raw: json.RawMessage(tt.raw)}
			event := nativeEnvelopeForTest(agent.NativeEventConsumed, native)
			validationErr := native.Validate()
			_, marshalErr := json.Marshal(event)
			if tt.valid {
				assert.NoError(t, validationErr)
				assert.NoError(t, marshalErr)
				return
			}
			assert.Error(t, validationErr)
			assert.Error(t, marshalErr)
		})
	}
}

func TestNativeEventJSONRejectsInvalidCombinations(t *testing.T) {
	const base = `{"eventId":"33b46a9a-bbd5-4e4b-8947-cf1c599b9883","time":"2026-12-14T00:00:00Z","sessionId":"s1",`
	const native = `"native":{"agentType":"codex","raw":{"future":null}}`
	const standalone = `"type":"session.native_event","payload":{"reason":"unsupported"}`
	for name, suffix := range map[string]string{
		"old type":        `"type":"session.unsupported_native_event","payload":{"agentType":"codex","raw":{}}`,
		"missing reason":  `"type":"session.native_event","payload":{},` + native,
		"unknown reason":  `"type":"session.native_event","payload":{"reason":"future"},` + native,
		"missing native":  standalone,
		"null native":     standalone + `,"native":null`,
		"array native":    standalone + `,"native":[]`,
		"missing raw":     standalone + `,"native":{"agentType":"codex"}`,
		"null raw":        standalone + `,"native":{"agentType":"codex","raw":null}`,
		"array raw":       standalone + `,"native":{"agentType":"codex","raw":[]}`,
		"missing type":    standalone + `,"native":{"raw":{}}`,
		"item":            standalone + `,"itemId":"item",` + native,
		"work":            standalone + `,"work":{"id":"turn"},` + native,
		"replay":          standalone + `,"replay":{"nativeRecordId":"old","native":{}},` + native,
		"replay boundary": `"type":"session.replay_completed","payload":{"verification":"caller_acknowledged"},` + native,
	} {
		t.Run(name, func(t *testing.T) {
			var decoded agent.Event
			require.Error(t, json.Unmarshal([]byte(base+suffix+"}"), &decoded))
		})
	}
}

func TestNativeEventJSONContinuesToNextBusinessEvent(t *testing.T) {
	const base = `{"eventId":"33b46a9a-bbd5-4e4b-8947-cf1c599b9883","time":"2026-12-14T00:00:00Z","sessionId":"s1",`
	wire := []byte(base + `"type":"session.native_event","payload":{"Reason":"consumed","future":true},` +
		`"Native":{"AgentType":"codex","future":true,"RAW":{"key":1,"key":2,"text":"\uD800"}}}` +
		base + `"type":"session.error","payload":{"message":"next"}}`)
	decoder := json.NewDecoder(bytes.NewReader(wire))
	var event agent.Event
	require.NoError(t, decoder.Decode(&event))
	assert.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventConsumed}, event.Payload)
	require.NotNil(t, event.Native)
	assert.Equal(t, "codex", event.Native.AgentType)
	require.NoError(t, decoder.Decode(&event))
	assert.Equal(t, agent.SessionErrorPayload{Message: "next"}, event.Payload)
	assert.Nil(t, event.Native)
	require.ErrorIs(t, decoder.Decode(&event), io.EOF)
}

func TestNativeEventJSONPreservesBusinessPayloadDecoding(t *testing.T) {
	wire := []byte(`{"eventId":"33b46a9a-bbd5-4e4b-8947-cf1c599b9883","time":"2026-12-14T00:00:00Z","sessionId":"s1",` +
		`"type":"session.error","payload":{"message":"example","reason":"first","Reason":"last"},` +
		`"native":{"agentType":"codex","raw":{}}}`)
	var decoded agent.Event
	require.NoError(t, json.Unmarshal(wire, &decoded))
	assert.Equal(t, agent.SessionErrorPayload{Message: "example", Reason: "last"}, decoded.Payload)
}
