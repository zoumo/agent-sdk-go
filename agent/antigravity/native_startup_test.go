package antigravity_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	adapter "github.com/zoumo/agent-sdk-go/agent/antigravity"
	native "github.com/zoumo/agent-sdk-go/client/antigravity"
)

func TestNativeStartupWithOnePendingFrame(t *testing.T) {
	for _, method := range []string{"session/new", "session/resume"} {
		for _, disabled := range []bool{false, true} {
			for _, preset := range []agent.PermissionPreset{agent.PermissionPresetFullAccess, agent.PermissionPresetManualReview} {
				t.Run(fmt.Sprintf("%s/disabled=%t/%s", method, disabled, preset), func(t *testing.T) {
					core, launches, ctx := newConfiguredProvider(t, false, adapter.Config{
						Limits: native.Limits{MaxPendingFrames: 1},
					})
					_, err := core.Start(ctx)
					require.NoError(t, err)
					opts := agent.OpenOptions{
						Cwd: t.TempDir(), DisableNativeEvents: disabled, PermissionPreset: preset,
						Config: agent.SessionConfig{Model: "test-model", Effort: "medium"},
					}
					type result struct {
						session agent.Session
						err     error
					}
					out := make(chan result, 1)
					go func() {
						var got result
						if method == "session/new" {
							got.session, got.err = core.Open(ctx, opts)
						} else {
							got.session, got.err = core.Resume(ctx, agent.ResumeOptions{OpenOptions: opts, SessionID: sessionID})
						}
						out <- got
					}()
					p := nextLaunch(t, ctx, launches).peer
					p.next(t, ctx, "initialize")
					attached := p.next(t, ctx, method)
					replies := []string{fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"sessionId":%q,"modes":{"availableModes":[{"id":"default","name":"Default"}]}}}`, attached.ID, sessionID)}
					if preset == agent.PermissionPresetManualReview {
						mode := p.next(t, ctx, "session/set_mode")
						assert.JSONEq(t, `{"sessionId":"synthetic-session","modeId":"default"}`, string(mode.Params))
						replies = append(replies, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{}}`, mode.ID))
					}
					for _, option := range []struct{ id, value string }{{"model", "test-model"}, {"thought_level", "medium"}} {
						select {
						case got := <-out:
							require.NoError(t, got.err, "attach ended before %s", option.id)
							t.Fatalf("attach returned before %s", option.id)
						case request, ok := <-p.in:
							if !ok {
								got := <-out
								require.NoError(t, got.err, "connection closed before %s", option.id)
								t.Fatalf("connection closed before %s", option.id)
							}
							require.Equal(t, "session/set_config_option", request.Method)
							want := fmt.Sprintf(`{"sessionId":%q,"configId":%q,"value":%q}`, sessionID, option.id, option.value)
							assert.JSONEq(t, want, string(request.Params))
							reply := fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"configOptions":[],"marker":%q}}`, request.ID, option.value)
							replies = append(replies, reply)
							p.raw(t, reply)
						case <-ctx.Done():
							t.Fatal(ctx.Err())
						}
					}
					got := <-out
					require.NoError(t, got.err)
					s := got.session
					t.Cleanup(func() { require.NoError(t, s.Close(ctx)) })
					require.Equal(t, sessionID, s.ID())
					stream, err := s.Events()
					require.NoError(t, err)
					if !disabled {
						for _, reply := range replies {
							event := nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)
							require.JSONEq(t, reply, string(event.Native.Raw))
						}
					}
					p.update(t, map[string]any{
						"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": "after startup"},
					})
					chunk := nextEvent(t, ctx, stream, agent.EventAgentMessageChunk)
					require.Equal(t, "after startup", chunk.Payload.(agent.MessageChunk).Content[0].Text.Text)
					require.Equal(t, disabled, chunk.Native == nil)
				})
			}
		}
	}
}

func TestNativeStartupFailureReleasesConnection(t *testing.T) {
	for _, tc := range []struct {
		name   string
		limits native.Limits
		cancel bool
		cause  error
	}{
		{"canceled", native.Limits{MaxPendingFrames: 1}, true, context.Canceled},
		{"single oversized frame", native.Limits{MaxFrameBytes: 512}, false, native.ErrFrameTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core, launches, ctx := newConfiguredProvider(t, false, adapter.Config{Limits: tc.limits})
			_, err := core.Start(ctx)
			require.NoError(t, err)
			openCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			opts := agent.OpenOptions{Cwd: t.TempDir(), Config: agent.SessionConfig{Model: "test-model"}}
			out := make(chan error, 1)
			go func() {
				_, err := core.Open(openCtx, opts)
				out <- err
			}()
			p := nextLaunch(t, ctx, launches).peer
			p.next(t, ctx, "initialize")
			p.next(t, ctx, "session/new")
			p.next(t, ctx, "session/set_config_option")

			if tc.cancel {
				cancel()
			} else {
				raw := fmt.Sprintf(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":%q,"update":{"sessionUpdate":"future_extension","value":%q}}}`, sessionID, strings.Repeat("a", 600))
				err := p.write(json.RawMessage(raw))
				if err != nil {
					require.ErrorIs(t, err, io.ErrClosedPipe)
				}
			}
			select {
			case err := <-out:
				require.ErrorIs(t, err, tc.cause)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			select {
			case <-p.done:
				require.NoError(t, core.Stop(ctx))
			case <-ctx.Done():
				t.Fatal("peer remained open after startup failed")
			}
		})
	}
}

func TestNativeStartupAndObservationDrainLiveBacklog(t *testing.T) {
	for _, tc := range []struct {
		name    string
		limits  native.Limits
		padding string
	}{
		{"frames", native.Limits{MaxPendingFrames: 1}, ""},
		{"bytes", native.Limits{MaxPendingFrames: 32, MaxPendingBytes: 512}, strings.Repeat("x", 150)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core, launches, ctx := newConfiguredProvider(t, false, adapter.Config{Limits: tc.limits})
			_, err := core.Start(ctx)
			require.NoError(t, err)
			type result struct {
				session agent.Session
				err     error
			}
			out := make(chan result, 1)
			opts := agent.OpenOptions{Cwd: t.TempDir(), Config: agent.SessionConfig{Model: "test-model"}}
			go func() {
				session, err := core.Open(ctx, opts)
				out <- result{session, err}
			}()
			p := nextLaunch(t, ctx, launches).peer
			p.next(t, ctx, "initialize")
			p.next(t, ctx, "session/new")
			config := p.next(t, ctx, "session/set_config_option")
			var want []string
			send := func(phase string) {
				for index := range 4 {
					text := fmt.Sprintf("%s-%d-%s", phase, index, tc.padding)
					want = append(want, text)
					p.update(t, map[string]any{
						"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": text},
					})
				}
			}
			send("startup")
			p.raw(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"configOptions":[]}}`, config.ID))
			var session agent.Session
			select {
			case got := <-out:
				require.NoError(t, got.err)
				session = got.session
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			t.Cleanup(func() { _ = session.Close(ctx) })
			stream, err := session.Events()
			require.NoError(t, err)
			send("live")
			receipt, err := session.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "responsive"}}}})
			require.NoError(t, err)
			require.Equal(t, agent.InputApplied, receipt.Result)
			prompt := p.next(t, ctx, "session/prompt")
			reply := fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}`, prompt.ID)
			p.raw(t, reply)
			var texts []string
			var ids []string
			foundReply := false
			for !foundReply {
				event, err := stream.Next(ctx)
				require.NoError(t, err)
				require.Equal(t, session.ID(), event.SessionID)
				if event.Native != nil && bytes.Equal(event.Native.Raw, []byte(reply)) {
					foundReply = true
				}
				if chunk, ok := event.Payload.(agent.MessageChunk); ok {
					texts = append(texts, chunk.Content[0].Text.Text)
					require.NotContains(t, ids, event.EventID)
					ids = append(ids, event.EventID)
				}
			}
			require.Equal(t, want, texts)
			require.NoError(t, session.Close(ctx))
			for {
				event, err := stream.Next(ctx)
				if err != nil {
					require.ErrorIs(t, err, io.EOF)
					break
				}
				require.NotEqual(t, agent.EventAgentMessageChunk, event.Type())
			}
			require.NoError(t, session.Wait(ctx))
			require.NoError(t, core.Stop(ctx))
		})
	}
}

func TestNativeUnknownUpdateWithObjectName(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("disabled=%t", disabled), func(t *testing.T) {
			core, launches, ctx := newProvider(t, false)
			_, err := core.Start(ctx)
			require.NoError(t, err)
			s, err := core.Open(ctx, agent.OpenOptions{Cwd: t.TempDir(), DisableNativeEvents: disabled})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, s.Close(ctx)) })
			p := nextLaunch(t, ctx, launches).peer
			stream, err := s.Events()
			require.NoError(t, err)
			if !disabled {
				nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)
			}
			const extension = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"synthetic-session","update":{"sessionUpdate":"future_extension","name":{"label":"extension"},"value":9007199254740993,"unset":null}}}`
			p.raw(t, extension)
			if !disabled {
				event := nextNativeEvent(t, ctx, stream, agent.NativeEventUnsupported)
				require.Truef(t, bytes.Equal([]byte(extension), event.Native.Raw), "unexpected extension frame %s", event.Native.Raw)
			}
			const next = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"synthetic-session","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"next"}}}}`
			p.raw(t, next)
			chunk := nextEvent(t, ctx, stream, agent.EventAgentMessageChunk)
			require.Equal(t, "next", chunk.Payload.(agent.MessageChunk).Content[0].Text.Text)
			require.Equal(t, disabled, chunk.Native == nil)
			p.update(t, map[string]any{"sessionUpdate": "tool_call", "name": map[string]string{"label": "invalid in a known update"}})
			_, err = stream.Next(ctx)
			require.ErrorIs(t, err, native.ErrProtocol)
		})
	}
}

func TestNativeStartupReplyAfterQueuedUpdate(t *testing.T) {
	const update = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"synthetic-session","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"before reply"},"extension":9007199254740993}}}`
	for _, method := range []string{"session/new", "session/resume"} {
		for _, disabled := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/disabled=%t", method, disabled), func(t *testing.T) {
				core, launches, ctx := newNegotiatingProvider(t, false, adapter.Config{
					Limits: native.Limits{MaxPendingFrames: 1},
				}, nil, update)
				_, err := core.Start(ctx)
				require.NoError(t, err)
				opts := agent.OpenOptions{Cwd: t.TempDir(), DisableNativeEvents: disabled}
				var s agent.Session
				if method == "session/new" {
					s, err = core.Open(ctx, opts)
				} else {
					s, err = core.Resume(ctx, agent.ResumeOptions{OpenOptions: opts, SessionID: sessionID})
				}
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, s.Close(ctx)) })
				p := nextLaunch(t, ctx, launches).peer
				p.next(t, ctx, "initialize")
				attached := p.next(t, ctx, method)
				stream, err := s.Events()
				require.NoError(t, err)
				chunk := nextEvent(t, ctx, stream, agent.EventAgentMessageChunk)
				require.Equal(t, "before reply", chunk.Payload.(agent.MessageChunk).Content[0].Text.Text)
				if disabled {
					require.Nil(t, chunk.Native)
				} else {
					require.NotNil(t, chunk.Native)
					require.Truef(t, bytes.Equal([]byte(update), chunk.Native.Raw), "unexpected update frame %s", chunk.Native.Raw)
					reply := fmt.Sprintf(`{"id":%s,"jsonrpc":"2.0","result":{"modes":{"availableModes":[{"id":"default","name":"Default"}]},"sessionId":%q}}`, attached.ID, sessionID)
					require.Equal(t, reply, string(nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed).Native.Raw))
				}
				p.update(t, map[string]any{
					"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": "after reply"},
				})
				chunk = nextEvent(t, ctx, stream, agent.EventAgentMessageChunk)
				require.Equal(t, "after reply", chunk.Payload.(agent.MessageChunk).Content[0].Text.Text)
				require.Equal(t, disabled, chunk.Native == nil)
			})
		}
	}
}
