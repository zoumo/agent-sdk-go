package antigravity_test

import (
	"fmt"
	"io"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

func TestNativeEventsOpenAndResume(t *testing.T) {
	for _, attach := range []string{"session/new", "session/resume"} {
		for _, mode := range []string{"default", "enabled", "disabled"} {
			t.Run(attach+"/"+mode, func(t *testing.T) {
				core, launches, ctx := newProvider(t, false)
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
				p.next(t, ctx, attach)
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
				require.Equal(t, new(agent.StateIdle), checkBusiness(agent.EventSessionStateUpdate, "").Payload.(agent.StateUpdatePayload).State)
				checkIndependent(agent.NativeEventConsumed, done)
				require.JSONEq(t, `{"action":"cancel"}`, string(p.next(t, ctx, "").Result))

				_, err = s.StartOrSteer(ctx, textInput("bad response"))
				require.NoError(t, err)
				prompt = p.next(t, ctx, "session/prompt")
				malformed := fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{}}`, prompt.ID)
				p.raw(t, malformed)
				checkIndependent(agent.NativeEventUnsupported, malformed)
				failed := checkBusiness(agent.EventSessionStateUpdate, "").Payload.(agent.StateUpdatePayload)
				require.Equal(t, new(agent.StateIdle), failed.State)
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
