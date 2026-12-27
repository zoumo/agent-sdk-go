package agentclaude_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/zoumo/agent-sdk-go/agent"
	agentclaude "github.com/zoumo/agent-sdk-go/agent/claude"
	"github.com/zoumo/agent-sdk-go/client/claude"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestClaudeNativeEventsOpenAndResume(t *testing.T) {
	const (
		consumed    = agent.NativeEventConsumed
		unsupported = agent.NativeEventUnsupported
		expanded    = agent.NativeEventExpanded
	)
	for _, mode := range []string{"open", "resume"} {
		t.Run(mode, func(t *testing.T) {
			cwd, configDir := t.TempDir(), newResumeConfigDir(t)
			id := claudeResumePeerSessionID
			writeResumeTranscript(t, configDir, resumeProjectKey(t, cwd), id, cwd)
			type frame struct {
				raw      string
				reason   agent.NativeEventReason
				business []agent.EventType
			}
			init := `{"type":"system","subtype":"init","cwd":` + jsonString(t, cwd) + `,"session_id":"SID","claude_code_version":"2.1.293"`
			cases := []frame{
				{init + `,"slash_commands":["review"]}`, "", []agent.EventType{agent.EventSessionCommandsUpdate}},
				{init + `}`, consumed, nil},
				{`{"type":"stream_event","session_id":"SID","event":{"type":"message_start","message":{"id":"response"}}}`, consumed, nil},
				{`{"type":"stream_event","session_id":"SID","event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}}`, consumed, nil},
				{`{"type":"stream_event","session_id":"SID","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"preview"}}}`, "", []agent.EventType{agent.EventAgentMessageChunk}},
				{`{"type":"stream_event","session_id":"SID","event":{"type":"content_block_stop","index":0}}`, consumed, nil},
				{`{"type":"stream_event","session_id":"SID","event":{"type":"content_block_stop","index":-1}}`, unsupported, nil},
				{`{"type":"stream_event","session_id":"SID","event":{"type":"message_delta","delta":{"stop_reason":"tool_use"}}}`, consumed, nil},
				{`{"type":"stream_event","session_id":"SID","event":{"type":"message_stop"}}`, consumed, nil},
				{`{"type":"assistant","session_id":"SID","message":{"id":"response","content":[{"type":"tool_use","id":"tool-1","name":"Read","input":{}},{"type":"tool_use","id":"tool-2","name":"Read","input":{}}]}}`, expanded, []agent.EventType{agent.EventAgentToolCall, agent.EventAgentToolCall}},
				{`{"type":"x_extension","session_id":"SID","timestamp":"9999-12-31T23:59:59-01:00","value":9007199254740993,"extension":null}`, unsupported, nil},
				{`{"type":"x_extension","session_id":"SID","timestamp":"0000-01-01T00:00:00+01:00"}`, unsupported, nil},
				{`{"type":"assistant","session_id":"SID","message":{"id":"response","content":[{"type":"text","text":"answer","apiBlockIndex":0},{"type":"x_content"},{"type":"thinking","thinking":"thought","apiBlockIndex":1},{"type":"x_extra"}]}}`, unsupported, []agent.EventType{agent.EventAgentMessage, agent.EventAgentThinking}},
				{`{"type":"assistant","session_id":"SID","message":{"id":"response","content":[{"type":"text","text":"answer","apiBlockIndex":0}]}}`, consumed, nil},
				{`{"type":"assistant","session_id":"SID","message":{"id":"response","content":[{"type":"text","text":"answer","apiBlockIndex":0}]}}`, consumed, nil},
				{`{"type":"user","session_id":"SID","isReplay":true,"uuid":"replayed","message":{"role":"user","content":"already delivered"}}`, consumed, nil},
				{`{"type":"user","session_id":"SID","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tool-1","content":"one"},{"type":"tool_result","tool_use_id":"tool-2","content":"two"}]}}`, expanded, []agent.EventType{agent.EventAgentToolResult, agent.EventAgentToolResult}},
				{`{"type":"control_response","response":{"subtype":"success","request_id":"late-response","response":{"private":null}}}`, consumed, nil},
				{`{"type":"keep_alive","session_id":"SID"}`, consumed, nil},
				{`{"type":"stream_event","session_id":"SID","event":{"type":"content_block_delta","index":-1,"delta":{"type":"text_delta","text":"invalid"}}}`, unsupported, []agent.EventType{agent.EventSessionError}},
				{`{"type":"assistant","session_id":"SID","message":{"id":"child","content":[{"type":"text","text":"child","apiBlockIndex":0}]},"parent_tool_use_id":"child-tool"}`, "", []agent.EventType{agent.EventAgentMessage}},
				{`{"type":"result","session_id":"SID","subtype":"error_max_turns","is_error":true,"errors":["turn limit"],"total_cost_usd":0.5,"modelUsage":{"test":{"inputTokens":5,"outputTokens":4,"cacheReadInputTokens":0,"cacheCreationInputTokens":0}}}`, expanded, []agent.EventType{agent.EventSessionUsageUpdate, agent.EventSessionError}},
			}
			// An unrelated frame sits between visible frames on the same wire.
			frames := []string{`{"type":"foreign_extension","session_id":"other","secret":true}`}
			for i := range cases {
				cases[i].raw = strings.ReplaceAll(cases[i].raw, `"SID"`, jsonString(t, id))
				frames = append(frames, cases[i].raw)
			}
			const keepAlive = `{"type":"keep_alive","during":"claim"}`
			var defaultBusiness []agent.Event
			for _, option := range []string{"default", "false", "true"} {
				t.Run(option, func(t *testing.T) {
					ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
					defer cancel()
					options := agent.OpenOptions{Cwd: cwd}
					switch option {
					case "false":
						options.DisableNativeEvents = false
					case "true":
						options.DisableNativeEvents = true
					}
					scenario := claudeResumePeerScenario{CWD: cwd, Frames: frames}
					if mode == "resume" {
						scenario.Frames, scenario.AfterStatus = frames[:3], frames[3:]
					} else {
						scenario.BeforeClaimReply = []string{keepAlive}
					}
					peer := newClaudeResumePeer(t, scenario)
					core := newResumeProvider(t, peer.CLIPath, peer.Env, configDir, time.Second)
					var session agent.Session
					var err error
					if mode == "resume" {
						session, err = core.Resume(ctx, agent.ResumeOptions{SessionID: id, OpenOptions: options})
					} else {
						session, err = core.Open(ctx, options)
					}
					require.NoError(t, err)
					closeSessionOnCleanup(t, session)
					stream, err := session.Events()
					require.NoError(t, err)
					// Run the reader through a final business sentinel before closing.
					requireStartupForwardingGap(t, ctx, stream)
					expected := cases
					if !options.DisableNativeEvents {
						startup := []frame{
							{`{"type":"control_response","response":{"subtype":"success","request_id":"go_1","response":{"current_permission_mode":"bypassPermissions"}}}`, consumed, nil},
						}
						settings := frame{`{"type":"control_response","response":{"subtype":"success","request_id":"go_2","response":{"effective":{"sandbox":{"enabled":false}}}}}`, consumed, nil}
						var body string
						requestID := "go_2"
						if mode == "open" {
							startup = append(startup, frame{keepAlive, consumed, nil})
							body = `{"status":"ok","cwd":` + jsonString(t, cwd) + `,"session_id":` + jsonString(t, id) + `}`
						} else {
							startup = append(startup, settings)
							startup = append(startup, cases[:2]...)
							requestID = "go_3"
							expected = cases[2:]
							body = resumeStatusBody(id, cwd)
						}
						startup = append(startup, frame{`{"type":"control_response","response":{"subtype":"success","request_id":` + jsonString(t, requestID) + `,"response":` + body + `}}`, consumed, nil})
						if mode == "open" {
							settings.raw = strings.Replace(settings.raw, "go_2", "go_3", 1)
							startup = append(startup, settings)
						}
						expected = append(startup, expected...)
					}
					var business []agent.Event
					for _, want := range expected {
						if !options.DisableNativeEvents && want.reason != "" {
							event := nextRawEvent(t, ctx, stream)
							require.Equal(t, agent.NativeEventPayload{Reason: want.reason}, event.Payload, want.raw)
							assertClaudeNative(t, event, want.raw)
							wire, err := json.Marshal(event)
							require.NoError(t, err, want.raw)
							var decoded agent.Event
							require.NoError(t, json.Unmarshal(wire, &decoded))
							assertClaudeNative(t, decoded, want.raw)
							if strings.Contains(want.raw, `"type":"x_extension"`) {
								var native struct {
									Timestamp time.Time `json:"timestamp"`
								}
								require.NoError(t, json.Unmarshal(decoded.Native.Raw, &native))
								require.True(t, native.Timestamp.Equal(decoded.Time))
							}
							require.Empty(t, event.ItemID)
							require.Nil(t, event.Replay)
						}
						for _, kind := range want.business {
							event := nextRawEvent(t, ctx, stream)
							require.Equalf(t, kind, event.Type(), "expected frame %s, got %s", want.raw, eventNativeJSON(event))
							if !options.DisableNativeEvents && want.reason == "" {
								assertClaudeNative(t, event, want.raw)
							} else {
								require.Nil(t, event.Native, want.raw)
							}
							event.EventID, event.Time, event.Native = "", time.Time{}, nil
							if kind == agent.EventAgentMessageChunk {
								chunk := event.Payload.(agent.MessageChunk)
								require.NotEmpty(t, event.ItemID)
								require.NotEqual(t, chunk.MessageID, event.ItemID)
								event.ItemID = "generated-chunk"
							}
							business = append(business, event)
						}
					}
					require.NoError(t, session.Close(ctx))
					_, err = stream.Next(ctx)
					require.ErrorIs(t, err, io.EOF)
					if option == "default" {
						defaultBusiness = business
					} else {
						assert.Equal(t, defaultBusiness, business)
					}
				})
			}
		})
	}
}

func TestClaudeNativeUnmappedDiagnostics(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("disabled=%t", disabled), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			cwd := t.TempDir()
			id := claudeResumePeerSessionID
			extension := fmt.Sprintf(`{"type":"x_extension","session_id":%q,"token":"PRIVATE_EXTENSION"}`, id)
			peer := newClaudeResumePeer(t, claudeResumePeerScenario{CWD: cwd, Frames: []string{
				extension,
				`{"type":"x_foreign","session_id":"other","token":"PRIVATE_FOREIGN"}`,
				`{"type":"system","subtype":"init","session_id":"__SESSION_ID__","cwd":"__CWD__","claude_code_version":"2.1.341","slash_commands":["review"]}`,
			}})
			spans := tracetest.NewSpanRecorder()
			core := agentclaude.New(agentclaude.Config{
				Launch:                 &agentclaude.LaunchOptions{Executable: peer.CLIPath, Env: processenv.Complete(peer.Env)},
				TracerProvider:         sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)),
				DisableContextSampling: true,
			})
			t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })
			_, err := core.Start(ctx)
			require.NoError(t, err)
			session, err := core.Open(ctx, agent.OpenOptions{Cwd: cwd, DisableNativeEvents: disabled})
			require.NoError(t, err)
			closeSessionOnCleanup(t, session)
			stream, err := session.Events()
			require.NoError(t, err)
			requireStartupForwardingGap(t, ctx, stream)
			if !disabled {
				assertClaudeNative(t, nextNativeReason(t, ctx, stream, agent.NativeEventUnsupported), extension)
			}
			commands := nextRawEvent(t, ctx, stream)
			require.Equal(t, agent.EventSessionCommandsUpdate, commands.Type())
			require.Equal(t, disabled, commands.Native == nil)
			var gaps []sdktrace.ReadOnlySpan
			for _, span := range spans.Ended() {
				if span.Name() == "agent.unsupported_native_event" {
					gaps = append(gaps, span)
				}
			}
			require.Len(t, gaps, 1)
			assert.ElementsMatch(t, []attribute.KeyValue{
				attribute.String("provider", "claude"),
				attribute.String("session.id", id),
				attribute.String("native.type", "x_extension"),
			}, gaps[0].Attributes())
			assert.Empty(t, gaps[0].Events())
		})
	}
}

func TestClaudeNativeResumeStartupCapacity(t *testing.T) {
	for _, count := range []int{128, 129, 1025} {
		t.Run(strconv.Itoa(count), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cwd, config := t.TempDir(), newResumeConfigDir(t)
			id := claudeResumePeerSessionID
			writeResumeTranscript(t, config, resumeProjectKey(t, cwd), id, cwd)
			const foreign = `{"type":"keep_alive","session_id":"foreign","secret":true}`
			command := fmt.Sprintf(`{"type":"system","subtype":"init","session_id":%q,"cwd":%q,"claude_code_version":"2.1.341","slash_commands":["review"]}`, id, cwd)
			var frames, current []string
			commandIndex := 0
			if count > 129 {
				commandIndex = 129
			}
			for i := range count {
				if i == commandIndex {
					frames = append(frames, foreign, command)
					current = append(current, command)
				}
				kind := "keep_alive"
				if count > 1024 && i%2 == 0 {
					kind = "x_extension"
				}
				raw := fmt.Sprintf(`{"type":%q,"sequence":%d}`, kind, i)
				frames = append(frames, raw)
				current = append(current, raw)
			}
			after := fmt.Sprintf(`{"type":"system","subtype":"commands_changed","session_id":%q,"commands":[{"name":"final","description":"after status"}]}`, id)
			var defaultCommands []agent.Payload
			for _, disabled := range []bool{false, true} {
				t.Run(fmt.Sprintf("disabled=%t", disabled), func(t *testing.T) {
					peer := newClaudeResumePeer(t, claudeResumePeerScenario{CWD: cwd, Frames: frames, AfterStatus: []string{after}})
					core := newResumeProvider(t, peer.CLIPath, peer.Env, config, 3*time.Second)
					session, err := core.Resume(ctx, agent.ResumeOptions{SessionID: id, OpenOptions: agent.OpenOptions{Cwd: cwd, DisableNativeEvents: disabled}})
					require.NoError(t, err)
					closeSessionOnCleanup(t, session)
					stream, err := session.Events()
					require.NoError(t, err)
					requireStartupForwardingGap(t, ctx, stream)
					if !disabled {
						for _, raw := range []string{
							`{"type":"control_response","response":{"subtype":"success","request_id":"go_1","response":{"current_permission_mode":"bypassPermissions"}}}`,
							`{"type":"control_response","response":{"subtype":"success","request_id":"go_2","response":{"effective":{"sandbox":{"enabled":false}}}}}`,
						} {
							event := nextRawEvent(t, ctx, stream)
							require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventConsumed}, event.Payload)
							assertClaudeNative(t, event, raw)
						}
					}
					var business []agent.Payload
					for _, raw := range current {
						if raw == command {
							event := nextRawEvent(t, ctx, stream)
							require.Equal(t, agent.EventSessionCommandsUpdate, event.Type())
							require.Equal(t, disabled, event.Native == nil)
							if !disabled {
								assertClaudeNative(t, event, raw)
							}
							business = append(business, event.Payload)
						} else if !disabled {
							event := nextRawEvent(t, ctx, stream)
							reason := agent.NativeEventConsumed
							if strings.Contains(raw, `"x_extension"`) {
								reason = agent.NativeEventUnsupported
							}
							require.Equal(t, agent.NativeEventPayload{Reason: reason}, event.Payload)
							assertClaudeNative(t, event, raw)
						}
					}
					if !disabled {
						event := nextRawEvent(t, ctx, stream)
						require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventConsumed}, event.Payload)
						assertClaudeNative(t, event, `{"type":"control_response","response":{"subtype":"success","request_id":"go_3","response":`+resumeStatusBody(id, cwd)+`}}`)
					}
					event := nextRawEvent(t, ctx, stream)
					require.Equal(t, agent.EventSessionCommandsUpdate, event.Type())
					if disabled {
						require.Nil(t, event.Native)
					} else {
						assertClaudeNative(t, event, after)
					}
					business = append(business, event.Payload)
					require.NoError(t, session.Close(ctx))
					_, err = stream.Next(ctx)
					require.ErrorIs(t, err, io.EOF)
					if disabled {
						if defaultCommands != nil {
							assert.Equal(t, defaultCommands, business)
						}
					} else {
						defaultCommands = business
					}
				})
			}
		})
	}
}

func TestClaudeNativeResumeStartupFailure(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("disabled=%t", disabled), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cwd, config := t.TempDir(), newResumeConfigDir(t)
			id := claudeResumePeerSessionID
			writeResumeTranscript(t, config, resumeProjectKey(t, cwd), id, cwd)
			frames := slices.Repeat([]string{`{"type":"keep_alive","session_id":"__SESSION_ID__"}`}, 1025)
			frames = append(frames, `{"type":"system","subtype":"init","session_id":"__SESSION_ID__","cwd":"__CWD__","claude_code_version":"2.1.341","slash_commands":["private"]}`)
			peer := newClaudeResumePeer(t, claudeResumePeerScenario{CWD: cwd, Frames: frames, StatusResponse: `{}`})
			core := newResumeProvider(t, peer.CLIPath, peer.Env, config, 3*time.Second)
			session, err := core.Resume(ctx, agent.ResumeOptions{SessionID: id, OpenOptions: agent.OpenOptions{Cwd: cwd, DisableNativeEvents: disabled}})
			require.Nil(t, session)
			var detail *agent.Error
			require.ErrorAs(t, err, &detail)
			require.Equal(t, agentclaude.ErrorReasonResumeIdentityMismatch, detail.Reason)
			var failure *agent.OpenFailure
			require.ErrorAs(t, err, &failure)
			require.True(t, failure.Released)
		})
	}
}

func TestClaudeSessionBacklogAfterAttribution(t *testing.T) {
	for _, mode := range []string{"open", "replay"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
			defer cancel()
			cwd, config := t.TempDir(), newResumeConfigDir(t)
			id := claudeResumePeerSessionID
			source := strings.NewReplacer("SID", id, `"CWD"`, jsonString(t, cwd)).Replace(retainedRoot) + "\n"
			writeResumeSource(t, config, resumeProjectKey(t, cwd), id, source)
			var want []string
			textByID := make(map[string]string)
			largeByID := make(map[string]string)
			message := func(msgID, text string) string {
				want = append(want, msgID)
				textByID[msgID] = text
				return fmt.Sprintf(`{"type":"assistant","session_id":%q,"message":{"id":%q,"content":[{"type":"text","apiBlockIndex":0,"text":%q}]}}`, id, msgID, text)
			}
			scenario := claudeResumePeerScenario{CWD: cwd, FramePadding: 1 << 20}
			if mode == "open" {
				scenario.BeforeClaimReply = []string{message("claim-1", "first"), message("claim-2", "second")}
			}
			for index := range 130 {
				scenario.Frames = append(scenario.Frames, message(fmt.Sprintf("count-%d", index), "small"))
			}
			largeFrames := make([]string, 0, 10)
			for index := range 9 {
				msgID := fmt.Sprintf("bytes-%d", index)
				frame := strings.TrimSuffix(message(msgID, msgID), "}") + `,"padding":"__FRAME_PADDING__"}`
				largeByID[msgID] = frame
				largeFrames = append(largeFrames, frame)
			}
			largeFrames = append(largeFrames, `{"type":"system","subtype":"session_state_changed","session_id":"__SESSION_ID__","state":"running"}`)
			if mode == "replay" {
				scenario.AfterStatus = largeFrames
			} else {
				scenario.Frames = append(scenario.Frames, largeFrames...)
			}
			peer := newClaudeResumePeer(t, scenario)
			core := newResumeProvider(t, peer.CLIPath, peer.Env, config, time.Minute)
			opts := agent.OpenOptions{Cwd: cwd}
			var session agent.Session
			var err error
			if mode == "replay" {
				session, err = core.ResumeWithReplay(ctx, agent.ResumeOptions{SessionID: id, OpenOptions: opts})
			} else {
				session, err = core.Open(ctx, opts)
			}
			require.NoError(t, err)
			closeSessionOnCleanup(t, session)
			require.Eventually(t, func() bool { return session.Status().State == agent.StateRunning }, time.Minute, 10*time.Millisecond)
			stream, err := session.Events()
			require.NoError(t, err)
			if mode == "replay" {
				retained := nextRawEvent(t, ctx, stream)
				require.Equal(t, agent.EventUserMessage, retained.Type())
				require.NotNil(t, retained.Replay)
				require.Equal(t, "root", retained.Replay.NativeRecordID)
				require.Equal(t, agent.EventReplayCompleted, nextRawEvent(t, ctx, stream).Type())
			}
			var messages []string
			ids := make(map[string]bool)
			padding := strings.Repeat("x", scenario.FramePadding)
			for {
				event := nextRawEvent(t, ctx, stream)
				require.Equal(t, id, event.SessionID)
				if event.Type() == agent.EventSessionStateUpdate {
					require.Equal(t, agent.StateRunning, event.Payload.(agent.StateUpdatePayload).State)
					break
				}
				if msg, ok := event.Payload.(agent.AgentMessage); ok {
					require.False(t, ids[event.EventID])
					ids[event.EventID] = true
					msgID, ok := strings.CutSuffix(msg.MessageID, ":0")
					require.True(t, ok, "unexpected message identity %s", msg.MessageID)
					messages = append(messages, msgID)
					if msg.Content[0].Text.Text != textByID[msgID] {
						t.Fatalf("text for %s changed", msgID)
					}
					if frame, large := largeByID[msgID]; large {
						require.NotNil(t, event.Native)
						if string(event.Native.Raw) != strings.Replace(frame, "__FRAME_PADDING__", padding, 1) {
							t.Fatalf("raw frame for %s changed", msgID)
						}
					}
				}
			}
			require.Equal(t, want, messages)
			require.NoError(t, session.Close(ctx))
			for {
				event, err := stream.Next(ctx)
				if err != nil {
					require.ErrorIs(t, err, io.EOF)
					break
				}
				require.NotEqual(t, agent.EventAgentMessage, event.Type(), "unexpected message after the sentinel")
			}
			require.NoError(t, session.Wait(ctx))
		})
	}
}

func TestClaudeNativeResumeStartupCancellation(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("disabled=%t", disabled), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				cwd, config := t.TempDir(), newResumeConfigDir(t)
				id := claudeResumePeerSessionID
				writeResumeTranscript(t, config, resumeProjectKey(t, cwd), id, cwd)
				version := newClaudeResumePeer(t, claudeResumePeerScenario{CWD: cwd})
				peer := newDynamicToolsPeer(t, ctx)
				core := agentclaude.NewWithStream(agentclaude.Config{
					Launch: &agentclaude.LaunchOptions{Executable: version.CLIPath, Env: processenv.Complete(withClaudeConfigDir(version.Env, config))},
				}, func(context.Context, claude.SessionOptions) (agentclaude.TestStreamOpen, error) {
					return agentclaude.TestStreamOpen{Transport: peer.transport}, nil
				})
				_, err := core.Start(ctx)
				require.NoError(t, err)
				t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })
				resumeCtx, cancelResume := context.WithCancel(ctx)
				defer cancelResume()
				outcome := attachDynamicTools(resumeCtx, core, "resume", agent.OpenOptions{Cwd: cwd, DisableNativeEvents: disabled})
				peer.reply(peer.expectControl("initialize").RequestID, `{"current_permission_mode":"bypassPermissions"}`)
				peer.confirmPermissions()
				peer.expectControl("get_status")
				for range 257 {
					peer.send(`{"type":"keep_alive"}`)
				}
				// Reading get_status can precede the return from Write. Let the
				// probe finish writing and block on the reply we withhold.
				synctest.Wait()
				require.NoError(t, resumeCtx.Err())
				require.Empty(t, outcome)
				cancelResume()
				select {
				case result := <-outcome:
					require.Nil(t, result.session)
					var detail *agent.Error
					require.ErrorAs(t, result.err, &detail)
					require.Equal(t, agentclaude.ErrorReasonResumeIdentityTimeout, detail.Reason)
					require.Equal(t, agent.ErrorUnavailable, detail.Code)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				require.NoError(t, core.Stop(ctx))
			})
		})
	}
}

func assertClaudeNative(t *testing.T, event agent.Event, raw string) {
	t.Helper()
	require.NotNil(t, event.Native)
	require.Equal(t, "claude", event.Native.AgentType)
	// The synthetic peer emits these exact bytes. This also checks large numbers
	// and explicit null without decoding them through float64.
	require.Equal(t, raw, string(event.Native.Raw))
}

func eventNativeJSON(event agent.Event) string {
	if event.Native == nil {
		return ""
	}
	return string(event.Native.Raw)
}
