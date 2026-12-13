package agentclaude

import (
	"context"
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/claude"
)

func (s *session) updateState(state agent.SessionState) (*agent.SessionState, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.updateStateLocked(state)
}

func TestUnknownStateClearsPreviousStateAndRemainsActive(t *testing.T) {
	session := &session{}
	previous, cleared := session.updateState(agent.StateRequiresAction)
	assert.Nil(t, previous)
	assert.Empty(t, cleared)

	previous = session.markUnknownState()
	require.NotNil(t, previous)
	assert.Equal(t, agent.StateRequiresAction, *previous)
	assert.True(t, session.workActive)
	assert.Nil(t, session.state)

	previous, cleared = session.updateState(agent.StateIdle)
	assert.Nil(t, previous)
	assert.Empty(t, cleared)
	assert.False(t, session.workActive)
}

func TestStartOrSteerRefusesConcurrentOrUnknownWrite(t *testing.T) {
	tests := []struct {
		name  string
		setup func(*session)
	}{
		{
			name:  "concurrent write",
			setup: func(s *session) { s.submitting = true },
		},
		{
			name:  "unknown write",
			setup: func(s *session) { s.submitUnknown = true },
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			session := &session{provider: New(Config{})}
			test.setup(session)

			receipt, err := session.StartOrSteer(context.Background(), agent.Input{
				Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "retained"}}},
			})
			require.NoError(t, err)
			assert.Equal(t, agent.InputNotApplied, receipt.Result)
			assert.Empty(t, receipt.Submission)
			require.NotNil(t, receipt.Acceptance.Sent)
			assert.False(t, *receipt.Acceptance.Sent)
			assert.Nil(t, receipt.Acceptance.NativeAccepted)
			assert.Nil(t, receipt.Acceptance.NativeRecorded)
		})
	}
}

func TestKnownNativeStateClearsUnknownWrite(t *testing.T) {
	session := &session{submitUnknown: true}
	session.updateState(agent.StateRunning)
	assert.True(t, session.submitUnknown)

	session.updateState(agent.StateIdle)
	assert.False(t, session.submitUnknown)

	session.submitUnknown = true
	session.markUnknownState()
	assert.True(t, session.submitUnknown)
}

func TestUnknownWriteRemainsLatchedAfterRunningState(t *testing.T) {
	session := &session{}
	stateVersion := session.stateVersion

	session.updateState(agent.StateRunning)
	session.finishInputWrite(true, stateVersion)

	assert.True(t, session.submitUnknown)
	assert.True(t, session.workActive)
}

func TestRelationshipObservationBecomesDiagnosticGap(t *testing.T) {
	session := &session{id: "native-session"}
	received := claude.Received{
		Kind: claude.ReceivedObservation,
		Observation: &claude.Observation{
			Reason:   "tool-owner-unconfirmed",
			Evidence: "native-tool-use",
			Source: claude.SubagentIdentity{
				SessionID: "native-session",
				ToolUseID: "tool-1",
			},
			Parent: &claude.SubagentIdentity{
				SessionID: "native-session",
				TaskID:    "task-1",
			},
		},
	}

	events, err := session.convertReceived(received)
	require.NoError(t, err)
	require.Len(t, events, 1)
	payload, ok := events[0].Payload.(agent.SessionErrorPayload)
	require.True(t, ok)
	assert.Equal(t, "native_relationship_gap", payload.Reason)
	meta := requireClaudeEventMeta(t, events[0])
	assert.Equal(t, "tool-owner-unconfirmed", meta["observationReason"])
	assert.Equal(t, "native-tool-use", meta["evidence"])
	assert.Equal(t, "tool-1", meta["source"].(map[string]any)["toolUseId"])
	assert.Equal(t, "task-1", meta["parent"].(map[string]any)["taskId"])

	for _, reason := range []string{"member-confirmed", "parent-confirmed"} {
		t.Run(reason, func(t *testing.T) {
			confirmed := received
			confirmed.Observation = &claude.Observation{Reason: reason}
			events, err := session.convertReceived(confirmed)
			require.NoError(t, err)
			assert.Empty(t, events)
		})
	}
}

func TestForwardingNotConfirmedRemainsDiagnosticGap(t *testing.T) {
	session := &session{id: "native-session"}
	events, err := session.convertReceived(claude.Received{
		Kind: claude.ReceivedObservation,
		Observation: &claude.Observation{
			Reason:   "forwarding-not-confirmed",
			Evidence: "native-subagent-forwarding",
			Source: claude.SubagentIdentity{
				SessionID: "native-session",
				TaskID:    "task-1",
			},
		},
	})
	require.NoError(t, err)
	require.Len(t, events, 1)
	payload, ok := events[0].Payload.(agent.SessionErrorPayload)
	require.True(t, ok)
	assert.Equal(t, "native_relationship_gap", payload.Reason)
	meta := requireClaudeEventMeta(t, events[0])
	assert.Equal(t, "forwarding-not-confirmed", meta["observationReason"])
	assert.Equal(t, "native-subagent-forwarding", meta["evidence"])
	assert.Equal(t, "task-1", meta["source"].(map[string]any)["taskId"])
}

func TestUserMessageTextBlocksRemainOneContentArray(t *testing.T) {
	session := &session{id: "native-session"}
	events, err := session.userEvent(claude.Received{
		Source: claude.SubagentIdentity{
			SessionID:     "native-session",
			AssociationID: "task:task-1",
			TaskID:        "task-1",
			ToolUseID:     "tool-1",
		},
		Parent: &claude.SubagentIdentity{
			SessionID: "native-session",
			TaskID:    "parent-task",
		},
		Event: &claude.Event{
			Type: "user",
			UUID: "event-uuid",
			User: &claude.Message{
				ID: "user-message",
				Content: claude.Content{Blocks: []claude.ContentBlock{
					{
						Type: "text",
						Text: &claude.TextBlock{Text: "child prompt"},
					},
					{
						Type: "text",
						Text: &claude.TextBlock{Text: "additional context"},
					},
				}},
			},
		},
	})
	require.NoError(t, err)
	require.Len(t, events, 1)
	assert.Equal(t, agent.EventUserMessage, events[0].Type())
	assert.Equal(t, "user-message", events[0].Payload.(agent.UserMessage).MessageID)
	assert.Equal(t, agent.UserMessage{
		MessageID: "user-message",
		Content: []agent.ContentBlock{
			{Text: &agent.ContentBlockText{Text: "child prompt"}},
			{Text: &agent.ContentBlockText{Text: "additional context"}},
		},
	}, events[0].Payload)
	meta := requireClaudeEventMeta(t, events[0])
	assert.Equal(t, 2, meta["blockCount"])
	assert.Equal(t, "task-1", meta["source"].(map[string]any)["taskId"])
	assert.Equal(t, "parent-task", meta["parent"].(map[string]any)["taskId"])
}

func TestMixedUserContentIsUnsupported(t *testing.T) {
	tests := []struct {
		name   string
		blocks []claude.ContentBlock
	}{
		{
			name: "text tool result text",
			blocks: []claude.ContentBlock{
				{
					Type: "text",
					Text: &claude.TextBlock{Text: "inspect the file"},
				},
				{
					Type: "tool_result",
					ToolResult: &claude.ToolResultBlock{
						ToolUseID: "tool-1",
						Content:   json.RawMessage(`"file contents"`),
					},
				},
				{
					Type: "text",
					Text: &claude.TextBlock{Text: "then summarize it"},
				},
			},
		},
		{
			name: "tool result before text",
			blocks: []claude.ContentBlock{
				{
					Type: "tool_result",
					ToolResult: &claude.ToolResultBlock{
						ToolUseID: "tool-1",
						Content:   json.RawMessage(`"file contents"`),
					},
				},
				{
					Type: "text",
					Text: &claude.TextBlock{Text: "summarize it"},
				},
			},
		},
		{
			name: "text and non-text tool result",
			blocks: []claude.ContentBlock{
				{
					Type: "text",
					Text: &claude.TextBlock{Text: "inspect the image"},
				},
				{
					Type: "tool_result",
					ToolResult: &claude.ToolResultBlock{
						ToolUseID: "tool-1",
						Content:   json.RawMessage(`[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AA=="}}]`),
					},
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			session := &session{
				id: "native-session",
				calls: map[string]claudeCall{"tool-1": {
					identity: claudeToolIdentity{
						kind:     agent.ToolKindRead,
						toolName: "Read",
						provider: agent.ToolProviderAgent,
					},
				}},
			}
			events, err := session.userEvent(claude.Received{
				Event: &claude.Event{
					Type: "user",
					UUID: "event-uuid",
					User: &claude.Message{
						ID:      "mixed-message",
						Content: claude.Content{Blocks: tt.blocks},
					},
				},
			})
			require.NoError(t, err)
			require.Len(t, events, 1)
			assert.Equal(t, agent.EventSessionError, events[0].Type())
			assert.Empty(t, events[0].ItemID)
			assert.Equal(t, agent.SessionErrorPayload{
				Message: "Claude user message mixes text and tool_result blocks",
				Reason:  "user_message_mixed_content_unsupported",
			}, events[0].Payload)
			meta := requireClaudeEventMeta(t, events[0])
			assert.Equal(t, len(tt.blocks), meta["blockCount"])
		})
	}
}

func TestToolResultNonTextContentIsUnsupported(t *testing.T) {
	session := &session{
		id: "native-session",
		calls: map[string]claudeCall{"tool-1": {
			identity: claudeToolIdentity{
				kind:     agent.ToolKindRead,
				toolName: "Read",
				provider: agent.ToolProviderAgent,
			},
		}},
	}
	raw := json.RawMessage(`{"type":"user","uuid":"event-uuid","message":{"id":"result-message","content":[{"type":"tool_result","tool_use_id":"tool-1","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AA=="}}]}]}}`)
	events, err := session.userEvent(claude.Received{
		Event: &claude.Event{
			Type: "user",
			UUID: "event-uuid",
			Raw:  raw,
			User: &claude.Message{
				ID: "result-message",
				Content: claude.Content{Blocks: []claude.ContentBlock{{
					Type: "tool_result",
					ToolResult: &claude.ToolResultBlock{
						ToolUseID: "tool-1",
						Content:   json.RawMessage(`[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AA=="}}]`),
					},
				}}},
			},
		},
	})
	require.NoError(t, err)
	require.Len(t, events, 1)
	assert.Equal(t, agent.EventSessionUnsupportedNativeEvent, events[0].Type())
	payload, ok := events[0].Payload.(agent.UnsupportedNativeEventPayload)
	require.True(t, ok)
	assert.Equal(t, "claude", payload.AgentType)
	assert.JSONEq(t, string(raw), string(payload.Raw))
	meta := requireClaudeEventMeta(t, events[0])
	assert.Equal(t, "tool-1", meta["toolUseId"])
	assert.Equal(t, "user", meta["nativeType"])
	assert.Equal(t, "tool_result", meta["nativeSubtype"])
}

func TestMalformedToolResultContentRemainsError(t *testing.T) {
	cases := map[string]string{
		"wrong outer shape":              `{"type":"image"}`,
		"missing block type":             `[{}]`,
		"null block":                     `[null]`,
		"null block type":                `[{"type":null}]`,
		"non-string block type":          `[{"type":42}]`,
		"empty block type":               `[{"type":""}]`,
		"missing text":                   `[{"type":"text"}]`,
		"invalid text after nontext":     `[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AA=="}},{"type":"text","text":null}]`,
		"missing block type after image": `[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AA=="}},{}]`,
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			session := &session{
				id: "native-session",
				calls: map[string]claudeCall{"tool-1": {
					identity: claudeToolIdentity{
						kind:     agent.ToolKindRead,
						toolName: "Read",
						provider: agent.ToolProviderAgent,
					},
				}},
			}
			raw := json.RawMessage(`{"type":"user","uuid":"event-uuid","message":{"id":"result-message","content":[{"type":"tool_result","tool_use_id":"tool-1","content":` + content + `}]}}`)
			events, err := session.userEvent(claude.Received{
				Event: &claude.Event{
					Type: "user",
					UUID: "event-uuid",
					Raw:  raw,
					User: &claude.Message{
						ID: "result-message",
						Content: claude.Content{Blocks: []claude.ContentBlock{{
							Type: "tool_result",
							ToolResult: &claude.ToolResultBlock{
								ToolUseID: "tool-1",
								Content:   json.RawMessage(content),
							},
						}}},
					},
				},
			})
			require.NoError(t, err)
			require.Len(t, events, 1)
			require.Equal(t, agent.EventSessionError, events[0].Type())
			payload, ok := events[0].Payload.(agent.SessionErrorPayload)
			require.True(t, ok)
			assert.Equal(t, "tool_result_content_unsupported", payload.Reason)
			assert.Equal(t, "tool-1", requireClaudeEventMeta(t, events[0])["toolUseId"])
		})
	}
}

func TestToolResultWithoutIdentityRemainsError(t *testing.T) {
	session := &session{id: "native-session"}
	raw := json.RawMessage(`{"type":"user","uuid":"event-uuid","message":{"id":"result-message","content":[{"type":"tool_result","content":"ok"}]}}`)
	var event claude.Event
	require.NoError(t, json.Unmarshal(raw, &event))
	events, err := session.userEvent(claude.Received{Event: &event})
	require.NoError(t, err)
	require.Len(t, events, 1)
	require.Equal(t, agent.EventSessionError, events[0].Type())
	payload, ok := events[0].Payload.(agent.SessionErrorPayload)
	require.True(t, ok)
	assert.Equal(t, "tool_result_identity_missing", payload.Reason)
}

func TestUserTextBlockWithoutContentRemainsError(t *testing.T) {
	session := &session{id: "native-session"}
	raw := json.RawMessage(`{"type":"user","uuid":"event-uuid","message":{"id":"text-message","content":[{"type":"text"}]}}`)
	events, err := session.userEvent(claude.Received{
		Event: &claude.Event{
			Type: "user",
			UUID: "event-uuid",
			Raw:  raw,
			User: &claude.Message{
				ID: "text-message",
				Content: claude.Content{Blocks: []claude.ContentBlock{{
					Type: "text",
				}}},
			},
		},
	})
	require.NoError(t, err)
	require.Len(t, events, 1)
	assert.Equal(t, agent.EventSessionError, events[0].Type())
	payload, ok := events[0].Payload.(agent.SessionErrorPayload)
	require.True(t, ok)
	assert.Equal(t, "user_text_block_missing", payload.Reason)
}

func TestMixedUserContentReportsUnsupportedBlockWithoutDroppingText(t *testing.T) {
	session := &session{id: "native-session"}
	raw := json.RawMessage(`{"type":"user","uuid":"event-uuid","message":{"id":"mixed-message","content":[{"type":"text","text":"describe this"},{"type":"image"}]}}`)
	events, err := session.userEvent(claude.Received{
		Event: &claude.Event{
			Type: "user",
			UUID: "event-uuid",
			Raw:  raw,
			User: &claude.Message{
				ID: "mixed-message",
				Content: claude.Content{Blocks: []claude.ContentBlock{
					{
						Type: "text",
						Text: &claude.TextBlock{Text: "describe this"},
					},
					{Type: "image", Raw: json.RawMessage(`{"type":"image"}`)},
				}},
			},
		},
	})
	require.NoError(t, err)
	require.Len(t, events, 2)
	assert.Equal(t, agent.EventUserMessage, events[0].Type())
	assert.Equal(t, agent.UnsupportedNativeEventPayload{
		AgentType: "claude", Raw: raw,
	}, events[1].Payload)
	meta := requireClaudeEventMeta(t, events[1])
	assert.Equal(t, "image", meta["blockType"])
}

func TestDecodeContextSummary(t *testing.T) {
	at := time.Unix(1, 0)
	for _, raw := range []string{`{}`, `null`, `{"totalTokens":-1}`, `{"totalTokens":9223372036854775808}`} {
		assert.Nil(t, decodeContextSummary(json.RawMessage(raw), at), "%s", raw)
	}
	assert.Equal(t, &agent.ContextUsagePayload{State: agent.ContextUsageUnknown, ObservedAt: at},
		decodeContextSummary(json.RawMessage(`{"totalTokens":null,"maxTokens":1}`), at))
	assert.Equal(t, &agent.ContextUsagePayload{State: agent.ContextUsageAvailable, ObservedAt: at, UsedTokens: new(int64(0))},
		decodeContextSummary(json.RawMessage(`{"totalTokens":0,"maxTokens":null,"percentage":12,"model":null}`), at))
}

func TestSuccessfulResultReportsAttachmentTotals(t *testing.T) {
	session := &session{id: "native-session"}
	events := convertUsageResult(t, session, `{"type":"result","subtype":"success","modelUsage":{"synthetic-model":
		{"inputTokens":7,"outputTokens":3,"cacheReadInputTokens":0,"cacheCreationInputTokens":0,"costUSD":0.25}}}`)
	require.Len(t, events, 1)
	assert.Equal(t, agent.EventSessionUsageUpdate, events[0].Type())
	assert.Equal(t, agent.UsageUpdatePayload{
		Totals: &agent.TotalsPayload{
			Scope:       agent.UsageScopeAttachment,
			Coverage:    agent.UsageCoverageNative,
			TotalTokens: new(int64(10)),
			Cost: &agent.UsageCost{
				Amount:   json.Number("0.25"),
				Currency: "USD",
			},
		},
	}, events[0].Payload)
}

func TestResultUsageFiltersCountAndCostIndependently(t *testing.T) {
	tests := []struct {
		name   string
		fields string
		tokens *int64
		cost   json.Number
	}{
		{
			name: "invalid cost keeps tokens", tokens: new(int64(10)),
			fields: `"total_cost_usd":1e999,"modelUsage":{"m":{"inputTokens":7,"outputTokens":3,"cacheReadInputTokens":0,"cacheCreationInputTokens":0,"costUSD":-0.25}}`,
		},
		{
			name: "negative or overflow keeps cost", cost: "0.25",
			fields: `"total_cost_usd":0.25,"modelUsage":{"m":{"inputTokens":9223372036854775808},"n":{"inputTokens":-1}}`,
		},
		{
			name: "missing field keeps cost", cost: "0.25",
			fields: `"modelUsage":{"m":{"inputTokens":0,"outputTokens":0,"cacheReadInputTokens":0,"costUSD":0.25}}`,
		},
		{
			name: "null keeps cost", cost: "0.25",
			fields: `"total_cost_usd":0.25,"modelUsage":{"m":{"inputTokens":0,"outputTokens":null,"cacheReadInputTokens":0,"cacheCreationInputTokens":0}}`,
		},
		{
			name: "explicit zeros remain present", tokens: new(int64(0)), cost: "0",
			fields: `"total_cost_usd":0,"modelUsage":{"m":{"inputTokens":0,"outputTokens":0,"cacheReadInputTokens":0,"cacheCreationInputTokens":0}}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			session := &session{id: "native-session", resume: &resumeTarget{}, usageVersion: claude.MinimumCLIVersion}
			events := convertUsageResult(t, session, `{"type":"result","subtype":"success",`+tt.fields+`}`)
			require.Len(t, events, 1)
			usage := events[0].Payload.(agent.UsageUpdatePayload)
			require.NotNil(t, usage.Totals)
			assert.Equal(t, agent.UsageScopeSession, usage.Totals.Scope)
			assert.Equal(t, tt.tokens, usage.Totals.TotalTokens)
			if tt.cost == "" {
				assert.Nil(t, usage.Totals.Cost)
			} else {
				assert.Equal(t, &agent.UsageCost{Amount: tt.cost, Currency: "USD"}, usage.Totals.Cost)
			}
		})
	}
	for _, version := range []string{"", "2.1.340", "2.1.342", "2.1.341+other"} {
		unverified := &session{id: "native-session", resume: &resumeTarget{}, usageVersion: version}
		assert.Empty(t, convertUsageResult(t, unverified, `{"type":"result","subtype":"success","total_cost_usd":1}`))
	}
}

func convertUsageResult(t *testing.T, session *session, raw string) []agent.Event {
	t.Helper()
	frame, err := claude.ParseEvent([]byte(raw))
	require.NoError(t, err)
	events, err := session.convertEvent(claude.Received{Kind: claude.ReceivedNative, Event: &frame, Raw: []byte(raw)})
	require.NoError(t, err)
	return events
}

func TestFailedResultOmitsUsage(t *testing.T) {
	session := &session{id: "native-session"}
	events, err := session.resultEvent(claude.Received{
		Event: &claude.Event{
			Type: "result",
			Result: &claude.ResultEvent{
				IsError: true,
				Result:  "failed",
				ModelUsage: map[string]claude.ModelUsage{
					"synthetic-model": {InputTokens: 10, Raw: json.RawMessage(`{"costUSD":1}`)},
				},
			},
		},
	})
	require.NoError(t, err)
	require.Len(t, events, 1)
	assert.Equal(t, agent.EventSessionError, events[0].Type())
}

func TestAbortedAssistantFrameBecomesGap(t *testing.T) {
	session := &session{id: "native-session"}
	events, err := session.assistantEvent(claude.Received{
		Event: &claude.Event{
			Type:      "assistant",
			UUID:      "aborted-frame",
			Raw:       json.RawMessage(`{"type":"assistant","aborted":true}`),
			Assistant: &claude.Message{ID: "aborted-response"},
		},
	})
	require.NoError(t, err)
	require.Len(t, events, 1)
	payload, ok := events[0].Payload.(agent.SessionErrorPayload)
	require.True(t, ok)
	assert.Equal(t, "assistant_aborted", payload.Reason)
}

func TestVisibleBlockTextDistinguishesLegalEmptyFromMalformed(t *testing.T) {
	tests := []struct {
		name  string
		block string
		kind  string
		text  string
		valid bool
	}{
		{
			name:  "legal empty text",
			block: `{"type":"text","text":""}`,
			kind:  "text",
			valid: true,
		},
		{
			name:  "missing text",
			block: `{"type":"text"}`,
			kind:  "text",
		},
		{
			name:  "null text",
			block: `{"type":"text","text":null}`,
			kind:  "text",
		},
		{
			name:  "wrong text type",
			block: `{"type":"text","text":1}`,
			kind:  "text",
		},
		{
			name:  "legal empty thinking",
			block: `{"type":"thinking","thinking":""}`,
			kind:  "thinking",
			valid: true,
		},
		{
			name:  "null thinking",
			block: `{"type":"thinking","thinking":null}`,
			kind:  "thinking",
		},
		{
			name:  "other block",
			block: `{"type":"tool_use","id":"tool-1"}`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var block map[string]json.RawMessage
			require.NoError(t, json.Unmarshal([]byte(test.block), &block))
			kind, text, valid := visibleBlockText(block)
			assert.Equal(t, test.kind, kind)
			assert.Equal(t, test.text, text)
			assert.Equal(t, test.valid, valid)
		})
	}
}

func TestMalformedAssistantBlockBecomesGap(t *testing.T) {
	session := &session{id: "native-session"}
	events, err := session.assistantEvent(claude.Received{
		Event: &claude.Event{
			Type: "assistant",
			UUID: "malformed-frame",
			Assistant: &claude.Message{
				ID: "response-malformed",
				Content: claude.Content{
					Raw: json.RawMessage(`[{"type":"text","text":null,"apiBlockIndex":0}]`),
				},
			},
		},
	})
	require.NoError(t, err)
	require.Len(t, events, 1)
	payload, ok := events[0].Payload.(agent.SessionErrorPayload)
	require.True(t, ok)
	assert.Equal(t, "assistant_block_content_invalid", payload.Reason)
	meta := requireClaudeEventMeta(t, events[0])
	assert.Equal(t, "text", meta["blockType"])
	assert.Equal(t, 0, meta["blockIndex"])
	state := session.blocks[claudeBlockKey{
		response: "response-malformed",
		index:    0,
	}]
	assert.Nil(t, state)
}

func TestEmptyAssistantBlockCompletesWithoutEvent(t *testing.T) {
	session := &session{id: "native-session"}
	events, err := session.assistantEvent(claude.Received{
		Event: &claude.Event{
			Type: "assistant",
			UUID: "empty-frame",
			Assistant: &claude.Message{
				ID: "response-empty",
				Content: claude.Content{
					Raw: json.RawMessage(`[{"type":"text","text":"","apiBlockIndex":0}]`),
				},
			},
		},
	})
	require.NoError(t, err)
	assert.Empty(t, events)
	state := session.blocks[claudeBlockKey{
		response: "response-empty",
		index:    0,
	}]
	require.NotNil(t, state)
	assert.True(t, state.completed)
	assert.Empty(t, state.completedText)
}

func TestNewResponseReleasesPreviousBlockState(t *testing.T) {
	session := &session{}
	first := claudeBlockKey{parent: "agent-1", response: "response-1", index: 0}
	second := claudeBlockKey{parent: "agent-1", response: "response-2", index: 0}

	require.NoError(t, session.beginResponse(first.parent, first.response))
	_, err := session.trackedBlock(first, "text")
	require.NoError(t, err)
	require.NoError(t, session.beginResponse(second.parent, second.response))
	_, err = session.trackedBlock(second, "text")
	require.NoError(t, err)

	assert.NotContains(t, session.blocks, first)
	assert.Contains(t, session.blocks, second)
}

func TestDeclaredChildIdentityKeepsMainResponseLane(t *testing.T) {
	for _, tool := range []string{"spawn-tool", ""} {
		t.Run(tool, func(t *testing.T) {
			session := &session{id: "native-session"}
			require.NoError(t, session.beginResponse("", "main-response"))
			events, err := session.assistantEvent(claude.Received{
				Source: claude.SubagentIdentity{SessionID: "native-session", TaskID: "a", AssociationID: "task:a", ToolUseID: tool},
				Event: &claude.Event{
					Type: "assistant", UUID: "child-frame",
					Raw: json.RawMessage(`{"type":"assistant","agent_id":"a","uuid":"child-frame"}`),
					Assistant: &claude.Message{
						ID: "child-response",
						Content: claude.Content{
							Raw: json.RawMessage(`[{"type":"text","text":"child reply"}]`),
						},
					},
				},
			})
			require.NoError(t, err)
			require.NotEmpty(t, events)
			assert.Equal(t, "main-response", session.response(""))
			lane := tool
			if lane == "" {
				lane = "task:a"
			}
			assert.Equal(t, "child-response", session.response(lane))
			meta := requireClaudeEventMeta(t, events[0])
			assert.Equal(t, "a", meta["source"].(map[string]any)["taskId"])
		})
	}
}

func TestZeroLengthAssistantTextDoesNotCreateEvent(t *testing.T) {
	session := &session{id: "native-session"}
	const (
		response = "response-empty"
		index    = 0
	)
	require.NoError(t, session.beginResponse("", response))
	require.NoError(t, session.noteBlockStart("", index, "text", "", ""))

	events, err := session.assistantEvent(claude.Received{
		Event: &claude.Event{
			Type: "assistant",
			UUID: "empty-frame",
			Raw:  json.RawMessage(`{"type":"assistant","uuid":"empty-frame"}`),
			Assistant: &claude.Message{
				ID:      response,
				Content: claude.Content{Text: new(string)},
			},
		},
	})
	require.NoError(t, err)
	assert.Empty(t, events)
}

func TestSemanticSystemNotificationBecomesUnsupportedNativeEvent(t *testing.T) {
	session := &session{id: "native-session"}
	for _, subtype := range []string{"api_retry", "compact_boundary", "elicitation_complete"} {
		t.Run(subtype, func(t *testing.T) {
			raw := json.RawMessage(
				`{"type":"system","subtype":"` + subtype + `","session_id":"native-session"}`,
			)
			events, err := session.convertReceived(claude.Received{
				Kind: claude.ReceivedNative,
				Event: &claude.Event{
					Type:    "system",
					Subtype: subtype,
					Raw:     raw,
				},
				Raw: raw,
			})
			require.NoError(t, err)
			require.Len(t, events, 1)
			assert.Equal(t, agent.UnsupportedNativeEventPayload{
				AgentType: "claude", Raw: raw,
			}, events[0].Payload)
			meta := requireClaudeEventMeta(t, events[0])
			assert.Equal(t, subtype, meta["subtype"])
			assert.NotContains(t, meta, "raw")
		})
	}
}

func TestClaudeURLCompletionWaitsForInFlightAccept(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		key := elicitationKey{server: "mcp", id: "flow"}
		answerDone := make(chan struct{})
		interaction := &pendingInteraction{ref: "url", elicitation: key, urlAnswerDone: answerDone}
		session := &session{id: "native-session", interactions: map[agent.InteractionRef]*pendingInteraction{
			interaction.ref: interaction,
		}}
		matches := make(chan *pendingInteraction, 1)
		go func() {
			match, _ := session.claimElicitationCompletion(key)
			matches <- match
		}()
		synctest.Wait()
		assert.Empty(t, matches)
		session.mu.Lock()
		interaction.acceptedURL = true
		interaction.urlAnswerDone = nil
		close(answerDone)
		session.mu.Unlock()
		require.Same(t, interaction, <-matches)
		_, duplicate := session.claimElicitationCompletion(key)
		assert.True(t, duplicate)
	})
}

func requireClaudeEventMeta(t *testing.T, event agent.Event) map[string]any {
	t.Helper()
	meta, ok := event.Meta["claude"].(map[string]any)
	require.True(t, ok)
	return meta
}
