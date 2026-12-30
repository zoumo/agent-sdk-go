package agentclaude

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventstream"
	"github.com/zoumo/agent-sdk-go/agent/internal/interactionledger"
	"github.com/zoumo/agent-sdk-go/client/claude"
)

func TestClaudeInteractionAnswerRequiresPublishedRequest(t *testing.T) {
	s := &session{id: "main", provider: New(Config{}), stream: eventstream.New(eventstream.Hooks{})}
	t.Cleanup(func() {
		s.stream.ObservationEnded(nil)
		<-s.stream.Done()
	})
	interaction := &pendingInteraction{kind: agent.InteractionPermission}
	events, err := s.registerInteraction(interaction, agent.InteractionRequest{
		Kind: agent.InteractionPermission, ToolCallID: "tool", Title: "test publication gate",
		Options: []agent.PermissionOption{{OptionID: "deny", Name: "Deny", Kind: agent.PermissionReject, Scope: agent.PermissionScopeOnce}},
	})
	require.NoError(t, err)
	ref := events[1].Payload.(agent.InteractionRequestedPayload).Interaction
	pending, err := s.PendingInteractions()
	require.NoError(t, err)
	require.Empty(t, pending)
	answer := agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "deny"}
	_, err = s.Answer(t.Context(), ref, answer)
	var failure *agent.Error
	require.ErrorAs(t, err, &failure)
	require.Equal(t, agent.ErrorReasonInvalidInteractionRef, failure.Reason)

	stream, err := s.Events()
	require.NoError(t, err)
	require.NoError(t, s.pushEvents(events))
	_, err = stream.Next(t.Context())
	require.NoError(t, err)
	event, err := stream.Next(t.Context())
	require.NoError(t, err)
	require.Equal(t, ref, event.Payload.(agent.InteractionRequestedPayload).Interaction)
	_, err = s.Answer(t.Context(), ref, answer)
	require.Error(t, err)
	require.ErrorAs(t, err, &failure)
	require.NotEqual(t, agent.ErrorReasonInvalidInteractionRef, failure.Reason)
}

func TestChildFramesDoNotSettleMainUsage(t *testing.T) {
	for _, childFrame := range []struct {
		name string
		raw  string
	}{
		{
			name: "stream",
			raw:  `{"type":"stream_event","session_id":"main","parent_tool_use_id":"child-tool","event":{"type":"message_start","message":{"id":"child-response","model":"child-model"}}}`,
		},
		{
			name: "assistant",
			raw:  `{"type":"assistant","session_id":"main","parent_tool_use_id":"child-tool","message":{"id":"child-response","model":"child-model","role":"assistant","content":[{"type":"text","text":"child answer"}]}}`,
		},
	} {
		t.Run(childFrame.name, func(t *testing.T) {
			s := &session{id: "main"}
			s.foreground.add("foreground")
			frames := []string{
				`{"type":"stream_event","session_id":"main","parent_tool_use_id":null,"event":{"type":"message_start","message":{"id":"main-response","model":"main-model"}}}`,
				childFrame.raw,
				`{"type":"result","subtype":"success","session_id":"main","agent_id":"child","parent_tool_use_id":"child-tool","total_cost_usd":20}`,
				`{"type":"result","subtype":"success","session_id":"main","total_cost_usd":1.01,"usage":{"input_tokens":1000,"output_tokens":100,"cache_read_input_tokens":0,"cache_creation_input_tokens":0},"modelUsage":{"main-model":{"inputTokens":1000,"outputTokens":100,"cacheReadInputTokens":0,"cacheCreationInputTokens":0},"child-model":{"inputTokens":10,"outputTokens":5,"cacheReadInputTokens":0,"cacheCreationInputTokens":0}}}`,
			}
			var usages []agent.UsageUpdatePayload
			for _, raw := range frames {
				event, err := claude.ParseEvent([]byte(raw))
				require.NoError(t, err)
				events, err := s.convertReceived(t.Context(), claude.Received{
					Kind: claude.ReceivedNative, Event: &event, Raw: []byte(raw),
				})
				require.NoError(t, err)
				for _, unified := range events {
					if usage, ok := unified.Payload.(agent.UsageUpdatePayload); ok {
						usages = append(usages, usage)
					}
				}
			}
			require.Len(t, usages, 1)
			assert.Equal(t, agent.UsageUpdatePayload{
				Turn: &agent.TurnUsagePayload{TurnID: "foreground", TotalTokens: 1100, CacheReadTokens: new(int64(0)), CacheWriteTokens: new(int64(0)), Coverage: agent.UsageCoverageMain},
				Totals: &agent.TotalsPayload{
					Scope:       agent.UsageScopeAttachment,
					Coverage:    agent.UsageCoverageNative,
					TotalTokens: new(int64(1115)), CacheReadTokens: new(int64(0)), CacheWriteTokens: new(int64(0)),
					Cost: &agent.UsageCost{Amount: json.Number("1.01"), Currency: "USD"},
				},
			}, usages[0])
		})
	}
}

func TestPermissionStateEventDoesNotAliasSession(t *testing.T) {
	s := &session{id: "main", interactions: interactionledger.NewRegistry[*pendingInteraction]("test-")}
	s.updateState(agent.StateRunning)
	events, err := s.registerInteraction(&pendingInteraction{}, agent.InteractionRequest{
		Kind: agent.InteractionPermission, ToolCallID: "tool", Title: "test",
		Options: []agent.PermissionOption{{OptionID: "deny", Name: "Deny", Kind: agent.PermissionReject, Scope: agent.PermissionScopeOnce}},
	})
	require.NoError(t, err)
	require.Len(t, events, 2)
	payload, ok := events[0].Payload.(agent.StateUpdatePayload)
	require.True(t, ok)
	assert.Equal(t, agent.StateRunning, payload.PreviousState)
	payload.State = agent.StateIdle
	assert.Equal(t, agent.StateRequiresAction, *s.state)
	previous, _ := s.updateState(agent.StateRunning)
	require.NotNil(t, previous)
	assert.Equal(t, agent.StateRequiresAction, *previous)
	assert.Equal(t, agent.StateIdle, payload.State)
}
