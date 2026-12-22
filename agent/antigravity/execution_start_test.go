package antigravity_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	adapter "github.com/zoumo/agent-sdk-go/agent/antigravity"
)

func assertRunning(t *testing.T, ctx context.Context, stream agent.EventStream, before agent.SessionState) agent.Event {
	t.Helper()
	event := nextEvent(t, ctx, stream, agent.EventSessionStateUpdate)
	status := event.Payload.(agent.StateUpdatePayload)
	assert.Equal(t, before, status.PreviousState)
	assert.Equal(t, agent.StateRunning, status.State)
	assert.Empty(t, status.StopReason)
	assert.Nil(t, status.Error)
	return event
}

func TestExecutionStartUsesFirstMainProgressAfterResume(t *testing.T) {
	const history = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"synthetic-session","update":{"sessionUpdate":"agent_message_chunk","messageId":"saved","content":{"type":"text","text":"history"}}}}`
	const thinking = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"synthetic-session","update":{"sessionUpdate":"agent_thought_chunk","messageId":"step-4","content":{"type":"text","text":"thinking"}}}}`
	for _, tc := range []struct {
		name     string
		disabled bool
	}{{"native", false}, {"business-only", true}} {
		t.Run(tc.name, func(t *testing.T) {
			core, launches, ctx := newNegotiatingProvider(t, false, adapter.Config{}, nil, history)
			_, err := core.Start(ctx)
			require.NoError(t, err)
			s, err := core.Resume(ctx, agent.ResumeOptions{
				OpenOptions: agent.OpenOptions{Cwd: t.TempDir(), DisableNativeEvents: tc.disabled},
				SessionID:   sessionID,
			})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, s.Close(context.Background())) })
			p := nextLaunch(t, ctx, launches).peer
			p.next(t, ctx, "initialize")
			p.next(t, ctx, "session/resume")

			_, err = s.StartOrSteer(ctx, textInput("continue"))
			require.NoError(t, err)
			request := p.next(t, ctx, "session/prompt")
			stream, err := s.Events()
			require.NoError(t, err)
			saved := nextEvent(t, ctx, stream, agent.EventAgentMessageChunk).Payload.(agent.MessageChunk)
			if !tc.disabled {
				nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)
			}

			p.update(t, map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": []any{}})
			nextEvent(t, ctx, stream, agent.EventSessionCommandsUpdate)
			p.raw(t, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"child","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"child session"}}}}`)
			for _, raw := range []string{
				`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"synthetic-session","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"child task"},"_meta":{"parentToolCallId":"child-call"}}}}`,
				`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"synthetic-session","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"other turn"},"turnId":"prior"}}}`,
			} {
				p.raw(t, raw)
				nextEvent(t, ctx, stream, agent.EventAgentMessageChunk)
			}

			textHistoryUpdate(t, p, "agent_thought_chunk", "")
			nextEvent(t, ctx, stream, agent.EventAgentThinkingChunk)

			p.raw(t, history)
			late := nextEvent(t, ctx, stream, agent.EventAgentMessageChunk).Payload.(agent.MessageChunk)
			assert.Equal(t, saved, late)
			p.raw(t, thinking)
			if !tc.disabled {
				source := nextNativeEvent(t, ctx, stream, agent.NativeEventExpanded)
				assert.JSONEq(t, thinking, string(source.Native.Raw))
			}
			start := assertRunning(t, ctx, stream, agent.StateUnknown)
			assert.Nil(t, start.Native, "raw source is shared by the batch")
			assert.Equal(t, map[string]any{"antigravity": map[string]any{"sessionUpdate": "agent_thought_chunk"}}, start.Meta)
			nextEvent(t, ctx, stream, agent.EventAgentThinkingChunk)

			p.raw(t, thinking)
			nextEvent(t, ctx, stream, agent.EventAgentThinkingChunk)
			p.reply(t, request, map[string]any{"stopReason": "end_turn"})
			idle := nextEvent(t, ctx, stream, agent.EventSessionStateUpdate)
			assert.Equal(t, agent.StateIdle, idle.Payload.(agent.StateUpdatePayload).State)

			for _, live := range []string{
				strings.Replace(history, `"messageId":"saved"`, `"messageId":"current"`, 1),
				strings.Replace(history, `"text":"history"`, `"text":"new response"`, 1),
			} {
				assertDistinctProgressAfterResume(t, ctx, s, p, stream, tc.disabled, saved, history, live)
			}
		})
	}
}

func assertDistinctProgressAfterResume(
	t *testing.T, ctx context.Context, s agent.Session, p *peer, stream agent.EventStream,
	disableNative bool, saved agent.MessageChunk, history, live string,
) {
	t.Helper()
	_, err := s.StartOrSteer(ctx, textInput("continue again"))
	require.NoError(t, err)
	request := p.next(t, ctx, "session/prompt")

	p.raw(t, live)
	if !disableNative {
		source := nextNativeEvent(t, ctx, stream, agent.NativeEventExpanded)
		assert.JSONEq(t, live, string(source.Native.Raw))
	}
	assertRunning(t, ctx, stream, agent.StateIdle)
	first := nextEvent(t, ctx, stream, agent.EventAgentMessageChunk).Payload.(agent.MessageChunk)
	assert.NotEqual(t, saved.MessageID, first.MessageID)

	p.raw(t, history)
	assert.Equal(t, saved, nextEvent(t, ctx, stream, agent.EventAgentMessageChunk).Payload)
	p.raw(t, live)
	assert.Equal(t, first, nextEvent(t, ctx, stream, agent.EventAgentMessageChunk).Payload)

	p.reply(t, request, map[string]any{"stopReason": "end_turn"})
	if !disableNative {
		nextNativeEvent(t, ctx, stream, agent.NativeEventExpanded)
	}
	message := nextEvent(t, ctx, stream, agent.EventAgentMessage).Payload.(agent.AgentMessage)
	assert.Equal(t, first.MessageID, message.MessageID)
	assert.Equal(t, append(first.Content, first.Content...), message.Content)
	idle := nextEvent(t, ctx, stream, agent.EventSessionStateUpdate).Payload.(agent.StateUpdatePayload)
	assert.Equal(t, agent.StateRunning, idle.PreviousState)
	assert.Equal(t, agent.StateIdle, idle.State)
}

func TestExecutionStartRejectsProgressAfterInterrupt(t *testing.T) {
	const acpStopReasonCancelled = "cancelled" //nolint:misspell // ACP prompt stop reason.
	s, p, ctx := runningSession(t)
	stream, err := s.Events()
	require.NoError(t, err)
	nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)
	_, err = s.StartOrSteer(ctx, textInput("prompt"))
	require.NoError(t, err)
	request := p.next(t, ctx, "session/prompt")
	_, err = s.Interrupt(ctx, agent.InterruptOptions{})
	require.NoError(t, err)
	p.next(t, ctx, "session/cancel")

	textHistoryUpdate(t, p, "agent_message_chunk", "preempted")
	nextEvent(t, ctx, stream, agent.EventAgentMessageChunk)
	p.reply(t, request, map[string]any{"stopReason": acpStopReasonCancelled})
	idle := nextEvent(t, ctx, stream, agent.EventSessionStateUpdate)
	assert.Equal(t, agent.StateIdle, idle.Payload.(agent.StateUpdatePayload).State)
}

func TestFinalMessageRequiresAttributableChunkSegment(t *testing.T) {
	const (
		childFrame       = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"synthetic-session","update":{"sessionUpdate":"agent_message_chunk","messageId":"child-message","content":{"type":"text","text":"child task"},"_meta":{"parentToolCallId":"child-call"}}}}`
		oldFrame         = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"synthetic-session","update":{"sessionUpdate":"agent_message_chunk","messageId":"old-message","content":{"type":"text","text":"other turn"},"turnId":"prior"}}}`
		mainFrame        = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"synthetic-session","update":{"sessionUpdate":"agent_message_chunk","messageId":"main-message","content":{"type":"text","text":"main answer"}}}}`
		sharedChildFrame = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"synthetic-session","update":{"sessionUpdate":"agent_message_chunk","messageId":"shared-message","content":{"type":"text","text":"child task"},"_meta":{"parentToolCallId":"child-call"}}}}`
		sharedMainFrame  = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"synthetic-session","update":{"sessionUpdate":"agent_message_chunk","messageId":"shared-message","content":{"type":"text","text":"main answer"}}}}`
	)
	for _, tc := range []struct {
		name         string
		unattributed string
		main         string
		mainFirst    bool
		sameMessage  bool
		wantMessage  bool
	}{
		{name: "child-only", unattributed: childFrame},
		{name: "old-turn-only", unattributed: oldFrame},
		{name: "child-then-main", unattributed: childFrame, main: mainFrame, wantMessage: true},
		{name: "old-turn-then-main", unattributed: oldFrame, main: mainFrame, wantMessage: true},
		{name: "main-then-child", unattributed: childFrame, main: mainFrame, mainFirst: true},
		{name: "main-then-old-turn", unattributed: oldFrame, main: mainFrame, mainFirst: true},
		{name: "same-message-child-then-main", unattributed: sharedChildFrame, main: sharedMainFrame, sameMessage: true},
		{name: "same-message-main-then-child", unattributed: sharedChildFrame, main: sharedMainFrame, mainFirst: true, sameMessage: true},
	} {
		for _, mode := range []struct {
			name     string
			disabled bool
		}{{"native", false}, {"business-only", true}} {
			t.Run(tc.name+"/"+mode.name, func(t *testing.T) {
				s, p, stream, ctx := openAttributionTestSession(t, mode.disabled)
				_, err := s.StartOrSteer(ctx, textInput("continue"))
				require.NoError(t, err)
				request := p.next(t, ctx, "session/prompt")

				var first, second agent.MessageChunk
				if tc.mainFirst {
					first = acceptAttributionChunk(t, ctx, p, stream, mode.disabled, tc.main, true)
					second = acceptAttributionChunk(t, ctx, p, stream, mode.disabled, tc.unattributed, false)
				} else {
					first = acceptAttributionChunk(t, ctx, p, stream, mode.disabled, tc.unattributed, false)
					if tc.main != "" {
						second = acceptAttributionChunk(t, ctx, p, stream, mode.disabled, tc.main, true)
					}
				}
				if tc.main != "" {
					if tc.sameMessage {
						assert.Equal(t, first.MessageID, second.MessageID)
					} else {
						assert.NotEqual(t, first.MessageID, second.MessageID)
					}
				}
				p.reply(t, request, map[string]any{"stopReason": "end_turn"})
				if !tc.wantMessage {
					idle := nextEvent(t, ctx, stream, agent.EventSessionStateUpdate)
					assert.Equal(t, agent.StateIdle, idle.Payload.(agent.StateUpdatePayload).State)
					return
				}
				if !mode.disabled {
					nextNativeEvent(t, ctx, stream, agent.NativeEventExpanded)
				}
				message := nextEvent(t, ctx, stream, agent.EventAgentMessage).Payload.(agent.AgentMessage)
				require.Len(t, message.Content, 1)
				require.NotNil(t, message.Content[0].Text)
				assert.Equal(t, "main answer", message.Content[0].Text.Text)
				idle := nextEvent(t, ctx, stream, agent.EventSessionStateUpdate)
				assert.Equal(t, agent.StateIdle, idle.Payload.(agent.StateUpdatePayload).State)
			})
		}
	}
}

func TestFinalMessageUsesAdjacentNativeMessageIDs(t *testing.T) {
	type chunk struct {
		messageID string
		text      string
		child     bool
	}
	for _, tc := range []struct {
		name        string
		chunks      []chunk
		startAt     int
		wantContent []string
	}{
		{
			name: "main-id-gap-main",
			chunks: []chunk{
				{messageID: "A", text: "first"},
				{text: "second"},
				{messageID: "B", text: "third"},
			},
			startAt:     0,
			wantContent: []string{"first", "second", "third"},
		},
		{
			name: "child-gap-main",
			chunks: []chunk{
				{messageID: "A", text: "child task", child: true},
				{text: "still same segment"},
				{messageID: "B", text: "main progress"},
			},
			startAt: 1,
		},
	} {
		for _, mode := range []struct {
			name     string
			disabled bool
		}{{"native", false}, {"business-only", true}} {
			t.Run(mode.name+"/"+tc.name, func(t *testing.T) {
				s, p, stream, ctx := openAttributionTestSession(t, mode.disabled)
				_, err := s.StartOrSteer(ctx, textInput("continue"))
				require.NoError(t, err)
				request := p.next(t, ctx, "session/prompt")

				chunks := make([]agent.MessageChunk, 0, len(tc.chunks))
				for i, part := range tc.chunks {
					update := map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       map[string]any{"type": "text", "text": part.text},
					}
					if part.messageID != "" {
						update["messageId"] = part.messageID
					}
					if part.child {
						update["_meta"] = map[string]any{"parentToolCallId": "child-call"}
					}
					p.update(t, update)
					if i == tc.startAt {
						if !mode.disabled {
							nextNativeEvent(t, ctx, stream, agent.NativeEventExpanded)
						}
						assertRunning(t, ctx, stream, agent.StateUnknown)
					}
					chunks = append(chunks, nextEvent(t, ctx, stream, agent.EventAgentMessageChunk).Payload.(agent.MessageChunk))
				}

				p.reply(t, request, map[string]any{"stopReason": "end_turn"})
				if len(tc.wantContent) != 0 {
					if !mode.disabled {
						nextNativeEvent(t, ctx, stream, agent.NativeEventExpanded)
					}
					message := nextEvent(t, ctx, stream, agent.EventAgentMessage).Payload.(agent.AgentMessage)
					assert.Equal(t, chunks[0].MessageID, message.MessageID)
					got := make([]string, 0, len(message.Content))
					for _, block := range message.Content {
						require.NotNil(t, block.Text)
						got = append(got, block.Text.Text)
					}
					assert.Equal(t, tc.wantContent, got)
					for _, part := range chunks[1:] {
						assert.Equal(t, chunks[0].MessageID, part.MessageID)
					}
				}
				idle := nextEvent(t, ctx, stream, agent.EventSessionStateUpdate)
				assert.Equal(t, agent.StateIdle, idle.Payload.(agent.StateUpdatePayload).State)
			})
		}
	}
}

func acceptAttributionChunk(
	t *testing.T, ctx context.Context, p *peer, stream agent.EventStream,
	disabled bool, raw string, starts bool,
) agent.MessageChunk {
	t.Helper()
	p.raw(t, raw)
	if !disabled && starts {
		nextNativeEvent(t, ctx, stream, agent.NativeEventExpanded)
	}
	if starts {
		assertRunning(t, ctx, stream, agent.StateUnknown)
	}
	return nextEvent(t, ctx, stream, agent.EventAgentMessageChunk).Payload.(agent.MessageChunk)
}

func openAttributionTestSession(
	t *testing.T, disabled bool,
) (agent.Session, *peer, agent.EventStream, context.Context) {
	t.Helper()
	core, launches, ctx := newNegotiatingProvider(t, false, adapter.Config{}, nil)
	_, err := core.Start(ctx)
	require.NoError(t, err)
	s, err := core.Open(ctx, agent.OpenOptions{Cwd: t.TempDir(), DisableNativeEvents: disabled})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close(context.Background())) })
	p := nextLaunch(t, ctx, launches).peer
	p.next(t, ctx, "initialize")
	p.next(t, ctx, "session/new")
	stream, err := s.Events()
	require.NoError(t, err)
	if !disabled {
		nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)
	}
	return s, p, stream, ctx
}
