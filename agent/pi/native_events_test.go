package agentpi_test

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/zoumo/agent-sdk-go/agent"
)

func TestPiNativeEventStream(t *testing.T) {
	const (
		delta  = `{"type":"message_update","assistantMessageEvent":{"type":"thinking_delta","contentIndex":0,"delta":"think"}}`
		dialog = `{"type":"extension_ui_request","id":"dialog-1","method":"input","title":"Agent SDK question: {\"question\":\"What color?\",\"toolCallId\":\"call-1\"}","timeout":60000}`
	)
	frames := []struct {
		raw      string
		reason   agent.NativeEventReason
		business []agent.EventType
	}{
		{`{"type":"agent_start"}`, "", []agent.EventType{agent.EventSessionStateUpdate}},
		{`{"type":"turn_start"}`, agent.NativeEventConsumed, nil},
		{`{"type":"message_start","message":{"role":"assistant","content":[]}}`, agent.NativeEventConsumed, nil},
		{`{"type":"message_update","assistantMessageEvent":{"type":"thinking_start","contentIndex":0}}`, agent.NativeEventConsumed, nil},
		{delta, "", []agent.EventType{agent.EventAgentThinkingChunk}},
		{delta, "", []agent.EventType{agent.EventAgentThinkingChunk}},
		{`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":2,"delta":"answer"}}`, "", []agent.EventType{agent.EventAgentMessageChunk}},
		{`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":42}}`, agent.NativeEventUnsupported, nil},
		{`{"type":"message_end","message":{"role":"assistant","content":[{"type":"thinking","thinking":"think"},{"type":"future","data":null},{"type":"text","text":"answer"},{"type":"text","text":42},{"type":"future2","n":9007199254740993},{"type":"text","text":"after"}],"stopReason":"error","errorMessage":"failed"}}`, agent.NativeEventUnsupported, []agent.EventType{agent.EventAgentThinking, agent.EventAgentMessage, agent.EventAgentMessage, agent.EventSessionError}},
		{`{"type":"message_start","message":{"role":"assistant","content":[]}}`, agent.NativeEventConsumed, nil},
		{`{"type":"message_end","message":{"role":"assistant","content":[{"type":"thinking","thinking":"again"},{"type":"text","text":"done"}],"stopReason":"stop"}}`, agent.NativeEventExpanded, []agent.EventType{agent.EventAgentThinking, agent.EventAgentMessage}},
		{dialog, agent.NativeEventExpanded, []agent.EventType{agent.EventSessionStateUpdate, agent.EventInteractionRequested}},
		{dialog, agent.NativeEventConsumed, nil},
		{`{"type":"agent_end","messages":[]}`, agent.NativeEventConsumed, nil},
		{`{"type":"agent_settled","aborted":false}`, agent.NativeEventExpanded, []agent.EventType{agent.EventInteractionClosed, agent.EventSessionStateUpdate}},
		{dialog, agent.NativeEventConsumed, nil},
		{`{"type":"compaction_end","result":{"summary":"retained"}}`, agent.NativeEventConsumed, nil},
		{`{"type":"future_event","extra":null}`, agent.NativeEventUnsupported, nil},
	}
	var script usagePeerScript
	for _, frame := range frames {
		script.PromptEvents = append(script.PromptEvents, json.RawMessage(frame.raw))
	}
	for _, resume := range []bool{false, true} {
		mode := "open"
		if resume {
			mode = "resume"
		}
		t.Run(mode, func(t *testing.T) {
			var baseline []agent.Payload
			for _, setting := range []string{"default", "false", "true"} {
				t.Run(setting, func(t *testing.T) {
					options := agent.OpenOptions{Tools: agent.ToolOptions{Elicitation: new(true)}}
					if setting != "default" {
						options.DisableNativeEvents = setting == "true"
					}
					f := openUsageFixture(t, script, resume, true, options, nil)
					_, err := f.session.StartOrSteer(f.ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "project frames"}}}})
					require.NoError(t, err)
					next := func(want agent.EventType) agent.Event {
						t.Helper()
						ev, err := f.stream.Next(f.ctx)
						require.NoError(t, err)
						require.Equal(t, want, ev.Type())
						require.NoError(t, ev.Validate())
						return ev
					}
					var ids piNativeTestIDs
					var business []agent.Payload
					for i, frame := range frames {
						if !options.DisableNativeEvents && frame.reason != "" {
							ev := next(agent.EventSessionNativeEvent)
							assert.Equal(t, frame.reason, ev.Payload.(agent.NativeEventPayload).Reason, "frame %d", i)
							assertPiNativeRaw(t, frame.raw, ev.Native)
						}
						for _, want := range frame.business {
							ev := next(want)
							if !options.DisableNativeEvents && frame.reason == "" {
								assertPiNativeRaw(t, frame.raw, ev.Native)
							} else {
								assert.Nil(t, ev.Native, "frame %d", i)
							}
							business = append(business, ids.normalize(ev.Payload))
						}
					}
					require.NoError(t, f.session.Close(f.ctx))
					_, err = f.stream.Next(f.ctx)
					require.ErrorIs(t, err, io.EOF)
					// IDs preserve both the native block index and cross-event relationships.
					assert.Equal(t, "1:0", business[1].(agent.ThinkingChunk).MessageID)
					assert.Equal(t, business[1], business[2])
					assert.Equal(t, "1:2", business[3].(agent.MessageChunk).MessageID)
					assert.Equal(t, "1:0", business[4].(agent.AgentThinking).MessageID)
					assert.Equal(t, "1:2", business[5].(agent.AgentMessage).MessageID)
					assert.Equal(t, "1:5", business[6].(agent.AgentMessage).MessageID)
					assert.Equal(t, "failed", business[7].(agent.SessionErrorPayload).Message)
					request := business[11].(agent.InteractionRequestedPayload)
					closed := business[12].(agent.InteractionClosedPayload)
					assert.Equal(t, request.Interaction, closed.Interaction)
					assert.Equal(t, agent.InteractionCancelled, closed.Outcome)
					idle := business[13].(agent.StateUpdatePayload)
					assert.Equal(t, agent.StateIdle, idle.State)
					assert.Equal(t, "stop", idle.StopReason)
					if setting == "default" {
						baseline = business
					} else {
						assert.Equal(t, baseline, business)
					}
				})
			}
		})
	}
}

type piNativeTestIDs struct {
	messages    map[string]string
	interaction agent.InteractionRef
}

func (ids *piNativeTestIDs) normalize(payload agent.Payload) agent.Payload {
	messageID := func(id string) string {
		message, block, _ := strings.Cut(id, ":")
		if ids.messages == nil {
			ids.messages = make(map[string]string)
		}
		if ids.messages[message] == "" {
			ids.messages[message] = strconv.Itoa(len(ids.messages) + 1)
		}
		return ids.messages[message] + ":" + block
	}
	switch p := payload.(type) {
	case agent.ThinkingChunk:
		p.MessageID = messageID(p.MessageID)
		return p
	case agent.MessageChunk:
		p.MessageID = messageID(p.MessageID)
		return p
	case agent.AgentThinking:
		p.MessageID = messageID(p.MessageID)
		return p
	case agent.AgentMessage:
		p.MessageID = messageID(p.MessageID)
		return p
	case agent.InteractionRequestedPayload:
		ids.interaction = p.Interaction
		p.Interaction = "interaction"
		return p
	case agent.InteractionClosedPayload:
		if p.Interaction == ids.interaction {
			p.Interaction = "interaction"
		}
		return p
	default:
		return p
	}
}

func assertPiNativeRaw(t *testing.T, raw string, native *agent.NativeEvent) {
	t.Helper()
	require.NotNil(t, native)
	assert.Equal(t, "pi", native.AgentType)
	// Decode with UseNumber to detect rounding in large native integers.
	decode := func(input string) map[string]any {
		t.Helper()
		d := json.NewDecoder(strings.NewReader(input))
		d.UseNumber()
		var value map[string]any
		require.NoError(t, d.Decode(&value))
		return value
	}
	assert.Equal(t, decode(raw), decode(string(native.Raw)))
}

func TestPiNativeEventBeforeProjectionFailure(t *testing.T) {
	const bad = `{"type":"tool_execution_end","toolCallId":"call-1","toolName":"read","result":{},"durationMs":-1}`
	for _, disable := range []bool{false, true} {
		t.Run(strconv.FormatBool(disable), func(t *testing.T) {
			f := openUsageFixture(t, usagePeerScript{PromptEvents: []json.RawMessage{json.RawMessage(bad)}},
				false, true, agent.OpenOptions{DisableNativeEvents: disable}, nil)
			_, err := f.session.StartOrSteer(f.ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "invalid tool result"}}}})
			require.NoError(t, err)
			if !disable {
				ev, err := f.stream.Next(f.ctx)
				require.NoError(t, err)
				require.Equal(t, agent.NativeEventUnsupported, ev.Payload.(agent.NativeEventPayload).Reason)
				assertPiNativeRaw(t, bad, ev.Native)
			}
			_, err = f.stream.Next(f.ctx)
			var failure *agent.Error
			require.ErrorAs(t, err, &failure)
			assert.Equal(t, agent.ErrorReasonEventInvalid, failure.Reason)
			assert.ErrorIs(t, f.session.Wait(f.ctx), err)
		})
	}
}

func TestPiNativeDeltaContentIndex(t *testing.T) {
	for _, kind := range []string{"text", "thinking"} {
		t.Run(kind, func(t *testing.T) {
			const start = `{"type":"message_start","message":{"role":"assistant","content":[]}}`
			var script usagePeerScript
			script.PromptEvents = append(script.PromptEvents, json.RawMessage(start))
			coordinates := []string{"", `,"contentIndex":null`, `,"contentIndex":0`}
			for i, coordinate := range coordinates {
				raw := fmt.Sprintf(`{"type":"message_update","assistantMessageEvent":{"type":%q,"delta":%q%s}}`, kind+"_delta", strconv.Itoa(i), coordinate)
				script.PromptEvents = append(script.PromptEvents, json.RawMessage(raw))
			}
			for _, disable := range []bool{false, true} {
				t.Run("disabled="+strconv.FormatBool(disable), func(t *testing.T) {
					spans := tracetest.NewSpanRecorder()
					tracer := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
					f := openUsageFixture(t, script, false, true, agent.OpenOptions{DisableNativeEvents: disable}, tracer)
					_, err := f.session.StartOrSteer(f.ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "project delta coordinates"}}}})
					require.NoError(t, err)
					next := func() agent.Event {
						t.Helper()
						ev, err := f.stream.Next(f.ctx)
						require.NoError(t, err)
						require.NoError(t, ev.Validate())
						return ev
					}
					if !disable {
						ev := next()
						require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventConsumed}, ev.Payload)
						assertPiNativeRaw(t, start, ev.Native)
					}
					var ids piNativeTestIDs
					for i, raw := range script.PromptEvents[1:] {
						gap := i < 2
						if gap && !disable {
							ev := next()
							require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventUnsupported}, ev.Payload, "frame %s", raw)
							assertPiNativeRaw(t, string(raw), ev.Native)
						}
						ev := next()
						if gap || disable {
							assert.Nil(t, ev.Native)
						} else {
							assertPiNativeRaw(t, string(raw), ev.Native)
						}
						content := []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: strconv.Itoa(i)}}}
						if kind == "text" {
							assert.Equal(t, agent.MessageChunk{MessageID: "1:0", Content: content}, ids.normalize(ev.Payload))
						} else {
							assert.Equal(t, agent.ThinkingChunk{MessageID: "1:0", Content: content}, ids.normalize(ev.Payload))
						}
						assert.Equal(t, 0, ev.Meta["pi"].(map[string]any)["blockIndex"])
					}
					require.NoError(t, f.session.Close(f.ctx))
					_, err = f.stream.Next(f.ctx)
					require.ErrorIs(t, err, io.EOF)
					var gaps int
					for _, span := range spans.Ended() {
						if span.Name() == "agent.unsupported_native_event" {
							gaps++
							assert.ElementsMatch(t, []attribute.KeyValue{
								attribute.String("provider", "pi"),
								attribute.String("session.id", f.session.ID()),
								attribute.String("native.type", "message_update"),
							}, span.Attributes())
						}
					}
					assert.Equal(t, 2, gaps)
				})
			}
		})
	}
}
