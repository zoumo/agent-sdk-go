package agentclaude_test

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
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
				{`{"type":"x_extension","session_id":"SID","value":9007199254740993,"extension":null}`, unsupported, nil},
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
							require.Empty(t, event.ItemID)
							require.Nil(t, event.Work)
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
