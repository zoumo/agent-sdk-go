package antigravity_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	adapter "github.com/zoumo/agent-sdk-go/agent/antigravity"
	native "github.com/zoumo/agent-sdk-go/client/antigravity"
)

func TestPromptEventsKeepWireOrder(t *testing.T) {
	s, p, ctx := runningSession(t)
	stream, err := s.Events()
	require.NoError(t, err)
	nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)
	_, err = s.Events()
	assert.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(err))

	invalidInputs := []struct {
		input agent.Input
		code  agent.ErrorCode
	}{
		{agent.Input{}, agent.ErrorInvalidArgument},
		{agent.Input{Content: []agent.ContentBlock{{}}}, agent.ErrorInvalidArgument},
		{agent.Input{Content: []agent.ContentBlock{{Audio: &agent.ContentBlockAudio{Data: "YQ==", MIMEType: "audio/wav"}}}}, agent.ErrorUnsupported},
		{agent.Input{Content: []agent.ContentBlock{{ResourceLink: &agent.ContentBlockResourceLink{
			URI: "https://example.invalid/resource", Name: "reference", Icons: []agent.ResourceIcon{{Src: "https://example.invalid/icon.png"}},
		}}}}, agent.ErrorUnsupported},
	}
	for _, tc := range invalidInputs {
		receipt, err := s.StartOrSteer(ctx, tc.input)
		assert.Equal(t, tc.code, agent.CodeOf(err))
		assert.Equal(t, agent.InputNotApplied, receipt.Result)
		assert.Equal(t, new(false), receipt.Acceptance.Sent)
		assert.Empty(t, receipt.Submission)
	}
	require.Empty(t, p.in)

	input := textInput("hello")
	input.Content = append(input.Content,
		agent.ContentBlock{Image: &agent.ContentBlockImage{Data: "YQ==", MIMEType: "image/png"}},
		agent.ContentBlock{EmbeddedResource: &agent.ContentBlockEmbeddedResource{Resource: agent.EmbeddedResource{URI: "file:///synthetic", Text: new("body")}}},
		agent.ContentBlock{ResourceLink: &agent.ContentBlockResourceLink{
			URI: "https://example.invalid/resource", Name: "reference", MIMEType: new("text/plain"),
		}},
	)
	withTrace := agent.WithTraceContext(ctx, agent.TraceContext{Traceparent: "00-1234567890abcdef1234567890abcdef-1234567890abcdef-01"})
	receipt, err := s.StartOrSteer(withTrace, input)
	require.NoError(t, err)
	assert.Equal(t, agent.InputApplied, receipt.Result)
	assert.Equal(t, new(true), receipt.Acceptance.Sent)
	assert.Nil(t, receipt.Acceptance.NativeAccepted)
	assert.NotEmpty(t, receipt.Submission)
	request := p.next(t, ctx, "session/prompt")
	var wire struct {
		Prompt []map[string]any `json:"prompt"`
	}
	require.NoError(t, json.Unmarshal(request.Params, &wire))
	require.Len(t, wire.Prompt, 4)
	assert.Equal(t, "text", wire.Prompt[0]["type"])
	assert.Equal(t, "image", wire.Prompt[1]["type"])
	assert.Equal(t, "resource", wire.Prompt[2]["type"])
	assert.Equal(t, "resource_link", wire.Prompt[3]["type"])
	assert.NotContains(t, string(request.Params), "trace")
	assert.NotContains(t, string(request.Params), receipt.Submission)

	const raw = `{ "jsonrpc": "2.0", "method": "session/update", "params": {"sessionId":"synthetic-session","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"one"},"extension":{"preserve": true}}} }`
	p.raw(t, raw)
	p.update(t, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "two"}})
	p.update(t, map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "thinking"}})
	p.update(t, map[string]any{
		"sessionUpdate": "tool_call", "toolCallId": "tool-1", "name": "read_file",
		"kind": "read", "title": "Read", "status": "in_progress", "args": map[string]any{"path": "test"},
	})
	p.update(t, map[string]any{
		"sessionUpdate": "tool_call_update", "toolCallId": "tool-1", "status": "failed",
		"rawOutput": map[string]any{"error": "gone"},
	})
	p.update(t, map[string]any{"sessionUpdate": "usage_update", "used": 10059, "size": 1048576})
	p.update(t, map[string]any{"sessionUpdate": "usage_update", "used": 10335, "size": 1048576})
	p.update(t, map[string]any{"sessionUpdate": "usage_update", "used": 10346, "size": 1048576})
	p.update(t, map[string]any{"sessionUpdate": "future_extension", "value": 42})
	p.send(t, map[string]any{"jsonrpc": "2.0", "method": "future/notice", "params": map[string]any{"future": true}})
	p.reply(t, request, map[string]any{
		"stopReason": "end_turn",
		"usage":      map[string]any{"totalTokens": 30740, "inputTokens": 7933, "outputTokens": 279},
	})
	p.update(t, map[string]any{"sessionUpdate": "future_after_completion"})

	first := nextEvent(t, ctx, stream, agent.EventAgentMessageChunk)
	firstPayload := first.Payload.(agent.MessageChunk)
	assert.Equal(t, "one", firstPayload.Content[0].Text.Text)
	assert.NotEqual(t, first.ItemID, firstPayload.MessageID)
	encoded, err := json.Marshal(first)
	require.NoError(t, err)
	var decoded agent.Event
	require.NoError(t, json.Unmarshal(encoded, &decoded))
	assert.Equal(t, first.Payload, decoded.Payload)
	nextNativeEvent(t, ctx, stream, agent.NativeEventExpanded)
	assertRunning(t, ctx, stream, agent.StateUnknown)
	second := nextEvent(t, ctx, stream, agent.EventAgentMessageChunk)
	assert.NotEqual(t, first.ItemID, second.ItemID)
	assert.Equal(t, firstPayload.MessageID, second.Payload.(agent.MessageChunk).MessageID)
	thought := nextEvent(t, ctx, stream, agent.EventAgentThinkingChunk)
	assert.NotEqual(t, first.ItemID, thought.ItemID)
	assert.Equal(t, "thinking", thought.Payload.(agent.ThinkingChunk).Content[0].Text.Text)
	call := nextEvent(t, ctx, stream, agent.EventAgentToolCall)
	callPayload := call.Payload.(agent.ToolCallPayload)
	assert.Equal(t, "read_file", callPayload.ToolName)
	assert.Equal(t, agent.ToolKindRead, callPayload.Kind)
	assert.Equal(t, "in_progress", callPayload.Status)
	assert.Equal(t, map[string]any{"path": "test"}, callPayload.RawInput)
	result := nextEvent(t, ctx, stream, agent.EventAgentToolResult)
	resultPayload := result.Payload.(agent.ToolResultPayload)
	assert.Equal(t, call.ItemID, result.ItemID)
	assert.Equal(t, "read_file", resultPayload.ToolName)
	assert.Equal(t, "failed", resultPayload.Status)
	require.NotNil(t, resultPayload.RawOutput)
	assert.Equal(t, map[string]any{"error": "gone"}, *resultPayload.RawOutput)
	for _, want := range []int64{10059, 10335, 10346} {
		usage := nextEvent(t, ctx, stream, agent.EventSessionUsageUpdate)
		payload := usage.Payload.(agent.UsageUpdatePayload)
		require.NotNil(t, payload.Context)
		assert.Equal(t, agent.ContextUsageAvailable, payload.Context.State)
		assert.Equal(t, want, *payload.Context.UsedTokens)
		assert.Equal(t, int64(1048576), *payload.Context.WindowTokens)
		assert.Nil(t, payload.Turn)
		assert.Nil(t, payload.Totals)
	}
	unmapped := nextEvent(t, ctx, stream, agent.EventSessionNativeEvent)
	assert.Contains(t, string(unmapped.Native.Raw), "future_extension")
	notice := nextEvent(t, ctx, stream, agent.EventSessionNativeEvent)
	assert.Contains(t, string(notice.Native.Raw), "future/notice")
	completion := nextEvent(t, ctx, stream, agent.EventSessionNativeEvent)
	assert.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventExpanded}, completion.Payload)
	require.NotNil(t, completion.Native)
	assert.Contains(t, string(completion.Native.Raw), "end_turn")
	turn := nextEvent(t, ctx, stream, agent.EventSessionUsageUpdate)
	turnPayload := turn.Payload.(agent.UsageUpdatePayload)
	assert.Nil(t, turnPayload.Context)
	assert.Nil(t, turnPayload.Totals)
	require.NotNil(t, turnPayload.Turn)
	assert.Equal(t, receipt.Submission, turnPayload.Turn.TurnID)
	assert.Equal(t, int64(30740), turnPayload.Turn.TotalTokens)
	assert.Equal(t, agent.UsageCoverageNative, turnPayload.Turn.Coverage)
	idle := nextEvent(t, ctx, stream, agent.EventSessionStateUpdate)
	assert.Equal(t, "end_turn", idle.Payload.(agent.StateUpdatePayload).StopReason)
	post := nextEvent(t, ctx, stream, agent.EventSessionNativeEvent)
	assert.Contains(t, string(post.Native.Raw), "future_after_completion")
	interrupt, err := s.Interrupt(ctx, agent.InterruptOptions{})
	require.NoError(t, err)
	assert.Equal(t, agent.InterruptNoActiveWork, interrupt.Result)
	assert.Equal(t, agent.Acceptance{Sent: new(false)}, interrupt.Acceptance)
	assert.Empty(t, p.in)
}

func TestUsageUpdateKeepsValidBlocksWithInvalidPeers(t *testing.T) {
	s, p, ctx := runningSession(t)
	stream, err := s.Events()
	require.NoError(t, err)
	nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)

	p.update(t, map[string]any{
		"sessionUpdate": "usage_update",
		"used":          7,
		"size":          100,
		"cost":          map[string]any{"amount": -1, "currency": "USD"},
	})
	nextNativeEvent(t, ctx, stream, agent.NativeEventUnsupported)
	first := nextEvent(t, ctx, stream, agent.EventSessionUsageUpdate)
	payload := first.Payload.(agent.UsageUpdatePayload)
	require.NotNil(t, payload.Context)
	assert.Equal(t, int64(7), *payload.Context.UsedTokens)
	assert.Equal(t, int64(100), *payload.Context.WindowTokens)
	assert.Nil(t, payload.Totals)

	p.update(t, map[string]any{
		"sessionUpdate": "usage_update",
		"used":          "not-a-token-count",
		"size":          0,
		"cost":          map[string]any{"amount": 0, "currency": "USD"},
	})
	nextNativeEvent(t, ctx, stream, agent.NativeEventUnsupported)
	second := nextEvent(t, ctx, stream, agent.EventSessionUsageUpdate)
	payload = second.Payload.(agent.UsageUpdatePayload)
	assert.Nil(t, payload.Context)
	require.NotNil(t, payload.Totals)
	assert.Nil(t, payload.Totals.TotalTokens)
	require.NotNil(t, payload.Totals.Cost)
	assert.Equal(t, json.Number("0"), payload.Totals.Cost.Amount)
	assert.Equal(t, agent.UsageScopeSession, payload.Totals.Scope)
	assert.Equal(t, agent.UsageCoverageNative, payload.Totals.Coverage)
}

func TestContextUsageFiltersPlaceholderAndInvalidWindow(t *testing.T) {
	s, p, ctx := runningSession(t)
	stream, err := s.Events()
	require.NoError(t, err)
	nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)

	p.update(t, map[string]any{"sessionUpdate": "usage_update", "used": 0, "size": 1048576})
	p.update(t, map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]any{"type": "text", "text": "after placeholder"},
	})
	nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)
	chunk := nextEvent(t, ctx, stream, agent.EventAgentMessageChunk)
	assert.Equal(t, "after placeholder", chunk.Payload.(agent.MessageChunk).Content[0].Text.Text)

	p.update(t, map[string]any{"sessionUpdate": "usage_update", "used": 10059, "size": 1048576})
	first := nextEvent(t, ctx, stream, agent.EventSessionUsageUpdate)
	assert.Equal(t, int64(10059), *first.Payload.(agent.UsageUpdatePayload).Context.UsedTokens)

	p.update(t, map[string]any{"sessionUpdate": "usage_update", "used": 10346, "size": 0})
	windowless := nextEvent(t, ctx, stream, agent.EventSessionUsageUpdate)
	windowlessContext := windowless.Payload.(agent.UsageUpdatePayload).Context
	assert.Equal(t, int64(10346), *windowlessContext.UsedTokens)
	assert.Nil(t, windowlessContext.WindowTokens)

	p.update(t, map[string]any{"sessionUpdate": "usage_update", "used": 0, "size": 1048576})
	zero := nextEvent(t, ctx, stream, agent.EventSessionUsageUpdate)
	zeroContext := zero.Payload.(agent.UsageUpdatePayload).Context
	assert.Equal(t, int64(0), *zeroContext.UsedTokens)
	assert.Equal(t, int64(1048576), *zeroContext.WindowTokens)

	p.update(t, map[string]any{"sessionUpdate": "usage_update"})
	p.update(t, map[string]any{"sessionUpdate": "future_extension", "value": 1})
	nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)
	nextNativeEvent(t, ctx, stream, agent.NativeEventUnsupported)
}

func TestPromptTurnAttribution(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result map[string]any
		want   *int64
		gap    bool
	}{
		{
			name: "ordinary",
			result: map[string]any{
				"stopReason": "end_turn",
				"usage":      map[string]any{"totalTokens": 30740},
			},
			want: new(int64(30740)),
		},
		{name: "missing usage", result: map[string]any{"stopReason": "end_turn"}},
		{name: "null usage", result: map[string]any{"stopReason": "end_turn", "usage": nil}},
		{name: "empty usage", result: map[string]any{"stopReason": "end_turn", "usage": map[string]any{}}},
		{
			name:   "explicit zero",
			result: map[string]any{"stopReason": "end_turn", "usage": map[string]any{"totalTokens": 0}},
			want:   new(int64(0)),
		},
		{
			name:   "overflow",
			gap:    true,
			result: map[string]any{"stopReason": "end_turn", "usage": map[string]any{"totalTokens": uint64(1) << 63}},
		},
		{
			name: "cancelled", //nolint:misspell // ACP spelling
			result: map[string]any{
				"stopReason": "cancelled", //nolint:misspell // ACP spelling
				"usage":      map[string]any{"totalTokens": 30740},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, p, ctx := runningSession(t)
			stream, err := s.Events()
			require.NoError(t, err)
			nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)
			receipt, err := s.StartOrSteer(ctx, textInput("usage"))
			require.NoError(t, err)
			request := p.next(t, ctx, "session/prompt")
			p.reply(t, request, tc.result)

			if tc.gap {
				nextNativeEvent(t, ctx, stream, agent.NativeEventUnsupported)
			}
			if tc.want != nil {
				nextNativeEvent(t, ctx, stream, agent.NativeEventExpanded)
				usage := nextEvent(t, ctx, stream, agent.EventSessionUsageUpdate)
				payload := usage.Payload.(agent.UsageUpdatePayload)
				assert.Nil(t, payload.Context)
				assert.Nil(t, payload.Totals)
				require.NotNil(t, payload.Turn)
				assert.Equal(t, receipt.Submission, payload.Turn.TurnID)
				assert.Equal(t, *tc.want, payload.Turn.TotalTokens)
				assert.Equal(t, agent.UsageCoverageNative, payload.Turn.Coverage)
			}
			idle := nextEvent(t, ctx, stream, agent.EventSessionStateUpdate)
			assert.Equal(t, tc.result["stopReason"], idle.Payload.(agent.StateUpdatePayload).StopReason)
		})
	}
}

func TestSteeredPromptUsageIsNotAttributed(t *testing.T) {
	s, p, ctx := runningSession(t)
	stream, err := s.Events()
	require.NoError(t, err)
	nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)

	_, err = s.StartOrSteer(ctx, textInput("first"))
	require.NoError(t, err)
	first := p.next(t, ctx, "session/prompt")
	_, err = s.StartOrSteer(ctx, textInput("steer"))
	require.NoError(t, err)
	second := p.next(t, ctx, "session/prompt")
	assert.NotEqual(t, first.ID, second.ID)

	textHistoryUpdate(t, p, "agent_message_chunk", "first")
	nextEvent(t, ctx, stream, agent.EventAgentMessageChunk)
	p.reply(t, first, map[string]any{
		"stopReason": "end_turn",
		"usage":      map[string]any{"totalTokens": 100},
	})
	nextEvent(t, ctx, stream, agent.EventSessionNativeEvent)
	textHistoryUpdate(t, p, "agent_message_chunk", "second")
	nextEvent(t, ctx, stream, agent.EventAgentMessageChunk)
	// The second prompt remains ambiguous after the older prompt has settled.
	textHistoryUpdate(t, p, "agent_thought_chunk", "late progress")
	nextEvent(t, ctx, stream, agent.EventAgentThinkingChunk)
	p.reply(t, second, map[string]any{
		"stopReason": "end_turn",
		"usage":      map[string]any{"totalTokens": 200},
	})
	nextEvent(t, ctx, stream, agent.EventSessionStateUpdate)
}

func TestOlderPromptCompletesBeforeSteerWriteConfirmation(t *testing.T) {
	run := func(t *testing.T, failWrite bool) {
		t.Helper()
		synctest.Test(t, func(t *testing.T) {
			_, session, peer, writer, ctx := openBlockedWriterSession(t, &blockedSessionWriter{
				match: `"method":"session/prompt"`, blockAt: 2, afterFrame: true,
			})
			releaseWrite := sync.OnceFunc(func() { close(writer.release) })
			defer releaseWrite()
			stream, err := session.Events()
			require.NoError(t, err)
			nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)

			_, err = session.StartOrSteer(ctx, textInput("first"))
			require.NoError(t, err)
			first := peer.next(t, ctx, "session/prompt")
			steered := make(chan error, 1)
			go func() {
				_, err := session.StartOrSteer(ctx, textInput("steer"))
				steered <- err
			}()
			steer := peer.next(t, ctx, "session/prompt")
			<-writer.entered
			require.Empty(t, steered)
			result := map[string]any{
				"stopReason": "end_turn",
				"usage":      map[string]any{"totalTokens": 100},
			}

			peer.reply(t, first, result)
			nextEvent(t, ctx, stream, agent.EventSessionNativeEvent)
			require.Empty(t, steered)

			if failWrite {
				require.NoError(t, writer.Close())
				require.Error(t, <-steered)
				_, err := stream.Next(ctx)
				require.Error(t, err)
				require.NoError(t, ctx.Err(), "transport shutdown must settle the stream")
				return
			}
			releaseWrite()
			require.NoError(t, <-steered)
			peer.reply(t, steer, result)
			idle := nextEvent(t, ctx, stream, agent.EventSessionStateUpdate).Payload.(agent.StateUpdatePayload)
			assert.Equal(t, agent.StateIdle, idle.State)
			peer.update(t, map[string]any{"sessionUpdate": "future_after_completion"})
			nextEvent(t, ctx, stream, agent.EventSessionNativeEvent)
		})
	}
	t.Run("steer succeeds", func(t *testing.T) { run(t, false) })
	t.Run("steer write fails", func(t *testing.T) { run(t, true) })
}

func TestOlderPromptCompletesWhileSteerIsQueued(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, session, peer, writer, ctx := blockedWriterSession(t, `"method":"session/set_config_option"`, 1)
		releaseWrite := sync.OnceFunc(func() { close(writer.release) })
		defer releaseWrite()
		stream, err := session.Events()
		require.NoError(t, err)
		nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)

		firstReceipt, err := session.StartOrSteer(ctx, textInput("first"))
		require.NoError(t, err)
		first := peer.next(t, ctx, "session/prompt")
		configured := make(chan error, 1)
		go func() {
			_, err := session.(agent.ConfigController).SetConfig(ctx, agent.ConfigChange{
				ID: agent.ConfigModel, Value: "next",
			})
			configured <- err
		}()
		<-writer.entered
		steerCtx, cancelSteer := context.WithCancel(ctx)
		defer cancelSteer()
		type submission struct {
			receipt agent.InputReceipt
			err     error
		}
		steered := make(chan submission, 1)
		go func() {
			receipt, err := session.StartOrSteer(steerCtx, textInput("queued"))
			steered <- submission{receipt, err}
		}()
		synctest.Wait()
		require.Empty(t, steered)

		peer.reply(t, first, map[string]any{
			"stopReason": "end_turn",
			"usage":      map[string]any{"totalTokens": 100},
		})
		nextNativeEvent(t, ctx, stream, agent.NativeEventExpanded)
		usage := nextEvent(t, ctx, stream, agent.EventSessionUsageUpdate).Payload.(agent.UsageUpdatePayload)
		require.NotNil(t, usage.Turn)
		assert.Equal(t, firstReceipt.Submission, usage.Turn.TurnID)
		assert.Equal(t, int64(100), usage.Turn.TotalTokens)
		idle := nextEvent(t, ctx, stream, agent.EventSessionStateUpdate).Payload.(agent.StateUpdatePayload)
		assert.Equal(t, agent.StateIdle, idle.State)
		cancelSteer()
		result := <-steered
		require.ErrorIs(t, result.err, context.Canceled)
		assert.Equal(t, agent.InputNotApplied, result.receipt.Result)
		assert.Equal(t, new(false), result.receipt.Acceptance.Sent)

		releaseWrite()
		peer.reply(t, peer.next(t, ctx, "session/set_config_option"), map[string]any{"configOptions": []any{}})
		require.NoError(t, <-configured)
		nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)
		peer.update(t, map[string]any{"sessionUpdate": "future_after_completion"})
		nextEvent(t, ctx, stream, agent.EventSessionNativeEvent)
		synctest.Wait()
		assert.Empty(t, peer.in)
	})
}

func TestPromptUsageAcrossWriteConfirmation(t *testing.T) {
	for _, scenario := range []struct {
		name                                   string
		early, overlap, reject, stop, withdraw bool
	}{
		{name: "after write confirmation"},
		{name: "before write confirmation", early: true},
		{name: "overlapped before write confirmation", early: true, overlap: true},
		{name: "steer rejected before write confirmation", early: true, overlap: true, reject: true},
		{name: "steer rejected after write confirmation", overlap: true, reject: true},
		{name: "queued interrupt before write confirmation", early: true, stop: true},
		{name: "sent interrupt after write confirmation", stop: true},
		{name: "withdrawn interrupt before write confirmation", early: true, withdraw: true},
		{name: "withdrawn interrupt after write confirmation", withdraw: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				blockAt := int32(1)
				if scenario.overlap {
					blockAt++
				}
				_, s, peer, writer, ctx := openBlockedWriterSession(t, &blockedSessionWriter{
					match: `"method":"session/prompt"`, blockAt: blockAt, afterFrame: true,
				})
				releaseWrite := sync.OnceFunc(func() { close(writer.release) })
				defer releaseWrite()
				stream, err := s.Events()
				require.NoError(t, err)
				nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)

				var first frame
				if scenario.overlap {
					_, err := s.StartOrSteer(ctx, textInput("first"))
					require.NoError(t, err)
					first = peer.next(t, ctx, "session/prompt")
				}
				type submission struct {
					receipt agent.InputReceipt
					err     error
				}
				submitted := make(chan submission, 1)
				go func() {
					receipt, err := s.StartOrSteer(ctx, textInput("usage"))
					submitted <- submission{receipt, err}
				}()
				request := peer.next(t, ctx, "session/prompt")
				select {
				case <-writer.entered:
				case <-ctx.Done():
					require.NoError(t, ctx.Err(), "prompt did not reach the write gate")
				}

				var interruptDone chan error
				if scenario.stop || scenario.withdraw {
					interruptCtx, cancelInterrupt := context.WithCancel(ctx)
					defer cancelInterrupt()
					interruptDone = make(chan error, 1)
					go func() {
						_, err := s.Interrupt(interruptCtx, agent.InterruptOptions{})
						interruptDone <- err
					}()
					synctest.Wait()
					require.Empty(t, interruptDone)
					if scenario.withdraw {
						cancelInterrupt()
						err := <-interruptDone
						require.ErrorIs(t, err, context.Canceled)
						assert.NotEqual(t, agent.ErrorOutcomeUnknown, agent.CodeOf(err))
						interruptDone = nil
					}
				}

				var accepted submission
				if scenario.early {
					require.Empty(t, submitted)
				} else {
					releaseWrite()
					accepted = <-submitted
					require.NoError(t, accepted.err)
					if interruptDone != nil {
						peer.next(t, ctx, "session/cancel")
						require.NoError(t, <-interruptDone)
						interruptDone = nil
					}
				}
				result := map[string]any{
					"stopReason": "end_turn",
					"usage":      map[string]any{"totalTokens": 100},
				}
				if scenario.reject {
					peer.send(t, map[string]any{
						"jsonrpc": "2.0",
						"id":      request.ID,
						"error":   map[string]any{"code": -32000, "message": "steer rejected"},
					})
					failed := nextEvent(t, ctx, stream, agent.EventSessionError).Payload.(agent.SessionErrorPayload)
					assert.Equal(t, "steer rejected", failed.Message)
					assert.Equal(t, "prompt_failed", failed.Reason)
				} else {
					peer.reply(t, request, result)
				}
				var turn *agent.TurnUsagePayload
				if !scenario.overlap && (!scenario.stop || scenario.early) {
					nextNativeEvent(t, ctx, stream, agent.NativeEventExpanded)
					usage := nextEvent(t, ctx, stream, agent.EventSessionUsageUpdate)
					turn = usage.Payload.(agent.UsageUpdatePayload).Turn
					require.NotNil(t, turn)
					assert.Equal(t, int64(100), turn.TotalTokens)
					assert.Equal(t, agent.UsageCoverageNative, turn.Coverage)
				}
				if scenario.overlap {
					if !scenario.reject {
						nextEvent(t, ctx, stream, agent.EventSessionNativeEvent)
					}
					peer.reply(t, first, result)
				}
				idle := nextEvent(t, ctx, stream, agent.EventSessionStateUpdate).Payload.(agent.StateUpdatePayload)
				assert.Equal(t, agent.StateIdle, idle.State)
				assert.Equal(t, "end_turn", idle.StopReason)
				assert.Nil(t, idle.Error)

				if scenario.early {
					require.Empty(t, submitted)
					releaseWrite()
					accepted = <-submitted
					require.NoError(t, accepted.err)
				}
				assert.Equal(t, agent.InputApplied, accepted.receipt.Result)
				assert.Equal(t, new(true), accepted.receipt.Acceptance.Sent)
				if turn != nil {
					assert.Equal(t, accepted.receipt.Submission, turn.TurnID)
				}
				if interruptDone != nil {
					peer.next(t, ctx, "session/cancel")
					require.NoError(t, <-interruptDone)
				}
				peer.update(t, map[string]any{"sessionUpdate": "future_after_completion"})
				nextEvent(t, ctx, stream, agent.EventSessionNativeEvent)
				if scenario.withdraw {
					synctest.Wait()
					assert.Empty(t, peer.in)
				}
			})
		})
	}
}

func TestPromptUsageWhileInterruptWriteSettles(t *testing.T) {
	for _, scenario := range []struct {
		name                          string
		confirmed, claimed, withdrawn bool
	}{
		{name: "response while interrupt is queued and later withdrawn"},
		{name: "response while interrupt is being written", claimed: true},
		{name: "confirmed prompt response while interrupt is queued", confirmed: true},
		{name: "confirmed prompt response after interrupt withdrawal", confirmed: true, withdrawn: true},
		{name: "confirmed prompt response while interrupt is being written", confirmed: true, claimed: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				promptWriter := &blockedSessionWriter{match: `"method":"session/prompt"`, blockAt: 1, afterFrame: true}
				method := "session/set_config_option"
				if scenario.claimed {
					method = "session/cancel"
				}
				gate := &blockedSessionWriter{match: `"method":"` + method + `"`, blockAt: 1}
				_, session, peer, _, ctx := openBlockedWriterSession(t, promptWriter, gate)
				releasePrompt := sync.OnceFunc(func() { close(promptWriter.release) })
				releaseGate := sync.OnceFunc(func() { close(gate.release) })
				defer releasePrompt()
				defer releaseGate()
				stream, err := session.Events()
				require.NoError(t, err)
				nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)

				type submission struct {
					receipt agent.InputReceipt
					err     error
				}
				submitted := make(chan submission, 1)
				go func() {
					receipt, err := session.StartOrSteer(ctx, textInput("usage"))
					submitted <- submission{receipt, err}
				}()
				prompt := peer.next(t, ctx, "session/prompt")
				<-promptWriter.entered
				var accepted submission
				if scenario.confirmed {
					releasePrompt()
					accepted = <-submitted
					require.NoError(t, accepted.err)
				}

				configured := make(chan error, 1)
				if !scenario.claimed {
					go func() {
						_, err := session.(agent.ConfigController).SetConfig(ctx, agent.ConfigChange{
							ID: agent.ConfigModel, Value: "next",
						})
						configured <- err
					}()
					if scenario.confirmed {
						<-gate.entered
					} else {
						synctest.Wait()
					}
				}
				interruptCtx, cancelInterrupt := context.WithCancel(ctx)
				defer cancelInterrupt()
				interrupted := make(chan error, 1)
				go func() {
					_, err := session.Interrupt(interruptCtx, agent.InterruptOptions{})
					interrupted <- err
				}()
				synctest.Wait()
				require.Empty(t, interrupted)
				if !scenario.confirmed {
					releasePrompt()
					accepted = <-submitted
					require.NoError(t, accepted.err)
				}
				assert.Equal(t, new(true), accepted.receipt.Acceptance.Sent)
				<-gate.entered
				if scenario.withdrawn {
					cancelInterrupt()
					err = <-interrupted
					require.ErrorIs(t, err, context.Canceled)
					assert.NotEqual(t, agent.ErrorOutcomeUnknown, agent.CodeOf(err))
				}

				peer.reply(t, prompt, map[string]any{
					"stopReason": "end_turn", "usage": map[string]any{"totalTokens": 100},
				})
				if !scenario.claimed {
					nextNativeEvent(t, ctx, stream, agent.NativeEventExpanded)
					usage := nextEvent(t, ctx, stream, agent.EventSessionUsageUpdate).Payload.(agent.UsageUpdatePayload)
					require.NotNil(t, usage.Turn)
					assert.Equal(t, accepted.receipt.Submission, usage.Turn.TurnID)
					assert.Equal(t, int64(100), usage.Turn.TotalTokens)
				}
				nextEvent(t, ctx, stream, agent.EventSessionStateUpdate)
				if !scenario.withdrawn {
					cancelInterrupt()
					err = <-interrupted
					require.ErrorIs(t, err, context.Canceled)
				}
				releaseGate()
				if scenario.claimed {
					assert.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(err))
					peer.next(t, ctx, "session/cancel")
				} else {
					assert.NotEqual(t, agent.ErrorOutcomeUnknown, agent.CodeOf(err))
					peer.reply(t, peer.next(t, ctx, "session/set_config_option"), map[string]any{"configOptions": []any{}})
					require.NoError(t, <-configured)
					nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)
				}
				peer.update(t, map[string]any{"sessionUpdate": "future_after_completion"})
				nextEvent(t, ctx, stream, agent.EventSessionNativeEvent)
				synctest.Wait()
				assert.Empty(t, peer.in)
			})
		})
	}
}

func TestInterruptedPromptUsageIsNotAttributed(t *testing.T) {
	s, p, ctx := runningSession(t)
	stream, err := s.Events()
	require.NoError(t, err)
	nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)

	_, err = s.StartOrSteer(ctx, textInput("interrupt"))
	require.NoError(t, err)
	request := p.next(t, ctx, "session/prompt")
	receipt, err := s.Interrupt(ctx, agent.InterruptOptions{})
	require.NoError(t, err)
	assert.Equal(t, agent.InterruptAcknowledged, receipt.Result)
	p.next(t, ctx, "session/cancel")
	p.reply(t, request, map[string]any{
		"stopReason": "end_turn",
		"usage":      map[string]any{"totalTokens": 30740},
	})
	nextEvent(t, ctx, stream, agent.EventSessionStateUpdate)
}

func TestDuplicatePromptSettlementDoesNotRepublishTurn(t *testing.T) {
	s, p, ctx := runningSession(t)
	stream, err := s.Events()
	require.NoError(t, err)
	nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)

	_, err = s.StartOrSteer(ctx, textInput("once"))
	require.NoError(t, err)
	request := p.next(t, ctx, "session/prompt")
	result := map[string]any{
		"stopReason": "end_turn",
		"usage":      map[string]any{"totalTokens": 30740},
	}
	p.reply(t, request, result)
	first := nextNativeEvent(t, ctx, stream, agent.NativeEventExpanded)
	nextEvent(t, ctx, stream, agent.EventSessionUsageUpdate)
	nextEvent(t, ctx, stream, agent.EventSessionStateUpdate)

	p.reply(t, request, result)
	p.update(t, map[string]any{"sessionUpdate": "usage_update", "used": 1, "size": 10})
	duplicate := nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)
	require.Equal(t, first.Native.Raw, duplicate.Native.Raw)
	usage := nextEvent(t, ctx, stream, agent.EventSessionUsageUpdate)
	assert.Equal(t, int64(1), *usage.Payload.(agent.UsageUpdatePayload).Context.UsedTokens)
}

func TestPermissionAndFormAreAnswerableOnlyOnceByTheirAttachment(t *testing.T) {
	s, p, ctx := runningSession(t)
	other, _, _ := runningSession(t)
	stream, err := s.Events()
	require.NoError(t, err)
	nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)
	_, err = s.StartOrSteer(ctx, textInput("questions"))
	require.NoError(t, err)
	prompt := p.next(t, ctx, "session/prompt")

	permissionParams := map[string]any{
		"sessionId": "wrong-session", "toolCall": map[string]any{"toolCallId": "tool", "title": "Read"},
		"options": []map[string]string{
			{"optionId": "a", "name": "Allow", "kind": "allow_once"},
			{"optionId": "r", "name": "Reject", "kind": "reject_once"},
			{"optionId": "always", "name": "Always", "kind": "allow_always"},
		},
	}
	p.request(t, "wrong", "session/request_permission", permissionParams)
	frame := p.next(t, ctx, "")
	assert.JSONEq(t, `{"outcome":{"outcome":"`+string(agent.PermissionCancelled)+`"}}`, string(frame.Result))
	permissionParams["sessionId"] = sessionID
	p.request(t, "perm", "session/request_permission", permissionParams)
	nextNativeEvent(t, ctx, stream, agent.NativeEventUnsupported)
	permission := nextEvent(t, ctx, stream, agent.EventInteractionRequested).Payload.(agent.InteractionRequestedPayload)
	assert.True(t, permission.Blocking)
	require.Len(t, permission.Request.Options, 2)
	assert.Equal(t, agent.PermissionAllow, permission.Request.Options[0].Kind)
	assert.Equal(t, agent.PermissionScopeOnce, permission.Request.Options[0].Scope)
	assert.Equal(t, agent.PermissionReject, permission.Request.Options[1].Kind)

	p.request(t, "form", "elicitation/create", map[string]any{
		"sessionId": sessionID, "mode": "form", "message": "Two questions",
		"requestedSchema": map[string]any{"type": "object", "properties": map[string]any{
			"q1":       map[string]string{"type": "string"},
			"q2":       map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": []string{"1", "2", "3"}}},
			"q1_other": map[string]string{"type": "string"},
		}},
	})
	form := nextEvent(t, ctx, stream, agent.EventInteractionRequested).Payload.(agent.InteractionRequestedPayload)
	assert.Equal(t, agent.InteractionForm, form.Request.Kind)
	assert.Contains(t, form.Request.RequestedSchema["properties"], "q1_other")
	allow := agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "a"}
	_, err = other.Answer(ctx, permission.Interaction, allow)
	assert.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(err))
	_, err = s.Answer(ctx, permission.Interaction, agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "always"})
	assert.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
	_, err = s.Answer(ctx, form.Interaction, allow)
	assert.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
	_, err = s.Answer(ctx, form.Interaction, agent.FormAnswer{Outcome: agent.FormAccept, Content: map[string]any{"q2": []any{1}}})
	assert.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
	assert.Empty(t, p.in)

	outcomes := make(chan error, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			_, err := s.Answer(ctx, permission.Interaction, allow)
			outcomes <- err
		})
	}
	wg.Wait()
	close(outcomes)
	var success int
	for err := range outcomes {
		if err == nil {
			success++
		} else {
			assert.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(err))
		}
	}
	assert.Equal(t, 1, success)
	frame = p.next(t, ctx, "")
	assert.JSONEq(t, `"perm"`, string(frame.ID))
	assert.JSONEq(t, `{"outcome":{"outcome":"selected","optionId":"a"}}`, string(frame.Result))
	closed := nextEvent(t, ctx, stream, agent.EventInteractionClosed).Payload.(agent.InteractionClosedPayload)
	assert.Equal(t, permission.Interaction, closed.Interaction)
	assert.Equal(t, agent.InteractionAnswered, closed.Outcome)

	receipt, err := s.Answer(ctx, form.Interaction, agent.FormAnswer{Outcome: agent.FormAccept, Content: map[string]any{
		"q1": "2", "q2": []any{"1", "3"}, "q1_other": "custom text",
	}})
	require.NoError(t, err)
	assert.Equal(t, form.Interaction, receipt.Interaction)
	assert.Equal(t, new(true), receipt.Acceptance.Sent)
	assert.Nil(t, receipt.Acceptance.NativeAccepted)
	frame = p.next(t, ctx, "")
	assert.JSONEq(t, `"form"`, string(frame.ID))
	assert.JSONEq(t, `{"action":"accept","content":{"q1":"2","q2":["1","3"],"q1_other":"custom text"}}`, string(frame.Result))
	closed = nextEvent(t, ctx, stream, agent.EventInteractionClosed).Payload.(agent.InteractionClosedPayload)
	assert.Equal(t, form.Interaction, closed.Interaction)

	p.request(t, "reject", "session/request_permission", permissionParams)
	nextNativeEvent(t, ctx, stream, agent.NativeEventUnsupported)
	rejected := nextEvent(t, ctx, stream, agent.EventInteractionRequested).Payload.(agent.InteractionRequestedPayload)
	_, err = s.Answer(ctx, rejected.Interaction, agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "r"})
	require.NoError(t, err)
	frame = p.next(t, ctx, "")
	assert.JSONEq(t, `{"outcome":{"outcome":"selected","optionId":"r"}}`, string(frame.Result))
	nextEvent(t, ctx, stream, agent.EventInteractionClosed)
	p.reply(t, prompt, map[string]any{"stopReason": "end_turn"})
	nextEvent(t, ctx, stream, agent.EventSessionStateUpdate)
}

func TestSteerInterruptAndClose(t *testing.T) {
	s, p, ctx := runningSession(t)
	unsupported, err := s.Interrupt(ctx, agent.InterruptOptions{OncePerTarget: true})
	require.Equal(t, agent.ErrorUnsupported, agent.CodeOf(err))
	require.Equal(t, new(false), unsupported.Acceptance.Sent)
	stream, err := s.Events()
	require.NoError(t, err)
	nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)

	promptCtx, cancel := context.WithCancel(ctx)
	first, err := s.StartOrSteer(agent.WithTraceContext(promptCtx, agent.TraceContext{Traceparent: "malformed"}), textInput("initial"))
	require.NoError(t, err)
	initial := p.next(t, ctx, "session/prompt")
	cancel()
	steered, err := s.StartOrSteer(ctx, textInput("steer"))
	require.NoError(t, err)
	next := p.next(t, ctx, "session/prompt")
	assert.NotEqual(t, first.Submission, steered.Submission)
	assert.Equal(t, agent.InputApplied, steered.Result)
	assert.NotEqual(t, initial.ID, next.ID)

	p.reply(t, initial, map[string]any{"stopReason": "end_turn"})
	nextEvent(t, ctx, stream, agent.EventSessionNativeEvent)
	interrupt, err := s.Interrupt(ctx, agent.InterruptOptions{})
	require.NoError(t, err)
	assert.Equal(t, agent.InterruptAcknowledged, interrupt.Result)
	req := p.next(t, ctx, "session/cancel")
	assert.JSONEq(t, `{"sessionId":"synthetic-session"}`, string(req.Params))
	p.reply(t, next, map[string]any{"stopReason": string(agent.PermissionCancelled)})
	idle := nextEvent(t, ctx, stream, agent.EventSessionStateUpdate)
	assert.Equal(t, string(agent.PermissionCancelled), idle.Payload.(agent.StateUpdatePayload).StopReason)

	_, err = s.StartOrSteer(ctx, textInput("leave an interaction pending"))
	require.NoError(t, err)
	p.next(t, ctx, "session/prompt")
	p.request(t, "pending", "elicitation/create", map[string]any{
		"sessionId": sessionID, "mode": "form", "message": "Question",
		"requestedSchema": map[string]any{"type": "object", "properties": map[string]any{}},
	})
	pending := nextEvent(t, ctx, stream, agent.EventInteractionRequested).Payload.(agent.InteractionRequestedPayload)
	var wg sync.WaitGroup
	results := make(chan error, 3)
	wg.Go(func() { results <- s.Close(ctx) })
	wg.Go(func() { results <- s.Close(ctx) })
	wg.Go(func() {
		_, err := s.Interrupt(ctx, agent.InterruptOptions{})
		if agent.CodeOf(err) == agent.ErrorClosed {
			err = nil
		}
		results <- err
	})
	wg.Wait()
	close(results)
	for err := range results {
		require.NoError(t, err)
	}
	closed := nextEvent(t, ctx, stream, agent.EventInteractionClosed).Payload.(agent.InteractionClosedPayload)
	assert.Equal(t, pending.Interaction, closed.Interaction)
	assert.Equal(t, agent.InteractionExpired, closed.Outcome)
	_, err = stream.Next(ctx)
	require.ErrorIs(t, err, io.EOF)
	assert.NoError(t, s.Wait(ctx))
	_, err = s.Answer(ctx, pending.Interaction, agent.FormAnswer{Outcome: agent.FormCancel})
	assert.Equal(t, agent.ErrorClosed, agent.CodeOf(err))
}

func TestInterruptCancelsPendingInteractions(t *testing.T) {
	s, p, ctx := runningSession(t)
	stream, err := s.Events()
	require.NoError(t, err)
	nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)
	_, err = s.StartOrSteer(ctx, textInput("ask questions"))
	require.NoError(t, err)
	prompt := p.next(t, ctx, "session/prompt")

	p.request(t, "permission", "session/request_permission", map[string]any{
		"sessionId": sessionID,
		"toolCall":  map[string]string{"toolCallId": "tool", "title": "Run command"},
		"options":   []map[string]string{{"optionId": "allow", "name": "Allow", "kind": "allow_once"}},
	})
	permission := nextEvent(t, ctx, stream, agent.EventInteractionRequested).Payload.(agent.InteractionRequestedPayload)
	formParams := map[string]any{
		"sessionId": sessionID, "mode": "form", "message": "Question",
		"requestedSchema": map[string]any{"type": "object", "properties": map[string]any{}},
	}
	p.request(t, "form", "elicitation/create", formParams)
	form := nextEvent(t, ctx, stream, agent.EventInteractionRequested).Payload.(agent.InteractionRequestedPayload)

	receipt, err := s.Interrupt(ctx, agent.InterruptOptions{})
	require.NoError(t, err)
	assert.Equal(t, agent.InterruptAcknowledged, receipt.Result)
	var cancels int
	replies := make(map[string]string)
	for range 3 {
		reply := p.nextFrame(t, ctx)
		if reply.Method == "session/cancel" {
			cancels++
		} else {
			require.Empty(t, reply.Method)
			replies[string(reply.ID)] = string(reply.Result)
		}
	}
	assert.Equal(t, 1, cancels)
	assert.JSONEq(t, `{"outcome":{"outcome":"`+string(agent.PermissionCancelled)+`"}}`, replies[`"permission"`])
	assert.JSONEq(t, `{"action":"cancel"}`, replies[`"form"`])
	for _, ref := range []agent.InteractionRef{permission.Interaction, form.Interaction} {
		closed := nextEvent(t, ctx, stream, agent.EventInteractionClosed).Payload.(agent.InteractionClosedPayload)
		assert.Equal(t, ref, closed.Interaction)
		assert.Equal(t, agent.InteractionExpired, closed.Outcome)
	}
	_, err = s.Answer(ctx, permission.Interaction, agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "allow"})
	assert.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(err))
	_, err = s.Answer(ctx, form.Interaction, agent.FormAnswer{Outcome: agent.FormCancel})
	assert.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(err))

	repeated, err := s.Interrupt(ctx, agent.InterruptOptions{})
	require.NoError(t, err)
	assert.Equal(t, receipt, repeated)
	p.next(t, ctx, "session/cancel")
	p.reply(t, prompt, map[string]any{"stopReason": string(agent.PermissionCancelled)})
	nextEvent(t, ctx, stream, agent.EventSessionStateUpdate)
	_, err = s.StartOrSteer(ctx, textInput("new work"))
	require.NoError(t, err)
	p.next(t, ctx, "session/prompt")
	p.request(t, "new-form", "elicitation/create", formParams)
	nextEvent(t, ctx, stream, agent.EventInteractionRequested)
}

type blockedSessionWriter struct {
	net.Conn
	match            string
	blockAt          int32
	afterFrame       bool
	blockOnNextWrite bool
	writes           atomic.Int32
	entered          chan struct{}
	release          chan struct{}
	closed           chan struct{}
	once             sync.Once
}

func (w *blockedSessionWriter) Write(data []byte) (int, error) {
	block := w.blockOnNextWrite
	w.blockOnNextWrite = false
	if bytes.Contains(data, []byte(w.match)) && w.writes.Add(1) == w.blockAt {
		block = !w.afterFrame || bytes.HasSuffix(data, []byte{'\n'})
		w.blockOnNextWrite = !block
	}
	if !block {
		return w.Conn.Write(data)
	}
	var written int
	if w.afterFrame {
		var err error
		written, err = w.Conn.Write(data)
		if err != nil {
			return written, err
		}
	}
	close(w.entered)
	select {
	case <-w.release:
	case <-w.closed:
		return written, net.ErrClosed
	}
	if w.afterFrame {
		return written, nil
	}
	return w.Conn.Write(data)
}

func (w *blockedSessionWriter) Close() error {
	w.once.Do(func() { close(w.closed) })
	return w.Conn.Close()
}

func blockedWriterSession(t *testing.T, match string, blockAt int32) (*adapter.Core, agent.Session, *peer, *blockedSessionWriter, context.Context) {
	t.Helper()
	return openBlockedWriterSession(t, &blockedSessionWriter{match: match, blockAt: blockAt})
}

func openBlockedWriterSession(t *testing.T, writer *blockedSessionWriter, additional ...*blockedSessionWriter) (*adapter.Core, agent.Session, *peer, *blockedSessionWriter, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	local, remote := net.Pipe()
	t.Cleanup(func() { _ = remote.Close() })
	connection := local
	for _, gate := range append([]*blockedSessionWriter{writer}, additional...) {
		gate.Conn = connection
		gate.entered = make(chan struct{})
		gate.release = make(chan struct{})
		gate.closed = make(chan struct{})
		connection = gate
	}
	core := adapter.New(adapter.Config{ClientFactory: func(_ context.Context, opts native.ProcessOptions) (*native.Client, error) {
		return native.Attach(connection, local, opts.ConnectionOptions)
	}})
	peer := startPeer(remote, false)
	_, err := core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = core.Stop(context.Background()) })
	s, err := core.Open(ctx, agent.OpenOptions{Cwd: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close(context.Background()) })
	peer.next(t, ctx, "initialize")
	peer.next(t, ctx, "session/new")
	return core, s, peer, writer, ctx
}

func TestInterruptedWriteHoldsNewWorkUntilSettled(t *testing.T) {
	synctest.Test(t, testInterruptedWriteHoldsNewWorkUntilSettled)
}

func testInterruptedWriteHoldsNewWorkUntilSettled(t *testing.T) {
	_, s, peer, writer, ctx := blockedWriterSession(t, `"method":"session/cancel"`, 1)
	stream, err := s.Events()
	require.NoError(t, err)
	nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)
	t.Cleanup(func() {
		assert.NoError(t, s.Close(context.Background()))
		for {
			if _, err := stream.Next(context.Background()); err != nil {
				break
			}
		}
	})
	_, err = s.StartOrSteer(ctx, textInput("first"))
	require.NoError(t, err)
	peer.next(t, ctx, "session/prompt")
	peer.request(t, "form", "elicitation/create", map[string]any{
		"sessionId": sessionID, "mode": "form", "message": "Question",
		"requestedSchema": map[string]any{"type": "object", "properties": map[string]any{}},
	})
	form := nextEvent(t, ctx, stream, agent.EventInteractionRequested).Payload.(agent.InteractionRequestedPayload)
	formParams := map[string]any{
		"sessionId": sessionID, "mode": "form", "message": "Question during cancellation",
		"requestedSchema": map[string]any{"type": "object", "properties": map[string]any{}},
	}

	interruptCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	result := make(chan error, 1)
	receipts := make(chan agent.InterruptReceipt, 1)
	go func() {
		receipt, err := s.Interrupt(interruptCtx, agent.InterruptOptions{})
		receipts <- receipt
		result <- err
	}()
	select {
	case <-writer.entered:
	case <-ctx.Done():
		require.NoError(t, ctx.Err(), "interrupt did not reach the writer")
	}
	closed := nextEvent(t, ctx, stream, agent.EventInteractionClosed).Payload.(agent.InteractionClosedPayload)
	assert.Equal(t, form.Interaction, closed.Interaction)
	_, err = s.Answer(ctx, form.Interaction, agent.FormAnswer{Outcome: agent.FormDecline})
	var answerErr *agent.Error
	require.ErrorAs(t, err, &answerErr)
	assert.Equal(t, agent.ErrorReasonInteractionNotPending, answerErr.Reason)
	peer.request(t, "late-form", "elicitation/create", formParams)
	synctest.Wait()
	cancel()
	select {
	case err := <-result:
		assert.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(err))
		assert.ErrorIs(t, err, context.Canceled)
	case <-ctx.Done():
		require.NoError(t, ctx.Err(), "interrupt did not return")
	}
	unknown := <-receipts
	assert.Equal(t, agent.Acceptance{}, unknown.Acceptance)
	repeated, err := s.Interrupt(ctx, agent.InterruptOptions{})
	require.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(err))
	assert.Equal(t, agent.InterruptReceipt{Acceptance: agent.Acceptance{Sent: new(false)}}, repeated)
	blocked, err := s.StartOrSteer(ctx, textInput("too early"))
	require.NoError(t, err)
	assert.Equal(t, agent.InputNotApplied, blocked.Result)

	close(writer.release)
	replies := make(map[string]string)
	var cancels int
	for range 3 {
		reply := peer.nextFrame(t, ctx)
		if reply.Method == "session/cancel" {
			cancels++
		} else {
			require.Empty(t, reply.Method)
			replies[string(reply.ID)] = string(reply.Result)
		}
	}
	assert.Equal(t, 1, cancels)
	assert.JSONEq(t, `{"action":"cancel"}`, replies[`"form"`])
	assert.JSONEq(t, `{"action":"cancel"}`, replies[`"late-form"`])
	nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)
	synctest.Wait()
	next, err := s.StartOrSteer(ctx, textInput("after the cancel write"))
	require.NoError(t, err)
	assert.Equal(t, agent.InputApplied, next.Result)
	peer.next(t, ctx, "session/prompt")
	peer.request(t, "next-form", "elicitation/create", formParams)
	nextEvent(t, ctx, stream, agent.EventInteractionRequested)
}

func TestInterruptFirstPromptDuringWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, s, peer, writer, ctx := blockedWriterSession(t, `"method":"session/prompt"`, 1)
		promptResult := make(chan agent.InputReceipt, 1)
		promptErr := make(chan error, 1)
		go func() {
			receipt, err := s.StartOrSteer(ctx, textInput("first"))
			promptResult <- receipt
			promptErr <- err
		}()
		<-writer.entered

		interruptResult := make(chan agent.InterruptReceipt, 1)
		interruptErr := make(chan error, 1)
		go func() {
			receipt, err := s.Interrupt(ctx, agent.InterruptOptions{})
			interruptResult <- receipt
			interruptErr <- err
		}()
		synctest.Wait()
		require.Empty(t, interruptResult)
		close(writer.release)
		peer.next(t, ctx, "session/prompt")
		peer.next(t, ctx, "session/cancel")

		require.NoError(t, <-promptErr)
		require.NoError(t, <-interruptErr)
		prompt := <-promptResult
		interrupted := <-interruptResult
		assert.Equal(t, agent.InputApplied, prompt.Result)
		assert.Equal(t, agent.InterruptAcknowledged, interrupted.Result)
	})
}

func TestInterruptWithdrawsQueuedSteer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, s, peer, writer, ctx := blockedWriterSession(t, `"method":"session/set_config_option"`, 1)
		_, err := s.StartOrSteer(ctx, textInput("first"))
		require.NoError(t, err)
		peer.next(t, ctx, "session/prompt")
		configErr := make(chan error, 1)
		go func() {
			_, err := s.(agent.ConfigController).SetConfig(ctx, agent.ConfigChange{ID: agent.ConfigModel, Value: "example"})
			configErr <- err
		}()
		<-writer.entered
		steer := make(chan agent.InputReceipt, 1)
		steerErr := make(chan error, 1)
		go func() {
			receipt, err := s.StartOrSteer(ctx, textInput("withdraw this steer"))
			steer <- receipt
			steerErr <- err
		}()
		synctest.Wait()
		require.Empty(t, steer)

		interruptResult := make(chan agent.InterruptReceipt, 1)
		interruptErr := make(chan error, 1)
		go func() {
			receipt, err := s.Interrupt(ctx, agent.InterruptOptions{})
			interruptResult <- receipt
			interruptErr <- err
		}()
		synctest.Wait()
		require.Len(t, steer, 1)
		require.NoError(t, <-steerErr)
		withdrawn := <-steer
		assert.Equal(t, agent.InputNotApplied, withdrawn.Result)
		assert.Equal(t, new(false), withdrawn.Acceptance.Sent)
		require.Empty(t, interruptResult)

		close(writer.release)
		config := peer.next(t, ctx, "session/set_config_option")
		peer.next(t, ctx, "session/cancel")
		peer.reply(t, config, map[string]any{"configOptions": []any{}})
		require.NoError(t, <-configErr)
		stream, err := s.Events()
		require.NoError(t, err)
		nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)
		nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)
		require.NoError(t, <-interruptErr)
		assert.Equal(t, agent.InterruptReceipt{Result: agent.InterruptAcknowledged, Acceptance: agent.Acceptance{Sent: new(true)}}, <-interruptResult)

		next, err := s.StartOrSteer(ctx, textInput("after cancel"))
		require.NoError(t, err)
		assert.Equal(t, agent.InputApplied, next.Result)
		assert.Contains(t, string(peer.next(t, ctx, "session/prompt").Params), "after cancel")
		synctest.Wait()
		assert.Empty(t, peer.in)
	})
}

func TestInterruptSettlesSubmittedAnswersAtTheWriteBoundary(t *testing.T) {
	for _, scenario := range []struct {
		name, match                string
		permissionReply, formReply string
		wantPermissionSent         bool
	}{
		{
			name: "both_queued", match: `"method":"session/set_config_option"`,
			permissionReply: `{"outcome":{"outcome":"` + string(agent.PermissionCancelled) + `"}}`,
			formReply:       `{"action":"cancel"}`,
		},
		{
			name: "permission_writing", match: `"id":"permission"`,
			permissionReply:    `{"outcome":{"outcome":"selected","optionId":"allow"}}`,
			formReply:          `{"action":"cancel"}`,
			wantPermissionSent: true,
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				_, session, peer, writer, ctx := blockedWriterSession(t, scenario.match, 1)
				stream, err := session.Events()
				require.NoError(t, err)
				nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)
				t.Cleanup(func() {
					assert.NoError(t, session.Close(context.Background()))
					for {
						if _, err := stream.Next(context.Background()); err != nil {
							break
						}
					}
				})
				_, err = session.StartOrSteer(ctx, textInput("ask questions"))
				require.NoError(t, err)
				peer.next(t, ctx, "session/prompt")
				peer.request(t, "permission", "session/request_permission", map[string]any{
					"sessionId": sessionID,
					"toolCall":  map[string]string{"toolCallId": "tool", "title": "Run command"},
					"options":   []map[string]string{{"optionId": "allow", "name": "Allow", "kind": "allow_once"}},
				})
				permission := nextEvent(t, ctx, stream, agent.EventInteractionRequested).Payload.(agent.InteractionRequestedPayload)
				peer.request(t, "form", "elicitation/create", map[string]any{
					"sessionId": sessionID, "mode": "form", "message": "Question",
					"requestedSchema": map[string]any{"type": "object", "properties": map[string]any{}},
				})
				form := nextEvent(t, ctx, stream, agent.EventInteractionRequested).Payload.(agent.InteractionRequestedPayload)

				configErr := make(chan error, 1)
				if !scenario.wantPermissionSent {
					go func() {
						_, err := session.(agent.ConfigController).SetConfig(ctx, agent.ConfigChange{ID: agent.ConfigModel, Value: "example"})
						configErr <- err
					}()
					<-writer.entered
				}
				type answerResult struct {
					receipt agent.InteractionReceipt
					err     error
				}
				permissionDone := make(chan answerResult, 1)
				go func() {
					receipt, err := session.Answer(ctx, permission.Interaction, agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "allow"})
					permissionDone <- answerResult{receipt, err}
				}()
				if scenario.wantPermissionSent {
					<-writer.entered
				}
				formDone := make(chan answerResult, 1)
				go func() {
					receipt, err := session.Answer(ctx, form.Interaction, agent.FormAnswer{
						Outcome: agent.FormAccept, Content: map[string]any{},
					})
					formDone <- answerResult{receipt, err}
				}()
				synctest.Wait()
				require.Empty(t, permissionDone)
				require.Empty(t, formDone)

				interruptDone := make(chan error, 1)
				go func() {
					_, err := session.Interrupt(ctx, agent.InterruptOptions{})
					interruptDone <- err
				}()
				synctest.Wait()
				checkWithdrawn := func(done <-chan answerResult) {
					t.Helper()
					require.Len(t, done, 1)
					result := <-done
					var answerErr *agent.Error
					require.ErrorAs(t, result.err, &answerErr)
					assert.Equal(t, agent.ErrorReasonInteractionNotPending, answerErr.Reason)
					assert.Equal(t, new(false), result.receipt.Acceptance.Sent)
				}
				checkWithdrawn(formDone)
				if !scenario.wantPermissionSent {
					checkWithdrawn(permissionDone)
					closed := nextEvent(t, ctx, stream, agent.EventInteractionClosed).Payload.(agent.InteractionClosedPayload)
					assert.Equal(t, permission.Interaction, closed.Interaction)
					assert.Equal(t, agent.InteractionExpired, closed.Outcome)
				}
				closed := nextEvent(t, ctx, stream, agent.EventInteractionClosed).Payload.(agent.InteractionClosedPayload)
				assert.Equal(t, form.Interaction, closed.Interaction)
				assert.Equal(t, agent.InteractionExpired, closed.Outcome)

				close(writer.release)
				if !scenario.wantPermissionSent {
					config := peer.next(t, ctx, "session/set_config_option")
					peer.reply(t, config, map[string]any{"configOptions": []any{}})
					require.NoError(t, <-configErr)
					nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)
				}
				replies := make(map[string]string)
				var cancels int
				for range 3 {
					reply := peer.nextFrame(t, ctx)
					if reply.Method == "session/cancel" {
						cancels++
					} else {
						assert.Empty(t, reply.Method)
						replies[string(reply.ID)] = string(reply.Result)
					}
				}
				require.NoError(t, <-interruptDone)
				assert.Equal(t, 1, cancels)
				assert.JSONEq(t, scenario.permissionReply, replies[`"permission"`])
				assert.JSONEq(t, scenario.formReply, replies[`"form"`])
				if scenario.wantPermissionSent {
					result := <-permissionDone
					require.NoError(t, result.err)
					assert.Equal(t, new(true), result.receipt.Acceptance.Sent)
					closed := nextEvent(t, ctx, stream, agent.EventInteractionClosed).Payload.(agent.InteractionClosedPayload)
					assert.Equal(t, permission.Interaction, closed.Interaction)
					assert.Equal(t, agent.InteractionAnswered, closed.Outcome)
				}
			})
		})
	}
}

func TestBlockedSteerRacesWithInterruptAndClose(t *testing.T) {
	core, s, peer, writer, ctx := blockedWriterSession(t, `"method":"session/prompt"`, 2)
	_, err := s.StartOrSteer(ctx, textInput("first"))
	require.NoError(t, err)
	peer.next(t, ctx, "session/prompt")

	type result struct {
		receipt agent.InputReceipt
		err     error
	}
	steer := make(chan result, 1)
	go func() {
		receipt, err := s.StartOrSteer(ctx, textInput("blocked steer"))
		steer <- result{receipt, err}
	}()
	select {
	case <-writer.entered:
	case <-ctx.Done():
		require.NoError(t, ctx.Err(), "steer did not reach the writer")
	}
	receipt, err := s.StartOrSteer(ctx, textInput("concurrent write"))
	require.NoError(t, err)
	assert.Equal(t, agent.InputNotApplied, receipt.Result)
	assert.Equal(t, new(false), receipt.Acceptance.Sent)
	assert.Empty(t, receipt.Submission)

	interrupt := make(chan error, 1)
	go func() {
		_, err := s.Interrupt(ctx, agent.InterruptOptions{})
		interrupt <- err
	}()
	require.NoError(t, s.Close(ctx))
	select {
	case result := <-steer:
		require.Error(t, result.err)
		assert.Equal(t, agent.InputNotApplied, result.receipt.Result)
		assert.Equal(t, new(false), result.receipt.Acceptance.Sent)
	case <-ctx.Done():
		require.NoError(t, ctx.Err(), "steer was not released by close")
	}
	select {
	case err := <-interrupt:
		assert.Equal(t, agent.ErrorClosed, agent.CodeOf(err))
	case <-ctx.Done():
		require.NoError(t, ctx.Err(), "interrupt was not released by close")
	}
	require.NoError(t, core.Stop(ctx))
	assert.Empty(t, peer.in)
}

func TestStartOrSteerCancelsQueuedAndBlockedWrites(t *testing.T) {
	t.Run("queued behind blocked write", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			_, s, peer, writer, ctx := blockedWriterSession(t, `"method":"session/set_config_option"`, 1)
			controller := s.(agent.ConfigController)
			configDone := make(chan error, 1)
			go func() {
				_, err := controller.SetConfig(ctx, agent.ConfigChange{ID: agent.ConfigModel, Value: "next"})
				configDone <- err
			}()
			select {
			case <-writer.entered:
			case <-ctx.Done():
				require.NoError(t, ctx.Err(), "config write did not reach the writer")
			}

			type promptResult struct {
				receipt agent.InputReceipt
				err     error
			}
			promptCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			promptDone := make(chan promptResult, 1)
			go func() {
				receipt, err := s.StartOrSteer(promptCtx, textInput("queued"))
				promptDone <- promptResult{receipt, err}
			}()
			synctest.Wait()
			cancel()
			synctest.Wait()
			select {
			case got := <-promptDone:
				require.ErrorIs(t, got.err, context.Canceled)
				assert.Equal(t, agent.InputNotApplied, got.receipt.Result)
				assert.Equal(t, new(false), got.receipt.Acceptance.Sent)
				assert.Empty(t, got.receipt.Submission)
			default:
				require.Fail(t, "queued StartOrSteer did not return on context cancellation")
			}

			close(writer.release)
			configReq := peer.next(t, ctx, "session/set_config_option")
			peer.reply(t, configReq, map[string]any{"configOptions": []any{}})
			require.NoError(t, <-configDone)
			stream, err := s.Events()
			require.NoError(t, err)
			nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)
			nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)
			synctest.Wait()
			assert.Empty(t, peer.in)
		})
	})

	t.Run("blocked in writer", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			_, s, peer, writer, ctx := blockedWriterSession(t, `"method":"session/prompt"`, 1)
			type promptResult struct {
				receipt agent.InputReceipt
				err     error
			}
			promptCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			promptDone := make(chan promptResult, 1)
			go func() {
				receipt, err := s.StartOrSteer(promptCtx, textInput("blocked"))
				promptDone <- promptResult{receipt, err}
			}()
			select {
			case <-writer.entered:
			case <-ctx.Done():
				require.NoError(t, ctx.Err(), "prompt did not reach the writer")
			}
			cancel()
			synctest.Wait()
			select {
			case got := <-promptDone:
				assert.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(got.err))
				assert.ErrorIs(t, got.err, context.Canceled)
				assert.Empty(t, got.receipt.Result)
				assert.Nil(t, got.receipt.Acceptance.Sent)
				assert.Empty(t, got.receipt.Submission)
			default:
				require.Fail(t, "blocked StartOrSteer did not return on context cancellation")
			}

			concurrent, err := s.StartOrSteer(ctx, textInput("too early"))
			require.NoError(t, err)
			assert.Equal(t, agent.InputNotApplied, concurrent.Result)
			assert.Equal(t, new(false), concurrent.Acceptance.Sent)

			close(writer.release)
			first := peer.next(t, ctx, "session/prompt")
			synctest.Wait()
			followUp, err := s.StartOrSteer(ctx, textInput("after unblock"))
			require.NoError(t, err)
			assert.Equal(t, agent.InputApplied, followUp.Result)
			assert.Equal(t, new(true), followUp.Acceptance.Sent)
			second := peer.next(t, ctx, "session/prompt")
			peer.reply(t, first, map[string]any{"stopReason": "end_turn"})
			peer.reply(t, second, map[string]any{"stopReason": "end_turn"})
		})
	})
}

func TestSteeredPromptEmptyRPCErrorMessageUsesFallback(t *testing.T) {
	s, peer, ctx := runningSession(t)
	stream, err := s.Events()
	require.NoError(t, err)
	nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)

	_, err = s.StartOrSteer(ctx, textInput("first"))
	require.NoError(t, err)
	first := peer.next(t, ctx, "session/prompt")

	_, err = s.StartOrSteer(ctx, textInput("steered"))
	require.NoError(t, err)
	second := peer.next(t, ctx, "session/prompt")

	peer.send(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      first.ID,
		"error":   map[string]any{"code": -32000, "message": ""},
	})
	errEvent := nextEvent(t, ctx, stream, agent.EventSessionError).Payload.(agent.SessionErrorPayload)
	assert.Equal(t, "Antigravity prompt failed", errEvent.Message)
	assert.Equal(t, "prompt_failed", errEvent.Reason)

	peer.reply(t, second, map[string]any{"stopReason": "end_turn"})
	idle := nextEvent(t, ctx, stream, agent.EventSessionStateUpdate).Payload.(agent.StateUpdatePayload)
	assert.Equal(t, agent.StateIdle, idle.State)
	assert.Equal(t, "end_turn", idle.StopReason)
}

func TestFinalMessageFromPromptChunks(t *testing.T) {
	s, p, ctx := runningSession(t)
	stream, err := s.Events()
	require.NoError(t, err)
	nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)
	var previous string
	for _, stop := range []string{string(agent.PermissionCancelled), "end_turn", "end_turn"} {
		_, err := s.StartOrSteer(ctx, textInput("prompt"))
		require.NoError(t, err)
		request := p.next(t, ctx, "session/prompt")
		textHistoryUpdate(t, p, "agent_message_chunk", "first ")
		nextNativeEvent(t, ctx, stream, agent.NativeEventExpanded)
		before := agent.StateIdle
		if previous == "" {
			before = agent.StateUnknown
		}
		assertRunning(t, ctx, stream, before)
		first := nextEvent(t, ctx, stream, agent.EventAgentMessageChunk).Payload.(agent.MessageChunk)
		assert.NotEqual(t, previous, first.MessageID)
		previous = first.MessageID
		first.Content[0].Text.Text = "consumer mutation"
		p.update(t, map[string]any{"sessionUpdate": "usage_update", "used": 100, "size": 1000})
		nextEvent(t, ctx, stream, agent.EventSessionUsageUpdate)
		textHistoryUpdate(t, p, "agent_message_chunk", "second")
		second := nextEvent(t, ctx, stream, agent.EventAgentMessageChunk).Payload.(agent.MessageChunk)
		assert.Equal(t, first.MessageID, second.MessageID)
		p.reply(t, request, map[string]any{"stopReason": stop})
		if stop == "end_turn" {
			nextNativeEvent(t, ctx, stream, agent.NativeEventExpanded)
			message := nextEvent(t, ctx, stream, agent.EventAgentMessage).Payload.(agent.AgentMessage)
			assert.Equal(t, first.MessageID, message.MessageID)
			require.Len(t, message.Content, 2)
			assert.Equal(t, "first ", message.Content[0].Text.Text)
			assert.Equal(t, "second", message.Content[1].Text.Text)
		}
		idle := nextEvent(t, ctx, stream, agent.EventSessionStateUpdate)
		assert.Equal(t, agent.StateIdle, idle.Payload.(agent.StateUpdatePayload).State)
	}
}

func TestIncompleteMessageStaysPreview(t *testing.T) {
	s, p, ctx := runningSession(t)
	stream, err := s.Events()
	require.NoError(t, err)
	nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)
	_, err = s.StartOrSteer(ctx, textInput("prompt"))
	require.NoError(t, err)
	request := p.next(t, ctx, "session/prompt")
	textHistoryUpdate(t, p, "agent_message_chunk", "before")
	nextNativeEvent(t, ctx, stream, agent.NativeEventExpanded)
	assertRunning(t, ctx, stream, agent.StateUnknown)
	nextEvent(t, ctx, stream, agent.EventAgentMessageChunk)
	p.update(t, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "future"}})
	nextNativeEvent(t, ctx, stream, agent.NativeEventUnsupported)
	textHistoryUpdate(t, p, "agent_message_chunk", "after")
	nextEvent(t, ctx, stream, agent.EventAgentMessageChunk)
	p.reply(t, request, map[string]any{"stopReason": "end_turn"})
	nextEvent(t, ctx, stream, agent.EventSessionStateUpdate)
}
