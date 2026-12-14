package agent_test

import (
	"encoding/json"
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
	raw := json.RawMessage(`{"reason":null,"reason":9007199254740993,"Reason":"future","native":{"raw":{},"raw":"\uD800"}}`)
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
		assert.Equal(t, *native, *decoded.Native)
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
		"extra payload":   `"type":"session.native_event","payload":{"reason":"consumed","agentType":"codex"},` + native,
		"missing native":  standalone,
		"null native":     standalone + `,"native":null`,
		"extra native":    standalone + `,"native":{"agentType":"codex","raw":{},"future":true}`,
		"null raw":        standalone + `,"native":{"agentType":"codex","raw":null}`,
		"array raw":       standalone + `,"native":{"agentType":"codex","raw":[]}`,
		"missing type":    standalone + `,"native":{"raw":{}}`,
		"item":            standalone + `,"itemId":"item",` + native,
		"work":            standalone + `,"work":{"id":"turn"},` + native,
		"replay":          standalone + `,"replay":{"nativeRecordId":"old","native":{}},` + native,
		"replay boundary": `"type":"session.replay_completed","payload":{"verification":"caller_acknowledged"},` + native,

		"duplicate reason":         `"type":"session.native_event","payload":{"reason":"consumed","reason":"unsupported"},` + native,
		"escaped duplicate reason": `"type":"session.native_event","payload":{"reason":"consumed","\u0072eason":"unsupported"},` + native,
		"reason alias":             `"type":"session.native_event","payload":{"Reason":"consumed"},` + native,
		"reason with alias":        `"type":"session.native_event","payload":{"reason":"consumed","REASON":"expanded"},` + native,
		"duplicate native":         standalone + `,"native":null,` + native,
		"native alias":             standalone + `,"Native":{"agentType":"codex","raw":{}}`,
		"native with alias":        standalone + `,"Native":null,` + native,
		"duplicate agentType":      standalone + `,"native":{"agentType":"pi","agentType":"codex","raw":{}}`,
		"agentType alias":          standalone + `,"native":{"AgentType":"codex","raw":{}}`,
		"duplicate raw":            standalone + `,"native":{"agentType":"codex","raw":null,"raw":{}}`,
		"raw alias":                standalone + `,"native":{"agentType":"codex","RAW":{}}`,
		"raw with alias":           standalone + `,"native":{"agentType":"codex","raw":{},"Raw":{}}`,
		"native alias on business": `"type":"session.error","payload":{"message":"example"},"NATIVE":{"agentType":"codex","raw":{}}`,
	} {
		t.Run(name, func(t *testing.T) {
			var decoded agent.Event
			require.Error(t, json.Unmarshal([]byte(base+suffix+"}"), &decoded))
		})
	}
}

func TestNativeEventJSONPreservesBusinessPayloadDecoding(t *testing.T) {
	wire := []byte(`{"eventId":"33b46a9a-bbd5-4e4b-8947-cf1c599b9883","time":"2026-12-14T00:00:00Z","sessionId":"s1",` +
		`"type":"session.error","payload":{"message":"example","reason":"first","Reason":"last"},` +
		`"native":{"agentType":"codex","raw":{}}}`)
	var decoded agent.Event
	require.NoError(t, json.Unmarshal(wire, &decoded))
	assert.Equal(t, agent.SessionErrorPayload{Message: "example", Reason: "last"}, decoded.Payload)
}
