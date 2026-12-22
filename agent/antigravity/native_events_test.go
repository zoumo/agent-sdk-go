package antigravity_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/zoumo/agent-sdk-go/agent"
	adapter "github.com/zoumo/agent-sdk-go/agent/antigravity"
	native "github.com/zoumo/agent-sdk-go/client/antigravity"
)

func TestNativeEventsOpenAndResume(t *testing.T) {
	for _, attach := range []string{"session/new", "session/resume"} {
		for _, mode := range []string{"default", "enabled", "disabled"} {
			t.Run(attach+"/"+mode, func(t *testing.T) {
				const before = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"synthetic-session","update":{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"before attachment"}}}}`
				const scopedReply = `{"jsonrpc":"2.0","id":"early-session-reply","result":{"sessionId":"synthetic-session"}}`
				core, launches, ctx := newNegotiatingProvider(t, false, adapter.Config{}, nil,
					`{"jsonrpc":"2.0","method":"auth/status_update","params":{"secret":"bootstrap"}}`,
					`{"jsonrpc":"2.0","id":"unknown-before-attachment","result":{"secret":"bootstrap"}}`,
					before,
					`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"foreign","update":{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"other session"}}}}`,
					scopedReply,
				)
				_, err := core.Start(ctx)
				require.NoError(t, err)
				options := agent.OpenOptions{Cwd: t.TempDir()}
				if mode != "default" {
					options.DisableNativeEvents = mode == "disabled"
				}
				var s agent.Session
				if attach == "session/new" {
					s, err = core.Open(ctx, options)
				} else {
					s, err = core.Resume(ctx, agent.ResumeOptions{OpenOptions: options, SessionID: sessionID})
				}
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, s.Close(ctx)) })
				p := nextLaunch(t, ctx, launches).peer
				p.next(t, ctx, "initialize")
				attachment := p.next(t, ctx, attach)
				stream, err := s.Events()
				require.NoError(t, err)

				checkBusiness := func(kind agent.EventType, raw string) agent.Event {
					t.Helper()
					event := nextEvent(t, ctx, stream, kind)
					if raw == "" || options.DisableNativeEvents {
						require.Nil(t, event.Native)
					} else {
						require.NotNil(t, event.Native)
						require.Equal(t, "antigravity", event.Native.AgentType)
						require.Equal(t, raw, string(event.Native.Raw))
					}
					return event
				}
				checkIndependent := func(reason agent.NativeEventReason, raw string) {
					t.Helper()
					if !options.DisableNativeEvents {
						event := nextNativeEvent(t, ctx, stream, reason)
						require.Equal(t, raw, string(event.Native.Raw))
					}
				}

				attached := fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"sessionId":%q,"modes":{"availableModes":[{"id":"default","name":"Default"}]}}}`, attachment.ID, sessionID)
				p.raw(t, attached)
				for _, raw := range []string{before, scopedReply, attached, attached} {
					if !options.DisableNativeEvents {
						event := nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)
						require.JSONEq(t, raw, string(event.Native.Raw))
					}
				}

				receipt, err := s.StartOrSteer(ctx, textInput("questions"))
				require.NoError(t, err)
				prompt := p.next(t, ctx, "session/prompt")

				const chunk = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"synthetic-session","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"hello"},"future":{"large":9007199254740993,"null":null}}}}`
				const foreign = `{"jsonrpc":"2.0","method":"future/notice","params":{"sessionId":"foreign"}}`
				const invalid = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"synthetic-session","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"future"}}}}`
				const unknown = `{"jsonrpc":"2.0","id":"unknown","method":"future/request","params":{"sessionId":"synthetic-session"}}`
				const cancel = `{"jsonrpc":"2.0","method":"$/cancel_request","params":{"requestId":"unmatched"}}`
				const perm = `{"jsonrpc":"2.0","id":"perm","method":"session/request_permission","params":{"sessionId":"synthetic-session","toolCall":{"toolCallId":"read","title":"Read"},"options":[{"optionId":"yes","name":"Allow","kind":"allow_once"}]}}`
				const tool = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"synthetic-session","update":{"sessionUpdate":"tool_call","toolCallId":"read","status":"completed","content":[{"type":"content","content":{"type":"future"}},{"type":"content","content":{"type":"text","text":"read result"}}]}}}`
				const form = `{"jsonrpc":"2.0","id":"form","method":"elicitation/create","params":{"sessionId":"synthetic-session","mode":"form","message":"Name?","requestedSchema":{"type":"object","properties":{}}}}`
				for _, raw := range []string{chunk, foreign, chunk, invalid, unknown, cancel, perm, tool, form} {
					p.raw(t, raw)
				}
				for range 2 {
					checkBusiness(agent.EventAgentMessageChunk, chunk)
				}
				checkIndependent(agent.NativeEventUnsupported, invalid)
				checkIndependent(agent.NativeEventUnsupported, unknown)
				checkIndependent(agent.NativeEventConsumed, cancel)
				permission := checkBusiness(agent.EventInteractionRequested, perm).Payload.(agent.InteractionRequestedPayload)
				checkIndependent(agent.NativeEventUnsupported, tool)
				result := checkBusiness(agent.EventAgentToolResult, "").Payload.(agent.ToolResultPayload)
				require.Len(t, result.Content, 1)
				require.Equal(t, "read result", result.Content[0].Text.Text)
				pending := checkBusiness(agent.EventInteractionRequested, form).Payload.(agent.InteractionRequestedPayload)

				rejected := p.next(t, ctx, "")
				require.JSONEq(t, `"unknown"`, string(rejected.ID))
				require.NotEmpty(t, rejected.Error)
				answer, err := s.Answer(ctx, permission.Interaction, agent.PermissionAnswer{
					Outcome: agent.PermissionSelected, OptionID: "yes",
				})
				require.NoError(t, err)
				require.Equal(t, new(true), answer.Acceptance.Sent)
				require.JSONEq(t, `{"outcome":{"outcome":"selected","optionId":"yes"}}`, string(p.next(t, ctx, "").Result))
				checkBusiness(agent.EventInteractionClosed, "")

				done := fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"totalTokens":2},"future":null}}`, prompt.ID)
				p.raw(t, done)
				p.raw(t, done)
				checkIndependent(agent.NativeEventExpanded, done)
				expired := checkBusiness(agent.EventInteractionClosed, "").Payload.(agent.InteractionClosedPayload)
				require.Equal(t, pending.Interaction, expired.Interaction)
				require.Equal(t, agent.InteractionExpired, expired.Outcome)
				usage := checkBusiness(agent.EventSessionUsageUpdate, "").Payload.(agent.UsageUpdatePayload)
				require.Equal(t, receipt.Submission, usage.Turn.TurnID)
				require.EqualValues(t, 2, usage.Turn.TotalTokens)
				require.Equal(t, agent.StateIdle, checkBusiness(agent.EventSessionStateUpdate, "").Payload.(agent.StateUpdatePayload).State)
				checkIndependent(agent.NativeEventConsumed, done)
				require.JSONEq(t, `{"action":"cancel"}`, string(p.next(t, ctx, "").Result))

				_, err = s.StartOrSteer(ctx, textInput("bad response"))
				require.NoError(t, err)
				prompt = p.next(t, ctx, "session/prompt")
				malformed := fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{}}`, prompt.ID)
				p.raw(t, malformed)
				checkIndependent(agent.NativeEventUnsupported, malformed)
				failed := checkBusiness(agent.EventSessionStateUpdate, "").Payload.(agent.StateUpdatePayload)
				require.Equal(t, agent.StateIdle, failed.State)
				require.NotNil(t, failed.Error)
				require.Equal(t, "Antigravity prompt failed", failed.Error.Message)

				_, err = s.StartOrSteer(ctx, textInput("answer and cancel"))
				require.NoError(t, err)
				prompt = p.next(t, ctx, "session/prompt")
				p.raw(t, form)
				input := checkBusiness(agent.EventInteractionRequested, form).Payload.(agent.InteractionRequestedPayload)
				_, err = s.Answer(ctx, input.Interaction, agent.FormAnswer{Outcome: agent.FormDecline})
				require.NoError(t, err)
				require.JSONEq(t, `{"action":"decline"}`, string(p.next(t, ctx, "").Result))
				checkBusiness(agent.EventInteractionClosed, "")
				interrupt, err := s.Interrupt(ctx, agent.InterruptOptions{})
				require.NoError(t, err)
				require.Equal(t, agent.InterruptAcknowledged, interrupt.Result)
				p.next(t, ctx, "session/cancel")
				stopped := fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"cancelled"}}`, prompt.ID) //nolint:misspell // ACP spelling.
				p.raw(t, stopped)
				state := checkBusiness(agent.EventSessionStateUpdate, stopped).Payload.(agent.StateUpdatePayload)
				require.Equal(t, string(agent.PermissionCancelled), state.StopReason)

				require.NoError(t, s.Close(ctx))
				_, err = stream.Next(ctx)
				require.ErrorIs(t, err, io.EOF)
			})
		}
	}
}

func TestNativeEventsSessionRoutingAndPermissionGap(t *testing.T) {
	for _, attach := range []string{"session/new", "session/resume"} {
		for _, disabled := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/disabled=%t", attach, disabled), func(t *testing.T) {
				recorder := tracetest.NewSpanRecorder()
				traces := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
				previous := otel.GetTracerProvider()
				otel.SetTracerProvider(traces)
				t.Cleanup(func() {
					otel.SetTracerProvider(previous)
					require.NoError(t, traces.Shutdown(context.Background()))
				})

				core, launches, ctx := newProvider(t, false)
				_, err := core.Start(ctx)
				require.NoError(t, err)
				options := agent.OpenOptions{
					Cwd: t.TempDir(), DisableNativeEvents: disabled, PermissionPreset: agent.PermissionPresetManualReview,
				}
				var s agent.Session
				if attach == "session/new" {
					s, err = core.Open(ctx, options)
				} else {
					s, err = core.Resume(ctx, agent.ResumeOptions{OpenOptions: options, SessionID: sessionID})
				}
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, s.Close(context.Background())) })
				p := nextLaunch(t, ctx, launches).peer
				p.next(t, ctx, "initialize")
				attachment := p.next(t, ctx, attach)
				mode := p.next(t, ctx, "session/set_mode")
				stream, err := s.Events()
				require.NoError(t, err)
				if !disabled {
					event := nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)
					var reply frame
					require.NoError(t, json.Unmarshal(event.Native.Raw, &reply))
					assert.JSONEq(t, string(attachment.ID), string(reply.ID))
					event = nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)
					assert.JSONEq(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{}}`, mode.ID), string(event.Native.Raw))
				}

				type observation struct {
					reason agent.NativeEventReason
					raw    string
				}
				checkIndependentBefore := func(stop agent.EventType, want ...observation) agent.Event {
					t.Helper()
					var got []observation
					for {
						event, err := stream.Next(ctx)
						require.NoError(t, err)
						require.NoError(t, event.Validate())
						if event.Type() == stop {
							if disabled {
								want = nil
								assert.Nil(t, event.Native)
							}
							assert.Equal(t, want, got)
							return event
						}
						require.Equal(t, agent.EventSessionNativeEvent, event.Type())
						assert.Equal(t, "antigravity", event.Native.AgentType)
						got = append(got, observation{event.Payload.(agent.NativeEventPayload).Reason, string(event.Native.Raw)})
					}
				}

				const foreignParams = `{"jsonrpc":"2.0","method":"future/notice","params":{"sessionId":"foreign"}}`
				const currentParams = `{"jsonrpc":"2.0","method":"future/notice","params":{"sessionId":"synthetic-session"}}`
				const scalarParams = `{"jsonrpc":"2.0","method":"future/notice","params":42}`
				const foreignResult = `{"jsonrpc":"2.0","id":"foreign","result":{"sessionId":"foreign"}}`
				const currentResult = `{"jsonrpc":"2.0","id":"current","result":{"sessionId":"synthetic-session"}}`
				const scalarResult = `{"jsonrpc":"2.0","id":"unscoped","result":42}`
				const chunk = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"synthetic-session","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"marker"}}}}`
				for _, raw := range []string{foreignParams, foreignResult, currentParams, scalarParams, currentResult, foreignResult, currentResult, scalarResult, chunk} {
					p.raw(t, raw)
				}
				marker := checkIndependentBefore(agent.EventAgentMessageChunk,
					observation{agent.NativeEventUnsupported, currentParams},
					observation{agent.NativeEventUnsupported, scalarParams},
					observation{agent.NativeEventConsumed, currentResult},
					observation{agent.NativeEventConsumed, currentResult},
					observation{agent.NativeEventConsumed, scalarResult},
				)
				assert.Equal(t, "marker", marker.Payload.(agent.MessageChunk).Content[0].Text.Text)
				if !disabled {
					require.NotNil(t, marker.Native)
					assert.Truef(t, bytes.Equal([]byte(chunk), marker.Native.Raw),
						"marker raw frame differs: want %q, got %q", chunk, marker.Native.Raw)
				}

				controller := s.(agent.ConfigController)
				type configOutcome struct {
					receipt agent.ConfigReceipt
					err     error
				}
				for _, response := range []struct {
					body     string
					accepted *bool
					reason   agent.NativeEventReason
				}{
					{`"result":{"sessionId":"synthetic-session","configOptions":[],"future":null}`, new(true), agent.NativeEventConsumed},
					{`"error":{"code":-32602,"message":"unknown model"}`, new(false), agent.NativeEventConsumed},
					{`"result":{"configOptions":42}`, nil, agent.NativeEventUnsupported},
				} {
					outcome := make(chan configOutcome, 1)
					go func() {
						receipt, err := controller.SetConfig(ctx, agent.ConfigChange{ID: agent.ConfigModel, Value: "model"})
						outcome <- configOutcome{receipt, err}
					}()
					request := p.next(t, ctx, "session/set_config_option")
					assert.JSONEq(t, `{"sessionId":"synthetic-session","configId":"model","value":"model"}`, string(request.Params))
					reply := fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,%s}`, request.ID, response.body)
					p.raw(t, reply)
					got := <-outcome
					switch {
					case response.accepted == nil:
						require.ErrorIs(t, got.err, native.ErrProtocol)
					case *response.accepted:
						require.NoError(t, got.err)
					default:
						var rpcErr *native.RPCError
						require.ErrorAs(t, got.err, &rpcErr)
						assert.Equal(t, -32602, rpcErr.Code)
					}
					assert.Equal(t, new(true), got.receipt.Acceptance.Sent)
					assert.Equal(t, response.accepted, got.receipt.Acceptance.NativeAccepted)
					p.raw(t, chunk)
					checkIndependentBefore(agent.EventAgentMessageChunk, observation{response.reason, reply})
					if response.accepted != nil {
						p.raw(t, reply)
						p.raw(t, chunk)
						checkIndependentBefore(agent.EventAgentMessageChunk, observation{agent.NativeEventConsumed, reply})
					}
				}

				_, err = s.StartOrSteer(ctx, textInput("approve once"))
				require.NoError(t, err)
				prompt := p.next(t, ctx, "session/prompt")
				spansBeforePermission := len(recorder.Ended())
				assert.Equal(t, 3, spansBeforePermission, "two unknown notices and one malformed config reply")
				const orphan = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"synthetic-session","update":{"sessionUpdate":"tool_call_update","toolCallId":"unknown","status":"completed"}}}`
				p.raw(t, orphan)
				p.raw(t, chunk)
				before := checkIndependentBefore(agent.EventSessionStateUpdate,
					observation{agent.NativeEventUnsupported, orphan},
					observation{agent.NativeEventExpanded, chunk},
				)
				assert.Equal(t, agent.StateRunning, before.Payload.(agent.StateUpdatePayload).State)
				progress := nextEvent(t, ctx, stream, agent.EventAgentMessageChunk)
				assert.Nil(t, progress.Native)
				spansAfterTool := recorder.Ended()[spansBeforePermission:]
				if assert.Len(t, spansAfterTool, 1, "one gap for an unassociated tool update") {
					assert.Equal(t, "agent.unsupported_native_event", spansAfterTool[0].Name())
					assert.ElementsMatch(t, []attribute.KeyValue{
						attribute.String("provider", "antigravity"), attribute.String("session.id", sessionID),
					}, spansAfterTool[0].Attributes())
				}
				spansBeforePermission = len(recorder.Ended())
				const permission = `{"jsonrpc":"2.0","id":"perm","method":"session/request_permission","params":{"sessionId":"synthetic-session","toolCall":{"toolCallId":"read","title":"Read synthetic marker"},"options":[{"optionId":"once","name":"Allow once","kind":"allow_once"},{"optionId":"always","name":"Always allow","kind":"allow_always"},{"optionId":"never","name":"Always reject","kind":"reject_always"}]}}`
				p.raw(t, permission)
				event := checkIndependentBefore(agent.EventInteractionRequested, observation{agent.NativeEventUnsupported, permission})
				assert.Nil(t, event.Native, "partial mapping must deliver the raw frame only on the preceding event")
				approval := event.Payload.(agent.InteractionRequestedPayload)
				assert.Equal(t, []agent.PermissionOption{{
					OptionID: "once", Name: "Allow once", Kind: agent.PermissionAllow, Scope: agent.PermissionScopeOnce,
				}}, approval.Request.Options)

				var gaps []sdktrace.ReadOnlySpan
				for _, span := range recorder.Ended()[spansBeforePermission:] {
					if span.Name() == "agent.unsupported_native_event" {
						gaps = append(gaps, span)
					}
				}
				if assert.Len(t, gaps, 1, "one gap per permission input") {
					assert.ElementsMatch(t, []attribute.KeyValue{
						attribute.String("provider", "antigravity"), attribute.String("session.id", sessionID),
					}, gaps[0].Attributes(), "gap telemetry must exclude raw payload")
				}

				refused, err := s.Answer(ctx, approval.Interaction, agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "always"})
				var answerErr *agent.Error
				require.ErrorAs(t, err, &answerErr)
				assert.Equal(t, agent.ErrorReasonPermissionOptionNotOffered, answerErr.Reason)
				assert.Equal(t, new(false), refused.Acceptance.Sent)
				answered, err := s.Answer(ctx, approval.Interaction, agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "once"})
				require.NoError(t, err)
				assert.Equal(t, new(true), answered.Acceptance.Sent)
				wireAnswer := p.next(t, ctx, "")
				assert.JSONEq(t, `"perm"`, string(wireAnswer.ID))
				assert.JSONEq(t, `{"outcome":{"outcome":"selected","optionId":"once"}}`, string(wireAnswer.Result))
				assert.Nil(t, nextEvent(t, ctx, stream, agent.EventInteractionClosed).Native)

				foreign := fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"foreign","stopReason":"end_turn"}}`, prompt.ID)
				p.raw(t, foreign)
				terminal := checkIndependentBefore(agent.EventSessionStateUpdate)
				assert.Nil(t, terminal.Native)
				state := terminal.Payload.(agent.StateUpdatePayload)
				assert.Equal(t, agent.StateIdle, state.State)
				assert.Equal(t, "end_turn", state.StopReason)
				assert.Nil(t, state.Error)
				p.raw(t, foreign)
				p.raw(t, chunk)
				checkIndependentBefore(agent.EventAgentMessageChunk)
				require.NoError(t, s.Close(ctx))
				_, err = stream.Next(ctx)
				require.ErrorIs(t, err, io.EOF)
			})
		}
	}
}
