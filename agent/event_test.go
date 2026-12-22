package agent_test

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

const validEventID = "01234567-89ab-4cde-8fab-0123456789ab"

func contextUsageForTest(used int64) *agent.ContextUsagePayload {
	return &agent.ContextUsagePayload{
		State:        agent.ContextUsageAvailable,
		ObservedAt:   time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC),
		UsedTokens:   &used,
		WindowTokens: ptr(int64(100)),
	}
}

func TestUsageUpdateBlocksRoundTrip(t *testing.T) {
	tests := []struct {
		name    string
		payload string
		check   func(*testing.T, agent.UsageUpdatePayload)
	}{
		{
			name:    "context only",
			payload: `{"context":{"state":"available","observedAt":"2026-11-07T09:00:00Z","usedTokens":10}}`,
			check: func(t *testing.T, payload agent.UsageUpdatePayload) {
				require.Nil(t, payload.Turn)
				require.Nil(t, payload.Totals)
				assert.Equal(t, int64(10), *payload.Context.UsedTokens)
				assert.Nil(t, payload.Context.WindowTokens)
			},
		},
		{
			name:    "explicit zero context",
			payload: `{"context":{"state":"available","observedAt":"2026-11-07T09:00:00Z","usedTokens":0}}`,
			check: func(t *testing.T, payload agent.UsageUpdatePayload) {
				require.NotNil(t, payload.Context)
				assert.Equal(t, int64(0), *payload.Context.UsedTokens)
				assert.Nil(t, payload.Context.WindowTokens)
			},
		},
		{
			name:    "turn only",
			payload: `{"turn":{"turnId":"turn-1","totalTokens":25,"coverage":"main"}}`,
			check: func(t *testing.T, payload agent.UsageUpdatePayload) {
				require.Nil(t, payload.Context)
				require.Nil(t, payload.Totals)
				assert.Equal(t, agent.TurnUsagePayload{TurnID: "turn-1", TotalTokens: 25, Coverage: agent.UsageCoverageMain}, *payload.Turn)
			},
		},
		{
			name:    "cost-only totals",
			payload: `{"totals":{"scope":"attachment","coverage":"native","cost":{"amount":0.25,"currency":"USD"}}}`,
			check: func(t *testing.T, payload agent.UsageUpdatePayload) {
				require.Nil(t, payload.Context)
				require.Nil(t, payload.Turn)
				assert.Nil(t, payload.Totals.TotalTokens)
				require.NotNil(t, payload.Totals.Cost)
				assert.Equal(t, json.Number("0.25"), payload.Totals.Cost.Amount)
				assert.Equal(t, agent.UsageScopeAttachment, payload.Totals.Scope)
				assert.Equal(t, agent.UsageCoverageNative, payload.Totals.Coverage)
			},
		},
		{
			name:    "mixed blocks",
			payload: `{"context":{"state":"unknown","observedAt":"2026-11-07T09:00:00Z"},"turn":{"turnId":"turn-1","totalTokens":25,"cacheWriteTokens":0,"coverage":"tree"},"totals":{"scope":"session","coverage":"main","totalTokens":50,"cacheReadTokens":12}}`,
			check: func(t *testing.T, payload agent.UsageUpdatePayload) {
				assert.Equal(t, agent.ContextUsageUnknown, payload.Context.State)
				assert.Equal(t, agent.UsageCoverageTree, payload.Turn.Coverage)
				assert.Equal(t, new(int64(0)), payload.Turn.CacheWriteTokens)
				assert.Equal(t, new(int64(12)), payload.Totals.CacheReadTokens)
				assert.Equal(t, int64(50), *payload.Totals.TotalTokens)
				assert.Nil(t, payload.Totals.Cost)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var event agent.Event
			require.NoError(t, json.Unmarshal(eventJSONForPayload(t, agent.EventSessionUsageUpdate, "", tt.payload), &event))
			payload, ok := event.Payload.(agent.UsageUpdatePayload)
			require.True(t, ok)
			tt.check(t, payload)

			encoded, err := json.Marshal(event)
			require.NoError(t, err)
			var decoded agent.Event
			require.NoError(t, json.Unmarshal(encoded, &decoded))
			assert.Equal(t, payload, decoded.Payload)
		})
	}
}

func TestEventTypeIsDerivedFromEveryPayloadBranch(t *testing.T) {
	running := agent.StateRunning
	title := "Session title"
	now := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	initialState := agent.StateIdle

	permission := agent.InteractionRequest{
		Kind:       agent.InteractionPermission,
		ToolCallID: "tool-1",
		Options: []agent.PermissionOption{
			{OptionID: "allow", Name: "Allow", Kind: agent.PermissionAllowOnce},
		},
	}

	tests := []struct {
		name    string
		itemID  string
		payload agent.Payload
		want    agent.EventType
	}{
		{
			name:    "user message",
			itemID:  "item-1",
			payload: agent.UserMessage{MessageID: "message-1", Content: textContent("hello")},
			want:    agent.EventUserMessage,
		},
		{
			name:    "agent message",
			itemID:  "item-2",
			payload: agent.AgentMessage{MessageID: "message-2", Content: textContent("hi")},
			want:    agent.EventAgentMessage,
		},
		{
			name:    "agent thinking",
			itemID:  "item-3",
			payload: agent.AgentThinking{MessageID: "thinking-1", Content: textContent("thinking")},
			want:    agent.EventAgentThinking,
		},
		{
			name:   "tool call",
			itemID: "tool-1",
			payload: agent.ToolCallPayload{
				ToolCallID: "tool-1",
				Kind:       agent.ToolKindExecute,
				ToolName:   "exec_command",
				Provider:   agent.ToolProviderAgent,
				Status:     "in_progress",
				RawInput:   map[string]any{"command": "go test"},
			},
			want: agent.EventAgentToolCall,
		},
		{
			name:   "tool result",
			itemID: "tool-1",
			payload: agent.ToolResultPayload{
				ToolCallID: "tool-1",
				Kind:       agent.ToolKindExecute,
				ToolName:   "exec_command",
				Provider:   agent.ToolProviderAgent,
				Status:     "completed",
				RawOutput:  ptr[any]("ok"),
			},
			want: agent.EventAgentToolResult,
		},
		{
			name:    "message chunk",
			itemID:  "item-4",
			payload: agent.MessageChunk{MessageID: "message-4", Content: textContent("chunk")},
			want:    agent.EventAgentMessageChunk,
		},
		{
			name:    "thinking chunk",
			itemID:  "item-5",
			payload: agent.ThinkingChunk{MessageID: "thinking-5", Content: textContent("chunk")},
			want:    agent.EventAgentThinkingChunk,
		},
		{
			name:   "tool chunk",
			itemID: "tool-2",
			payload: agent.ToolChunkPayload{
				ToolCallID: "tool-2",
				Content:    textContent("chunk"),
			},
			want: agent.EventAgentToolCallChunk,
		},
		{
			name: "state update",
			payload: agent.StateUpdatePayload{
				PreviousState: initialState,
				SessionStatus: agent.SessionStatus{State: running, Background: []agent.BackgroundWork{}},
			},
			want: agent.EventSessionStateUpdate,
		},
		{
			name:    "session error",
			payload: agent.SessionErrorPayload{Message: "native error", Reason: "transport"},
			want:    agent.EventSessionError,
		},
		{
			name:    "unsupported native event",
			payload: agent.NativeEventPayload{Reason: agent.NativeEventUnsupported},
			want:    agent.EventSessionNativeEvent,
		},
		{
			name:    "info update",
			payload: agent.InfoUpdatePayload{Title: &title, UpdatedAt: &now},
			want:    agent.EventSessionInfoUpdate,
		},
		{
			name: "config update",
			payload: agent.ConfigOptionUpdatePayload{
				ConfigOptions: []agent.ConfigOption{
					{
						ID:           "model",
						Name:         "Model",
						Type:         "select",
						CurrentValue: "gpt-6",
						Options: []agent.ConfigOptionValue{
							{Value: "gpt-6", Name: "GPT-6"},
						},
					},
				},
			},
			want: agent.EventSessionConfigOptionUpdate,
		},
		{
			name: "commands update",
			payload: agent.AvailableCommandsUpdatePayload{
				AvailableCommands: []agent.AvailableCommand{{Name: "help", Description: "Show help"}},
			},
			want: agent.EventSessionCommandsUpdate,
		},
		{
			name: "usage update",
			payload: agent.UsageUpdatePayload{
				Context: contextUsageForTest(10),
			},
			want: agent.EventSessionUsageUpdate,
		},
		{
			name: "interaction requested",
			payload: agent.InteractionRequestedPayload{
				Interaction: "interaction-1",
				Request:     permission,
				Blocking:    true,
			},
			want: agent.EventInteractionRequested,
		},
		{
			name: "interaction closed",
			payload: agent.InteractionClosedPayload{
				Interaction: "interaction-1",
				Outcome:     agent.InteractionAnswered,
				Reason:      "answered",
			},
			want: agent.EventInteractionClosed,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			event := validEvent(tt.itemID, tt.payload)
			if event.Type() == agent.EventSessionNativeEvent {
				event.Native = &agent.NativeEvent{AgentType: "codex", Raw: json.RawMessage(`{}`)}
			}

			assert.Equal(t, tt.want, event.Type())
			require.NoError(t, event.Validate())
		})
	}
}

func TestEventValidationRejectsInvalidEnvelopeAndPayloadFacts(t *testing.T) {
	validMessage := agent.AgentMessage{
		MessageID: "message-1",
		Content:   textContent("hello"),
	}
	nanDuration := math.NaN()
	infDuration := math.Inf(1)
	invalidTime := time.Date(10000, time.January, 1, 0, 0, 0, 0, time.UTC)
	invalidMessage := validMessage
	invalidMessage.Content = []agent.ContentBlock{{
		Image: &agent.ContentBlockImage{
			Data:     "not-base64",
			MIMEType: "image/png",
		},
	}}
	invalidState := agent.SessionState("closing")

	tests := []struct {
		name  string
		event agent.Event
	}{
		{
			name: "malformed event ID",
			event: withEvent(validEvent("item-1", validMessage), func(event *agent.Event) {
				event.EventID = "not-a-uuid"
			}),
		},
		{
			name: "missing session ID",
			event: withEvent(validEvent("item-1", validMessage), func(event *agent.Event) {
				event.SessionID = ""
			}),
		},
		{
			name: "zero time",
			event: withEvent(validEvent("item-1", validMessage), func(event *agent.Event) {
				event.Time = time.Time{}
			}),
		},
		{
			name: "event time cannot encode",
			event: withEvent(validEvent("item-1", validMessage), func(event *agent.Event) {
				event.Time = invalidTime
			}),
		},
		{
			name: "nil payload",
			event: withEvent(validEvent("item-1", validMessage), func(event *agent.Event) {
				event.Payload = nil
			}),
		},
		{
			name:  "item payload without item ID",
			event: validEvent("", validMessage),
		},
		{
			name:  "session payload with an item ID",
			event: validEvent("item-1", agent.SessionErrorPayload{Message: "error"}),
		},
		{
			name:  "invalid message content",
			event: validEvent("item-1", invalidMessage),
		},
		{
			name:  "message without identity",
			event: validEvent("item-1", agent.AgentMessage{Content: textContent("hello")}),
		},
		{
			name: "tool call without identity",
			event: validEvent("tool-1", agent.ToolCallPayload{
				Kind:     agent.ToolKindExecute,
				ToolName: "exec_command",
				Provider: agent.ToolProviderAgent,
				RawInput: map[string]any{},
			}),
		},
		{
			name: "tool result without status",
			event: validEvent("tool-1", agent.ToolResultPayload{
				ToolCallID: "tool-1",
				Kind:       agent.ToolKindExecute,
				ToolName:   "exec_command",
				Provider:   agent.ToolProviderAgent,
				RawInput:   ptr[any](map[string]any{}),
			}),
		},
		{
			name: "tool call with unsupported status",
			event: validEvent("tool-1", agent.ToolCallPayload{
				ToolCallID: "tool-1",
				Kind:       agent.ToolKindExecute,
				ToolName:   "exec_command",
				Provider:   agent.ToolProviderAgent,
				RawInput:   map[string]any{},
				Status:     "running",
			}),
		},
		{
			name: "tool call with NaN duration",
			event: validEvent("tool-1", agent.ToolCallPayload{
				ToolCallID: "tool-1",
				Kind:       agent.ToolKindExecute,
				ToolName:   "exec_command",
				Provider:   agent.ToolProviderAgent,
				RawInput:   map[string]any{},
				DurationMs: &nanDuration,
			}),
		},
		{
			name: "tool call with infinite duration",
			event: validEvent("tool-1", agent.ToolCallPayload{
				ToolCallID: "tool-1",
				Kind:       agent.ToolKindExecute,
				ToolName:   "exec_command",
				Provider:   agent.ToolProviderAgent,
				RawInput:   map[string]any{},
				DurationMs: &infDuration,
			}),
		},
		{
			name: "invalid observed state",
			event: validEvent("", agent.StateUpdatePayload{
				SessionStatus: agent.SessionStatus{State: invalidState, Background: []agent.BackgroundWork{}},
			}),
		},
		{
			name:  "empty session error",
			event: validEvent("", agent.SessionErrorPayload{}),
		},
		{
			name:  "unsupported native event missing agent type",
			event: nativeEnvelopeForTest(agent.NativeEventUnsupported, &agent.NativeEvent{Raw: json.RawMessage(`{}`)}),
		},
		{
			name:  "unsupported native event requires a JSON object",
			event: nativeEnvelopeForTest(agent.NativeEventUnsupported, &agent.NativeEvent{AgentType: "codex", Raw: json.RawMessage(`null`)}),
		},
		{
			name:  "empty info update",
			event: validEvent("", agent.InfoUpdatePayload{}),
		},
		{
			name:  "info update time cannot encode",
			event: validEvent("", agent.InfoUpdatePayload{UpdatedAt: &invalidTime}),
		},
		{
			name: "invalid interaction ref",
			event: validEvent("", agent.InteractionRequestedPayload{
				Request: agent.InteractionRequest{
					Kind:       agent.InteractionPermission,
					ToolCallID: "tool-1",
					Options: []agent.PermissionOption{
						{OptionID: "allow", Name: "Allow", Kind: agent.PermissionAllowOnce},
					},
				},
			}),
		},
		{
			name: "invalid interaction outcome",
			event: validEvent("", agent.InteractionClosedPayload{
				Interaction: "interaction-1",
				Outcome:     "pending",
			}),
		},
		{
			name: "non-JSON metadata",
			event: withEvent(validEvent("item-1", validMessage), func(event *agent.Event) {
				event.Meta = map[string]any{"bad": make(chan int)}
			}),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.event.Validate()

			require.Error(t, err)
			assert.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
		})
	}
}

func TestEventRoundTripsJSONWithPayloadTypeAndMeta(t *testing.T) {
	original := validEvent("item-1", agent.AgentMessage{
		MessageID: "message-1",
		Content: []agent.ContentBlock{
			{Text: &agent.ContentBlockText{Text: "hello"}},
			{Image: &agent.ContentBlockImage{Data: "aGVsbG8=", MIMEType: "image/png"}},
		},
		Phase: "final",
	})
	original.Meta = map[string]any{
		"source":  "codex",
		"attempt": json.Number("2"),
		"raw":     map[string]any{"future": true},
	}
	require.NoError(t, original.Validate())

	encoded, err := json.Marshal(original)
	require.NoError(t, err)

	var envelope map[string]any
	require.NoError(t, json.Unmarshal(encoded, &envelope))
	assert.Equal(t, string(agent.EventAgentMessage), envelope["type"])
	assert.Equal(t, validEventID, envelope["eventId"])
	assert.Equal(t, "item-1", envelope["itemId"])
	assert.Contains(t, envelope, "_meta")

	var decoded agent.Event
	require.NoError(t, json.Unmarshal(encoded, &decoded))
	assert.Equal(t, original.EventID, decoded.EventID)
	assert.Equal(t, original.SessionID, decoded.SessionID)
	assert.True(t, original.Time.Equal(decoded.Time))
	assert.Equal(t, original.ItemID, decoded.ItemID)
	assert.Equal(t, original.Type(), decoded.Type())
	assert.Equal(t, original.Payload, decoded.Payload)
	assert.Equal(t, original.Meta, decoded.Meta)
	require.NoError(t, decoded.Validate())
}

func TestEventJSONAcceptsExtensionFields(t *testing.T) {
	var event agent.Event
	err := json.Unmarshal([]byte(`{
		"eventId":"01234567-89ab-4cde-8fab-0123456789ab",
		"sessionId":"session-1",
		"time":"2026-11-07T09:00:00Z",
		"type":"session.state_update",
		"futureEnvelope":{},
		"payload":{"state":"running","previousState":"idle","extra":true}
	}`), &event)
	require.NoError(t, err)
	payload, ok := event.Payload.(agent.StateUpdatePayload)
	require.True(t, ok)
	assert.Equal(t, "session-1", event.SessionID)
	assert.Equal(t, agent.StateRunning, payload.State)
	assert.Equal(t, agent.StateIdle, payload.PreviousState)
}

func TestEventJSONKeepsConfigOptionGroupsWithExtensions(t *testing.T) {
	payload := `{"configOptions":[{
		"id":"model","name":"Model","type":"select","currentValue":"example",
		"options":[{"group":"general","name":"General","extension":true,
			"options":[{"value":"example","name":"Example","extension":42}]}]
	}]}`
	var event agent.Event
	require.NoError(t, json.Unmarshal(eventJSONForPayload(t, agent.EventSessionConfigOptionUpdate, "", payload), &event))
	update, ok := event.Payload.(agent.ConfigOptionUpdatePayload)
	require.True(t, ok)
	require.Len(t, update.ConfigOptions, 1)
	assert.Equal(t, []agent.ConfigOptionGroup{
		{Group: "general", Name: "General", Options: []agent.ConfigOptionValue{{Value: "example", Name: "Example"}}},
	}, update.ConfigOptions[0].Options)
}

func TestEventJSONRejectsUnknownOrMismatchedPayloadType(t *testing.T) {
	tests := []struct {
		name string
		raw  string
	}{
		{
			name: "unknown type",
			raw: `{
				"eventId":"01234567-89ab-4cde-8fab-0123456789ab",
				"sessionId":"session-1",
				"time":"2026-11-07T09:00:00Z",
				"type":"agent.video",
				"payload":{"id":"video-1"}
			}`,
		},
		{
			name: "type and payload shape mismatch",
			raw: `{
				"eventId":"01234567-89ab-4cde-8fab-0123456789ab",
				"sessionId":"session-1",
				"time":"2026-11-07T09:00:00Z",
				"itemId":"item-1",
				"type":"agent.message",
				"payload":{
					"toolCallId":"tool-1",
					"kind":"execute",
					"toolName":"exec_command",
					"provider":"agent",
					"rawInput":{},
					"extra":true
				}
			}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var event agent.Event
			require.Error(t, json.Unmarshal([]byte(tt.raw), &event))
		})
	}
}

func TestEventJSONRejectsMissingOrNullRequiredPayloadFields(t *testing.T) {
	tests := []struct {
		name      string
		eventType agent.EventType
		itemID    string
		payload   string
	}{
		{
			name:      "null payload",
			eventType: agent.EventSessionStateUpdate,
			payload:   `null`,
		},
		{
			name:      "state update with invalid known field type and extension",
			eventType: agent.EventSessionStateUpdate,
			payload:   `{"state":42,"previousState":"idle","extra":true}`,
		},
		{
			name:      "config option with mixed value and group members",
			eventType: agent.EventSessionConfigOptionUpdate,
			payload: `{"configOptions":[{
				"id":"model","name":"Model","type":"select","currentValue":"example",
				"options":[{"value":"example","group":"general","name":"General","options":[]}]
			}]}`,
		},
		{
			name:      "state update missing state",
			eventType: agent.EventSessionStateUpdate,
			payload:   `{"previousState":"idle"}`,
		},
		{
			name:      "state update missing previous state",
			eventType: agent.EventSessionStateUpdate,
			payload:   `{"state":"running"}`,
		},
		{
			name:      "state update null previous state",
			eventType: agent.EventSessionStateUpdate,
			payload:   `{"state":"running","previousState":null}`,
		},
		{
			name:      "state update empty previous state",
			eventType: agent.EventSessionStateUpdate,
			payload:   `{"state":"running","previousState":""}`,
		},
		{
			name:      "state update unsupported previous state",
			eventType: agent.EventSessionStateUpdate,
			payload:   `{"state":"running","previousState":"pending"}`,
		},
		{
			name:      "usage update empty payload",
			eventType: agent.EventSessionUsageUpdate,
			payload:   `{}`,
		},
		{
			name:      "usage update null context",
			eventType: agent.EventSessionUsageUpdate,
			payload:   `{"context":null}`,
		},
		{
			name:      "usage update legacy flat payload",
			eventType: agent.EventSessionUsageUpdate,
			payload:   `{"used":10,"size":100}`,
		},
		{
			name:      "usage update missing observedAt",
			eventType: agent.EventSessionUsageUpdate,
			payload:   `{"context":{"state":"available","usedTokens":10}}`,
		},
		{
			name:      "usage update unknown with reading",
			eventType: agent.EventSessionUsageUpdate,
			payload:   `{"context":{"state":"unknown","observedAt":"2026-11-07T09:00:00Z","usedTokens":10}}`,
		},
		{
			name:      "usage update zero window",
			eventType: agent.EventSessionUsageUpdate,
			payload:   `{"context":{"state":"available","observedAt":"2026-11-07T09:00:00Z","usedTokens":10,"windowTokens":0}}`,
		},
		{
			name:      "usage update totals without amount",
			eventType: agent.EventSessionUsageUpdate,
			payload:   `{"totals":{"scope":"session","coverage":"main"}}`,
		},
		{
			name:      "usage update negative context tokens",
			eventType: agent.EventSessionUsageUpdate,
			payload:   `{"context":{"state":"available","observedAt":"2026-11-07T09:00:00Z","usedTokens":-1}}`,
		},
		{
			name: "usage update negative cache read", eventType: agent.EventSessionUsageUpdate,
			payload: `{"turn":{"turnId":"one","coverage":"main","totalTokens":1,"cacheReadTokens":-1}}`,
		},
		{
			name: "usage update negative cache write", eventType: agent.EventSessionUsageUpdate,
			payload: `{"totals":{"scope":"session","coverage":"main","totalTokens":1,"cacheWriteTokens":-1}}`,
		},
		{
			name: "usage update cache without total", eventType: agent.EventSessionUsageUpdate,
			payload: `{"totals":{"scope":"session","coverage":"main","cost":{"amount":1,"currency":"USD"},"cacheWriteTokens":0}}`,
		},
		{
			name:      "usage update negative totals",
			eventType: agent.EventSessionUsageUpdate,
			payload:   `{"totals":{"scope":"session","coverage":"main","totalTokens":-1}}`,
		},
		{
			name:      "usage update negative cost",
			eventType: agent.EventSessionUsageUpdate,
			payload:   `{"totals":{"scope":"session","coverage":"main","cost":{"amount":-0.01,"currency":"USD"}}}`,
		},
		{
			name:      "usage update overflow cost",
			eventType: agent.EventSessionUsageUpdate,
			payload:   `{"totals":{"scope":"session","coverage":"main","cost":{"amount":1e9999,"currency":"USD"}}}`,
		},
		{
			name:      "usage update invalid turn coverage",
			eventType: agent.EventSessionUsageUpdate,
			payload:   `{"turn":{"turnId":"turn-1","totalTokens":10,"coverage":"child"}}`,
		},
		{
			name:      "tool call missing raw input",
			eventType: agent.EventAgentToolCall,
			itemID:    "tool-1",
			payload:   `{"toolCallId":"tool-1","kind":"execute","toolName":"exec_command","provider":"agent"}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var event agent.Event

			err := json.Unmarshal(eventJSONForPayload(t, tt.eventType, tt.itemID, tt.payload), &event)

			require.Error(t, err)
			assert.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
		})
	}
}

func TestEventJSONAllowsExplicitNullRequiredDynamicMembers(t *testing.T) {
	tests := []struct {
		name      string
		eventType agent.EventType
		itemID    string
		payload   string
		check     func(*testing.T, agent.Payload)
	}{
		{
			name:      "state update unknown values",
			eventType: agent.EventSessionStateUpdate,
			payload:   `{"state":null,"previousState":"unknown"}`,
			check: func(t *testing.T, payload agent.Payload) {
				state := payload.(agent.StateUpdatePayload)
				assert.Equal(t, agent.StateUnknown, state.State)
				assert.Equal(t, agent.StateUnknown, state.PreviousState)
				assert.Equal(t, []agent.BackgroundWork{}, state.Background)
			},
		},
		{
			name:      "tool call null raw input",
			eventType: agent.EventAgentToolCall,
			itemID:    "tool-1",
			payload: `{
				"toolCallId":"tool-1",
				"kind":"execute",
				"toolName":"exec_command",
				"provider":"agent",
				"rawInput":null
			}`,
			check: func(t *testing.T, payload agent.Payload) {
				call := payload.(agent.ToolCallPayload)
				assert.Nil(t, call.RawInput)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			encoded := eventJSONForPayload(t, tt.eventType, tt.itemID, tt.payload)
			var event agent.Event

			require.NoError(t, json.Unmarshal(encoded, &event))
			tt.check(t, event.Payload)
		})
	}
}

func TestToolPayloadJSONPreservesExplicitNullAndEmptyContent(t *testing.T) {
	var null any
	explicitEmpty := []agent.ContentBlock{}

	tests := []struct {
		name    string
		payload agent.Payload
		check   func(*testing.T, agent.Payload)
	}{
		{
			name: "tool call",
			payload: agent.ToolCallPayload{
				ToolCallID: "tool-1",
				Kind:       agent.ToolKindExecute,
				ToolName:   "exec_command",
				Provider:   agent.ToolProviderAgent,
				RawInput:   nil,
				RawOutput:  &null,
				Content:    explicitEmpty,
			},
			check: func(t *testing.T, payload agent.Payload) {
				call := payload.(agent.ToolCallPayload)
				require.NotNil(t, call.RawOutput)
				assert.Nil(t, *call.RawOutput)
				require.NotNil(t, call.Content)
				assert.Empty(t, call.Content)
			},
		},
		{
			name: "tool result",
			payload: agent.ToolResultPayload{
				ToolCallID: "tool-1",
				Kind:       agent.ToolKindExecute,
				ToolName:   "exec_command",
				Provider:   agent.ToolProviderAgent,
				Status:     "completed",
				RawInput:   &null,
				RawOutput:  &null,
				Content:    explicitEmpty,
			},
			check: func(t *testing.T, payload agent.Payload) {
				result := payload.(agent.ToolResultPayload)
				require.NotNil(t, result.RawInput)
				assert.Nil(t, *result.RawInput)
				require.NotNil(t, result.RawOutput)
				assert.Nil(t, *result.RawOutput)
				require.NotNil(t, result.Content)
				assert.Empty(t, result.Content)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			original := validEvent("tool-1", tt.payload)
			encoded, err := json.Marshal(original)
			require.NoError(t, err)

			var envelope struct {
				Payload map[string]json.RawMessage `json:"payload"`
			}
			require.NoError(t, json.Unmarshal(encoded, &envelope))
			assert.Contains(t, envelope.Payload, "rawOutput")
			assert.JSONEq(t, `null`, string(envelope.Payload["rawOutput"]))
			assert.Contains(t, envelope.Payload, "content")
			assert.JSONEq(t, `[]`, string(envelope.Payload["content"]))

			var decoded agent.Event
			require.NoError(t, json.Unmarshal(encoded, &decoded))
			tt.check(t, decoded.Payload)
		})
	}
}

func TestToolPayloadContentAcceptsEveryContentBlock(t *testing.T) {
	content := []agent.ContentBlock{
		{Text: &agent.ContentBlockText{Text: "hello"}},
		{Image: &agent.ContentBlockImage{Data: "aGVsbG8=", MIMEType: "image/png"}},
		{Audio: &agent.ContentBlockAudio{Data: "aGVsbG8=", MIMEType: "audio/wav"}},
		{EmbeddedResource: &agent.ContentBlockEmbeddedResource{Resource: agent.EmbeddedResource{
			URI:  "file:///tmp/example.txt",
			Text: new("embedded"),
		}}},
		{ResourceLink: &agent.ContentBlockResourceLink{
			URI:  "file:///tmp/example.txt",
			Name: "example.txt",
			Size: ptr[int64](42),
			Icons: []agent.ResourceIcon{
				{Src: "https://example.test/icons/text.png", Sizes: []string{"any"}},
			},
		}},
	}
	payloads := []struct {
		name  string
		value agent.Payload
	}{
		{
			name: "tool call",
			value: agent.ToolCallPayload{
				ToolCallID: "tool-1",
				Kind:       agent.ToolKindRead,
				ToolName:   "read_file",
				Provider:   agent.ToolProviderAgent,
				RawInput:   map[string]any{"precise": json.Number("9007199254740993")},
				Content:    content,
				Status:     "in_progress",
			},
		},
		{
			name: "tool result",
			value: agent.ToolResultPayload{
				ToolCallID: "tool-1",
				Kind:       agent.ToolKindRead,
				ToolName:   "read_file",
				Provider:   agent.ToolProviderAgent,
				Content:    content,
				Status:     "completed",
			},
		},
	}

	for _, tt := range payloads {
		t.Run(tt.name, func(t *testing.T) {
			original := validEvent("tool-1", tt.value)
			encoded, err := json.Marshal(original)
			require.NoError(t, err)

			var decoded agent.Event
			require.NoError(t, json.Unmarshal(encoded, &decoded))
			assert.Equal(t, original.Payload, decoded.Payload)
			assert.Equal(t, original.Native, decoded.Native)
		})
	}
}

func TestEventJSONRoundTripsEveryPayloadBranch(t *testing.T) {
	running := agent.StateRunning
	title := "Session title"
	now := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	payloads := []struct {
		name   string
		itemID string
		value  agent.Payload
	}{
		{
			name:   "user message",
			itemID: "item-1",
			value:  agent.UserMessage{MessageID: "message-1", Content: textContent("hello")},
		},
		{
			name:   "agent message",
			itemID: "item-2",
			value:  agent.AgentMessage{MessageID: "message-2", Content: textContent("hello")},
		},
		{
			name:   "agent thinking",
			itemID: "item-3",
			value:  agent.AgentThinking{MessageID: "message-3", Content: textContent("thinking")},
		},
		{
			name:   "tool call",
			itemID: "tool-1",
			value: agent.ToolCallPayload{
				ToolCallID: "tool-1",
				Kind:       agent.ToolKindExecute,
				ToolName:   "exec_command",
				Provider:   agent.ToolProviderAgent,
				RawInput:   map[string]any{"command": "go test"},
				Content:    textContent("running"),
				Status:     "in_progress",
			},
		},
		{
			name:   "tool result",
			itemID: "tool-1",
			value: agent.ToolResultPayload{
				ToolCallID: "tool-1",
				Kind:       agent.ToolKindExecute,
				ToolName:   "exec_command",
				Provider:   agent.ToolProviderAgent,
				RawInput:   ptr[any](map[string]any{"command": "go test"}),
				RawOutput:  ptr[any]("ok"),
				Content:    textContent("done"),
				Status:     "completed",
			},
		},
		{
			name:   "message chunk",
			itemID: "item-4",
			value:  agent.MessageChunk{MessageID: "message-4", Content: textContent("chunk")},
		},
		{
			name:   "thinking chunk",
			itemID: "item-5",
			value:  agent.ThinkingChunk{MessageID: "message-5", Content: textContent("chunk")},
		},
		{
			name:   "tool chunk",
			itemID: "tool-2",
			value:  agent.ToolChunkPayload{ToolCallID: "tool-2", Content: textContent("chunk")},
		},
		{
			name:  "state update",
			value: agent.StateUpdatePayload{SessionStatus: agent.SessionStatus{State: running, Background: []agent.BackgroundWork{}}, PreviousState: agent.StateUnknown},
		},
		{
			name:  "session error",
			value: agent.SessionErrorPayload{Message: "failed", Reason: "native"},
		},
		{
			name:  "unsupported native event",
			value: agent.NativeEventPayload{Reason: agent.NativeEventUnsupported},
		},
		{
			name:  "info update",
			value: agent.InfoUpdatePayload{Title: &title, UpdatedAt: &now},
		},
		{
			name: "config update",
			value: agent.ConfigOptionUpdatePayload{
				ConfigOptions: []agent.ConfigOption{
					{
						ID:           "model",
						Name:         "Model",
						Type:         "select",
						CurrentValue: "gpt-6",
						Options: []agent.ConfigOptionValue{
							{Value: "gpt-6", Name: "GPT-6"},
						},
					},
				},
			},
		},
		{
			name: "commands update",
			value: agent.AvailableCommandsUpdatePayload{
				AvailableCommands: []agent.AvailableCommand{{Name: "help", Description: "Show help"}},
			},
		},
		{
			name: "usage update",
			value: agent.UsageUpdatePayload{
				Context: contextUsageForTest(10),
			},
		},
		{
			name: "interaction requested",
			value: agent.InteractionRequestedPayload{
				Interaction: "interaction-1",
				Request: agent.InteractionRequest{
					Kind:       agent.InteractionPermission,
					ToolCallID: "tool-1",
					Options: []agent.PermissionOption{
						{OptionID: "allow", Name: "Allow", Kind: agent.PermissionAllowOnce},
					},
					Content: textContent("run?"),
				},
				Blocking: true,
			},
		},
		{
			name: "interaction closed",
			value: agent.InteractionClosedPayload{
				Interaction: "interaction-1",
				Outcome:     agent.InteractionAnswered,
			},
		},
	}

	for _, tc := range payloads {
		t.Run(tc.name, func(t *testing.T) {
			original := validEvent(tc.itemID, tc.value)
			if original.Type() == agent.EventSessionNativeEvent {
				original.Native = &agent.NativeEvent{AgentType: "claude", Raw: json.RawMessage(`{"type":"system","subtype":"future_event"}`)}
			}
			encoded, err := json.Marshal(original)
			require.NoError(t, err)

			var decoded agent.Event
			require.NoError(t, json.Unmarshal(encoded, &decoded))
			assert.Equal(t, original.Type(), decoded.Type())
			assert.Equal(t, original.Payload, decoded.Payload)
			assert.Equal(t, original.Native, decoded.Native)
		})
	}
}

func TestStateUpdateEventDefaultsPreviousStateOnMarshal(t *testing.T) {
	event := validEvent("", agent.StateUpdatePayload{SessionStatus: agent.SessionStatus{State: agent.StateRunning, Background: []agent.BackgroundWork{}}})
	encoded, err := json.Marshal(event)
	require.NoError(t, err)
	var decoded agent.Event
	require.NoError(t, json.Unmarshal(encoded, &decoded))
	assert.Equal(t, agent.StateUpdatePayload{
		SessionStatus: agent.SessionStatus{State: agent.StateRunning, Background: []agent.BackgroundWork{}}, PreviousState: agent.StateUnknown,
	}, decoded.Payload)
}

func TestToolIdentityJSONContract(t *testing.T) {
	provider := agent.ToolProvider("mcp:filesystem:prod")
	call := validEvent("tool-1", agent.ToolCallPayload{
		ToolCallID: "tool-1",
		Kind:       agent.ToolKindRead,
		ToolName:   "mcp__filesystem__read_file",
		Provider:   provider,
		RawInput:   map[string]any{"path": "a.txt"},
		Status:     "in_progress",
	})
	result := validEvent("tool-1", agent.ToolResultPayload{
		ToolCallID: "tool-1",
		Kind:       agent.ToolKindRead,
		ToolName:   "mcp__filesystem__read_file",
		Provider:   provider,
		RawOutput:  ptr[any]("contents"),
		Status:     "completed",
	})

	for _, event := range []agent.Event{call, result} {
		encoded, err := json.Marshal(event)
		require.NoError(t, err)

		var envelope struct {
			Payload map[string]json.RawMessage `json:"payload"`
		}
		require.NoError(t, json.Unmarshal(encoded, &envelope))
		assert.JSONEq(t, `"read"`, string(envelope.Payload["kind"]))
		assert.JSONEq(
			t,
			`"mcp__filesystem__read_file"`,
			string(envelope.Payload["toolName"]),
		)
		assert.JSONEq(t, `"mcp:filesystem:prod"`, string(envelope.Payload["provider"]))
		assert.NotContains(t, envelope.Payload, "name")
		assert.NotContains(t, envelope.Payload, "id")
		assert.JSONEq(t, `"tool-1"`, string(envelope.Payload["toolCallId"]))

		var decoded agent.Event
		require.NoError(t, json.Unmarshal(encoded, &decoded))
		assert.Equal(t, event.Payload, decoded.Payload)
		switch payload := decoded.Payload.(type) {
		case agent.ToolCallPayload:
			assert.Equal(t, provider, payload.Provider)
		case agent.ToolResultPayload:
			assert.Equal(t, provider, payload.Provider)
		default:
			t.Fatalf("unexpected payload type %T", decoded.Payload)
		}
	}

	chunk := validEvent("tool-1", agent.ToolChunkPayload{
		ToolCallID: "tool-1",
		Content:    textContent(`{"path"`),
	})
	encoded, err := json.Marshal(chunk)
	require.NoError(t, err)
	var envelope struct {
		Payload map[string]json.RawMessage `json:"payload"`
	}
	require.NoError(t, json.Unmarshal(encoded, &envelope))
	require.Len(t, envelope.Payload, 2)
	assert.Contains(t, envelope.Payload, "toolCallId")
	assert.Contains(t, envelope.Payload, "content")

	var decodedChunk agent.Event
	err = json.Unmarshal(eventJSONForPayload(
		t,
		agent.EventAgentToolCallChunk,
		"tool-1",
		`{
			"toolCallId":"tool-1",
			"content":[{"type":"text","text":"chunk"}],
			"kind":"read",
			"toolName":"Read",
			"provider":"agent"
		}`,
	), &decodedChunk)
	require.Error(t, err)
	assert.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
}

func TestEventJSONRejectsInvalidToolIdentity(t *testing.T) {
	tests := []struct {
		name   string
		call   string
		result string
	}{
		{
			name:   "legacy id",
			call:   `{"id":"tool-1","kind":"read","toolName":"Read","provider":"agent","rawInput":null}`,
			result: `{"id":"tool-1","kind":"read","toolName":"Read","provider":"agent","status":"completed"}`,
		},
		{
			name:   "missing tool name",
			call:   `{"toolCallId":"tool-1","kind":"read","provider":"agent","rawInput":null}`,
			result: `{"toolCallId":"tool-1","kind":"read","provider":"agent","status":"completed"}`,
		},
		{
			name:   "null tool name",
			call:   `{"toolCallId":"tool-1","kind":"read","toolName":null,"provider":"agent","rawInput":null}`,
			result: `{"toolCallId":"tool-1","kind":"read","toolName":null,"provider":"agent","status":"completed"}`,
		},
		{
			name:   "empty tool name",
			call:   `{"toolCallId":"tool-1","kind":"read","toolName":"","provider":"agent","rawInput":null}`,
			result: `{"toolCallId":"tool-1","kind":"read","toolName":"","provider":"agent","status":"completed"}`,
		},
		{
			name:   "missing provider",
			call:   `{"toolCallId":"tool-1","kind":"read","toolName":"Read","rawInput":null}`,
			result: `{"toolCallId":"tool-1","kind":"read","toolName":"Read","status":"completed"}`,
		},
		{
			name:   "null provider",
			call:   `{"toolCallId":"tool-1","kind":"read","toolName":"Read","provider":null,"rawInput":null}`,
			result: `{"toolCallId":"tool-1","kind":"read","toolName":"Read","provider":null,"status":"completed"}`,
		},
		{
			name:   "empty provider",
			call:   `{"toolCallId":"tool-1","kind":"read","toolName":"Read","provider":"","rawInput":null}`,
			result: `{"toolCallId":"tool-1","kind":"read","toolName":"Read","provider":"","status":"completed"}`,
		},
		{
			name:   "empty MCP server",
			call:   `{"toolCallId":"tool-1","kind":"read","toolName":"Read","provider":"mcp:","rawInput":null}`,
			result: `{"toolCallId":"tool-1","kind":"read","toolName":"Read","provider":"mcp:","status":"completed"}`,
		},
		{
			name:   "unknown provider",
			call:   `{"toolCallId":"tool-1","kind":"read","toolName":"Read","provider":"plugin","rawInput":null}`,
			result: `{"toolCallId":"tool-1","kind":"read","toolName":"Read","provider":"plugin","status":"completed"}`,
		},
		{
			name:   "missing kind",
			call:   `{"toolCallId":"tool-1","toolName":"Read","provider":"agent","rawInput":null}`,
			result: `{"toolCallId":"tool-1","toolName":"Read","provider":"agent","status":"completed"}`,
		},
		{
			name:   "null kind",
			call:   `{"toolCallId":"tool-1","kind":null,"toolName":"Read","provider":"agent","rawInput":null}`,
			result: `{"toolCallId":"tool-1","kind":null,"toolName":"Read","provider":"agent","status":"completed"}`,
		},
		{
			name:   "empty kind",
			call:   `{"toolCallId":"tool-1","kind":"","toolName":"Read","provider":"agent","rawInput":null}`,
			result: `{"toolCallId":"tool-1","kind":"","toolName":"Read","provider":"agent","status":"completed"}`,
		},
		{
			name:   "unknown kind",
			call:   `{"toolCallId":"tool-1","kind":"command","toolName":"Read","provider":"agent","rawInput":null}`,
			result: `{"toolCallId":"tool-1","kind":"command","toolName":"Read","provider":"agent","status":"completed"}`,
		},
		{
			name:   "legacy name member",
			call:   `{"toolCallId":"tool-1","kind":"read","toolName":"Read","provider":"agent","name":"Read","rawInput":null}`,
			result: `{"toolCallId":"tool-1","kind":"read","toolName":"Read","provider":"agent","name":"Read","status":"completed"}`,
		},
	}

	for _, tt := range tests {
		for _, scenario := range []struct {
			name      string
			eventType agent.EventType
			payload   string
		}{
			{
				name:      "call",
				eventType: agent.EventAgentToolCall,
				payload:   tt.call,
			},
			{
				name:      "result",
				eventType: agent.EventAgentToolResult,
				payload:   tt.result,
			},
		} {
			t.Run(scenario.name+"/"+tt.name, func(t *testing.T) {
				var event agent.Event
				err := json.Unmarshal(
					eventJSONForPayload(t, scenario.eventType, "tool-1", scenario.payload),
					&event,
				)

				require.Error(t, err)
				assert.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
			})
		}
	}
}

func textContent(text string) []agent.ContentBlock {
	return []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: text}}}
}

func validEvent(itemID string, payload agent.Payload) agent.Event {
	return agent.Event{
		EventID:   validEventID,
		SessionID: "session-1",
		Time:      time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC),
		ItemID:    itemID,
		Payload:   payload,
	}
}

func withEvent(event agent.Event, mutate func(*agent.Event)) agent.Event {
	mutate(&event)
	return event
}

func eventJSONForPayload(
	t *testing.T,
	eventType agent.EventType,
	itemID string,
	payload string,
) []byte {
	t.Helper()
	data, err := json.Marshal(map[string]any{
		"eventId":   validEventID,
		"sessionId": "session-1",
		"time":      "2026-11-07T09:00:00Z",
		"itemId":    itemID,
		"type":      eventType,
		"payload":   json.RawMessage(payload),
	})
	require.NoError(t, err)
	return data
}

func ptr[T any](value T) *T {
	return new(value)
}
