package antigravity

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/antigravitycontrol"
)

func TestSessionObservationExcludesUnsolicitedBootstrapNotification(t *testing.T) {
	for _, name := range []string{"native-client", "business-only", "native-events"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client, peer, ctx := attachPeer(t, ConnectionOptions{})
				bootstrap := peer.raw(`{"jsonrpc":"2.0","method":"auth/status_update","params":{"marker":"bootstrap"}}`)
				synctest.Wait()
				if name != "native-client" {
					ctx = antigravitycontrol.WithSessionObservation(ctx, name == "native-events")
				}
				initialized := async(func() (InitializeResponse, error) { return client.Initialize(ctx, nil) })
				peer.reply(peer.read("initialize"), `{"protocolVersion":1}`)
				require.NoError(t, await(t, ctx, initialized).err)
				update := peer.notify(`{"sessionId":"test-session","update":{"sessionUpdate":"future_event"}}`)
				event, err := client.Receive(ctx)
				require.NoError(t, err)
				if name == "native-client" {
					require.Equal(t, bootstrap, string(event.Raw))
					event, err = client.Receive(ctx)
					require.NoError(t, err)
				}
				require.Equal(t, update, string(event.Raw))
			})
		})
	}
}

func TestInboundLimits(t *testing.T) {
	for _, tc := range []struct {
		name   string
		limits Limits
		write  func(*testPeer)
		err    error
	}{
		{
			name:   "frame without a delimiter",
			limits: Limits{MaxFrameBytes: 128},
			write:  func(p *testPeer) { _, _ = io.WriteString(p.conn, strings.Repeat("x", 200)) },
			err:    ErrFrameTooLarge,
		},
		{
			name:   "unanswered request exceeds pending bytes",
			limits: Limits{MaxFrameBytes: 4096, MaxPendingBytes: 75},
			write: func(p *testPeer) {
				params := samples(p.t, "wire2")["session/request_permission"]
				_, err := fmt.Fprintf(p.conn, "{\"jsonrpc\":\"2.0\",\"id\":41,\"method\":\"session/request_permission\",\"params\":%s}\n", params)
				if err != nil {
					require.ErrorIs(p.t, err, io.ErrClosedPipe)
				}
			},
			err: ErrInboundOverflow,
		},
		{
			name:   "unanswered request counts as pending",
			limits: Limits{MaxPendingFrames: 1},
			write: func(p *testPeer) {
				params := string(samples(p.t, "wire2")["session/request_permission"])
				p.request("41", "session/request_permission", params)
				p.request("42", "session/request_permission", params)
			},
			err: ErrInboundOverflow,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, peer, ctx := attachPeer(t, ConnectionOptions{Limits: tc.limits})
			tc.write(peer)
			await(t, ctx, c.Done())
			require.ErrorIs(t, c.Err(), tc.err)
			for {
				_, err := c.Receive(ctx)
				if err != nil {
					require.ErrorIs(t, err, tc.err)
					break
				}
			}
		})
	}
}

func TestDropUnterminatedFrame(t *testing.T) {
	c, peer, ctx := attachPeer(t, ConnectionOptions{})
	_, err := io.WriteString(peer.conn, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"test-session","update":{"sessionUpdate":"future_event"}}}`)
	require.NoError(t, err)
	require.NoError(t, peer.conn.Close())
	await(t, ctx, c.Done())
	_, err = c.Receive(ctx)
	require.ErrorIs(t, err, ErrProtocol)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
}

func TestAttachedTransportsHaveNoLocalProcess(t *testing.T) {
	attached, _, _ := attachPeer(t, ConnectionOptions{})
	process, ok := attached.LocalProcess()
	require.False(t, ok)
	require.Nil(t, process)

	framed, err := Connect(newGatedFrames(), ConnectionOptions{})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, framed.Close()) })
	process, ok = framed.LocalProcess()
	require.False(t, ok)
	require.Nil(t, process)
}

type gatedFrames struct {
	in, out chan json.RawMessage
	ack     chan struct{}
	closed  chan struct{}
	once    sync.Once
}

func newGatedFrames() *gatedFrames {
	return &gatedFrames{
		in: make(chan json.RawMessage), out: make(chan json.RawMessage), ack: make(chan struct{}), closed: make(chan struct{}),
	}
}

func (f *gatedFrames) ReadFrame(context.Context) (json.RawMessage, error) {
	select {
	case frame := <-f.in:
		return frame, nil
	case <-f.closed:
		return nil, io.EOF
	}
}

func (f *gatedFrames) WriteFrame(_ context.Context, frame json.RawMessage) error {
	select {
	case f.out <- frame:
	case <-f.closed:
		return io.ErrClosedPipe
	}
	select {
	case <-f.ack:
		return nil
	case <-f.closed:
		return io.ErrClosedPipe
	}
}

func (f *gatedFrames) Close() error {
	f.once.Do(func() { close(f.closed) })
	return nil
}

func (f *gatedFrames) reply(t *testing.T, ctx context.Context, frame string) {
	t.Helper()
	select {
	case f.in <- json.RawMessage(frame):
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestPromptWriteConfirmationWithFramedTransport(t *testing.T) {
	for _, disconnect := range []bool{false, true} {
		t.Run(fmt.Sprintf("disconnect=%t", disconnect), func(t *testing.T) {
			frames := newGatedFrames()
			client, err := Connect(frames, ConnectionOptions{})
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, client.Close()) })
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			sent := make(chan struct{})
			prompt := async(func() (PromptResponse, error) {
				return client.Prompt(ctx, testSession, []ContentBlock{{Type: "text", Text: "example"}}, PromptOptions{OnSent: func() { close(sent) }})
			})
			var request testRPC
			require.NoError(t, json.Unmarshal(await(t, ctx, frames.out), &request))
			assert.Equal(t, "session/prompt", request.Method)
			raw := fmt.Sprintf(`{ "jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"} }`, request.ID)
			if disconnect {
				require.NoError(t, frames.Close())
				got := await(t, ctx, prompt)
				require.ErrorIs(t, got.err, ErrDisconnected)
				assert.False(t, got.result.Sent)
				assert.NotContains(t, got.result.Raw, "end_turn")
				return
			}

			frames.reply(t, ctx, raw)
			notice := `{ "jsonrpc":"2.0","method":"session/update","params":{"sessionId":"test-session","update":{"sessionUpdate":"future_event"}} }`
			frames.reply(t, ctx, notice)
			event, err := client.Receive(ctx)
			require.NoError(t, err)
			assert.Equal(t, notice, string(event.Raw))
			select {
			case <-sent:
				t.Fatal("send receipt arrived before WriteFrame returned")
			default:
			}
			close(frames.ack)
			await(t, ctx, sent)
			got := await(t, ctx, prompt)
			require.NoError(t, got.err)
			assert.True(t, got.result.Sent)
			assert.Equal(t, raw, string(got.result.Raw))
		})
	}
}

func TestQueuedCancelSettlesOnClose(t *testing.T) {
	frames := newGatedFrames()
	client, err := Connect(frames, ConnectionOptions{})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, client.Close()) })
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	prompt := async(func() (PromptResponse, error) {
		return client.Prompt(ctx, testSession, []ContentBlock{{Type: "text", Text: "example"}}, PromptOptions{})
	})
	await(t, ctx, frames.out)
	interrupted := async(func() (struct{}, error) { return struct{}{}, client.CancelSession(ctx, testSession) })
	require.NoError(t, client.Close())
	require.ErrorIs(t, await(t, ctx, interrupted).err, ErrClosed)
	require.ErrorIs(t, await(t, ctx, prompt).err, ErrClosed)
}

func TestCancelDuringBlockedWrite(t *testing.T) {
	for _, writing := range []bool{false, true} {
		t.Run(fmt.Sprintf("writing=%t", writing), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				frames := newGatedFrames()
				client, err := Connect(frames, ConnectionOptions{Limits: Limits{MaxPendingFrames: 1}})
				require.NoError(t, err)
				defer client.Close()
				ctx := t.Context()
				if !writing {
					async(func() (PromptResponse, error) {
						return client.Prompt(ctx, testSession, []ContentBlock{{Type: "text", Text: "first"}}, PromptOptions{})
					})
					var prompt testRPC
					require.NoError(t, json.Unmarshal(await(t, ctx, frames.out), &prompt))
					require.Equal(t, "session/prompt", prompt.Method)
				}
				cancelCtx, cancel := context.WithCancel(ctx)
				defer cancel()
				result := async(func() (<-chan error, error) {
					return client.CancelSessionWithCompletion(cancelCtx, testSession)
				})
				if writing {
					var notification testRPC
					require.NoError(t, json.Unmarshal(await(t, ctx, frames.out), &notification))
					require.Equal(t, sessionCancelMethod, notification.Method)
				}
				synctest.Wait()
				cancel()
				synctest.Wait()
				require.Len(t, result, 1, "caller should return before the writer is released")
				got := await(t, ctx, result)
				require.ErrorIs(t, got.err, context.Canceled)
				close(frames.ack)
				if writing {
					require.ErrorIs(t, got.err, ErrCancelOutcomeUnknown)
					require.NoError(t, await(t, ctx, got.result))
					return
				}
				require.NotErrorIs(t, got.err, ErrCancelOutcomeUnknown)
				require.Nil(t, got.result)
				retry := async(func() (struct{}, error) {
					return struct{}{}, client.CancelSession(ctx, "next-session")
				})
				var notification testRPC
				require.NoError(t, json.Unmarshal(await(t, ctx, frames.out), &notification))
				require.Equal(t, sessionCancelMethod, notification.Method)
				assert.JSONEq(t, `{"sessionId":"next-session"}`, string(notification.Params))
				require.NoError(t, await(t, ctx, retry).err)
			})
		})
	}
}

func TestFinalResponseSurvivesPeerEOF(t *testing.T) {
	c, peer, ctx := attachPeer(t, ConnectionOptions{})
	prompt := async(func() (PromptResponse, error) {
		return c.Prompt(ctx, testSession, []ContentBlock{{Type: "text", Text: "example"}}, PromptOptions{})
	})
	req := peer.read("session/prompt")
	rawUpdate := peer.notify(`{"sessionId":"test-session","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"last"}}}`)
	rawResponse := peer.reply(req, `{"stopReason":"end_turn"}`)
	require.NoError(t, peer.conn.Close())
	await(t, ctx, c.Done())
	got := await(t, ctx, prompt)
	require.NoError(t, got.err)
	assert.True(t, got.result.Sent)
	assert.Equal(t, rawResponse, string(got.result.Raw))
	event, err := c.Receive(ctx)
	require.NoError(t, err)
	assert.Equal(t, rawUpdate, string(event.Raw))
	_, err = c.Receive(ctx)
	require.ErrorIs(t, err, ErrDisconnected)
}

func TestOversizedOutboundPromptIsUnsent(t *testing.T) {
	client, _, ctx := attachPeer(t, ConnectionOptions{Limits: Limits{MaxFrameBytes: 128}})
	var sent bool
	response, err := client.Prompt(ctx, testSession, []ContentBlock{{Type: "text", Text: strings.Repeat("x", 128)}}, PromptOptions{
		OnSent: func() { sent = true },
	})
	require.ErrorIs(t, err, ErrFrameTooLarge)
	assert.False(t, response.Sent)
	assert.False(t, sent)
	await(t, ctx, client.Done())
}

func TestCanceledPromptBeforeAdmissionWritesNothing(t *testing.T) {
	client, peer, ctx := attachPeer(t, ConnectionOptions{})
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	response, err := client.Prompt(canceled, testSession, []ContentBlock{{Type: "text", Text: "never sent"}}, PromptOptions{})
	require.ErrorIs(t, err, context.Canceled)
	assert.False(t, response.Sent)

	write := &PromptWrite{}
	require.True(t, write.Withdraw())
	response, err = client.Prompt(ctx, testSession, []ContentBlock{{Type: "text", Text: "withdrawn"}}, PromptOptions{Write: write})
	require.ErrorIs(t, err, ErrPromptWithdrawn)
	assert.False(t, response.Sent)

	pending := async(func() (InitializeResponse, error) { return client.Initialize(ctx, nil) })
	peer.reply(peer.read("initialize"), `{"protocolVersion":1}`)
	require.NoError(t, await(t, ctx, pending).err)
}

func TestPromptCancelsWhileQueuedBehindBlockedWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		frames := newGatedFrames()
		client, err := Connect(frames, ConnectionOptions{})
		require.NoError(t, err)
		defer client.Close()
		ctx := t.Context()

		first := async(func() (InitializeResponse, error) { return client.Initialize(ctx, nil) })
		var initReq testRPC
		require.NoError(t, json.Unmarshal(await(t, ctx, frames.out), &initReq))
		require.Equal(t, "initialize", initReq.Method)

		promptCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		prompt := async(func() (PromptResponse, error) {
			return client.Prompt(promptCtx, testSession, []ContentBlock{{Type: "text", Text: "queued"}}, PromptOptions{})
		})
		synctest.Wait()
		cancel()
		synctest.Wait()
		require.Len(t, prompt, 1, "queued prompt should return before the writer is released")
		got := await(t, ctx, prompt)
		require.ErrorIs(t, got.err, context.Canceled)
		assert.False(t, got.result.Sent)

		close(frames.ack)
		synctest.Wait()
		select {
		case frame := <-frames.out:
			require.Failf(t, "unexpected outbound frame after queued prompt cancellation", "%s", frame)
		default:
		}
		frames.in <- fmt.Appendf(nil, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1}}`, initReq.ID)
		require.NoError(t, await(t, ctx, first).err)
	})
}

func TestUpdatePromptErrorWireOrder(t *testing.T) {
	c, peer, ctx := attachPeer(t, ConnectionOptions{})
	prompt := async(func() (PromptResponse, error) {
		return c.Prompt(ctx, testSession, []ContentBlock{{Type: "text", Text: "start"}}, PromptOptions{ObservationID: "first"})
	})
	req := peer.read("session/prompt")
	before := peer.raw(`{ "jsonrpc":"2.0","method":"session/update","extra":true,"params":{"sessionId":"test-session","update":{"sessionUpdate":"agent_message_chunk","content":{ "type":"text", "text":"a\u0026b" }}} }`)
	failure := peer.raw(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32001,"message":"busy"}}`, req.ID))
	after := peer.notify(`{"sessionId":"test-session","update":{"sessionUpdate":"future_event","future":42}}`)
	got := await(t, ctx, prompt)
	var rpcErr *RPCError
	require.ErrorAs(t, got.err, &rpcErr)
	assert.Equal(t, -32001, rpcErr.Code)
	require.Equal(t, failure, string(got.result.Raw))
	clear(got.result.Raw)
	for i, raw := range []string{before, failure, after} {
		ev, err := c.Receive(ctx)
		require.NoError(t, err)
		assert.Equal(t, raw, string(ev.Raw))
		switch i {
		case 0:
			require.NotNil(t, ev.Update)
			assert.Equal(t, `{ "type":"text", "text":"a\u0026b" }`, string(ev.Update.Content)) //nolint:testifylint // Preserve exact wire escapes and whitespace.
			clear(ev.Update.Content)
			assert.Contains(t, string(ev.Update.Payload), `"text":"a\u0026b"`)
			clear(ev.Update.Payload)
			assert.Equal(t, raw, string(ev.Update.Raw))
		case 1:
			require.NotNil(t, ev.Prompt)
			assert.Equal(t, "first", ev.Prompt.ID)
			require.ErrorAs(t, ev.Prompt.Err, &rpcErr)
			assert.Equal(t, "busy", rpcErr.Message)
		case 2:
			require.NotNil(t, ev.Update)
			assert.Equal(t, "future_event", ev.Update.Kind)
		}
	}
}

func TestLiveBacklogDoesNotConsumeRequestOrResponseBudget(t *testing.T) {
	for _, tc := range []struct {
		name   string
		limits Limits
		extra  string
	}{
		{"frames", Limits{MaxPendingFrames: 1}, ""},
		{"bytes", Limits{MaxPendingFrames: 8, MaxPendingBytes: 1024}, strings.Repeat("x", 400)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, peer, ctx := attachObservingPeer(t, true, tc.limits)
			var want []string
			for index := range 3 {
				params := fmt.Sprintf(`{"sessionId":"test-session","update":{"sessionUpdate":"future_event","sequence":%d,"extra":%q}}`, index, tc.extra)
				want = append(want, peer.notify(params))
			}
			request := fmt.Sprintf(`{"jsonrpc":"2.0","id":41,"method":"session/request_permission","params":%s}`, samples(t, "wire2")["session/request_permission"])
			peer.raw(request)
			want = append(want, request)
			mode := async(func() (Response, error) { return c.SetSessionMode(ctx, testSession, "default") })
			modeCall := peer.read(setSessionModeMethod)
			if tc.limits.MaxPendingFrames == 1 {
				_, err := c.SetSessionMode(ctx, testSession, "default")
				require.ErrorIs(t, err, ErrTooManyCalls)
			}
			modeRaw := peer.reply(modeCall, `{}`)
			require.NoError(t, await(t, ctx, mode).err)
			want = append(want, modeRaw)
			require.NoError(t, c.Err())
			for _, raw := range want {
				event, err := c.Receive(ctx)
				require.NoError(t, err)
				require.Equal(t, raw, string(event.Raw))
				if raw == request {
					require.NotNil(t, event.Permission)
					require.NoError(t, event.Permission.AllowOnce())
					reply := peer.read("")
					require.Equal(t, "41", string(reply.ID))
					require.Nil(t, reply.Error)
					require.NoError(t, event.Permission.WaitSent(ctx))
				}
			}
			last := peer.notify(`{"sessionId":"test-session","update":{"sessionUpdate":"future_event","sequence":4}}`)
			require.NoError(t, peer.conn.Close())
			await(t, ctx, c.Done())
			select {
			case <-c.eventsDrained:
				t.Fatal("disconnect discarded a queued event")
			default:
			}
			event, err := c.Receive(ctx)
			require.NoError(t, err)
			require.Equal(t, last, string(event.Raw))
			_, err = c.Receive(ctx)
			require.ErrorIs(t, err, ErrDisconnected)
			await(t, ctx, c.eventsDrained)
			assert.Empty(t, c.transport.inByToken)
			assert.Empty(t, c.transport.inByID)
			assert.Zero(t, c.transport.requests)
			assert.Zero(t, c.transport.responses)
		})
	}
}

func TestRPCResponseByteBudget(t *testing.T) {
	c, peer, ctx := attachPeer(t, ConnectionOptions{Limits: Limits{MaxFrameBytes: 512, MaxPendingBytes: 75}})
	initialized := async(func() (InitializeResponse, error) { return c.Initialize(ctx, nil) })
	peer.reply(peer.read("initialize"), fmt.Sprintf(`{"protocolVersion":1,"extra":%q}`, strings.Repeat("x", 80)))
	require.ErrorIs(t, await(t, ctx, initialized).err, ErrInboundOverflow)
	await(t, ctx, c.Done())
	require.ErrorIs(t, c.Err(), ErrInboundOverflow)
}

func TestInvalidSessionUpdate(t *testing.T) {
	for name, params := range map[string]string{
		"missing session": `{"update":{"sessionUpdate":"future"}}`,
		"missing kind":    `{"sessionId":"a","update":{}}`,
		"wrong type":      `{"sessionId":"a","update":{"sessionUpdate":"tool_call","title":42}}`,
		"duplicate":       `{"sessionId":"a","update":{"sessionUpdate":"future","sessionUpdate":"other"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			c, peer, ctx := attachPeer(t, ConnectionOptions{})
			peer.notify(params)
			_, err := c.Receive(ctx)
			require.ErrorIs(t, err, ErrProtocol)
			await(t, ctx, c.Done())
		})
	}
}

func TestSessionObservationCancelsQueuedPermission(t *testing.T) {
	const id = `"pending"`
	const cancel = `{ "jsonrpc":"2.0","method":"$/cancel_request","params":{"requestId":"pending","extension":9007199254740993,"extra":null} }`
	params := string(samples(t, "wire2")["session/request_permission"])
	request := fmt.Sprintf(`{ "jsonrpc":"2.0", "id":%s, "method":"session/request_permission", "params": %s }`, id, params)
	for _, tc := range []struct {
		name      string
		native    bool
		bytes     int
		cancel    string
		unmatched bool
	}{
		{"business only", false, len(request) + len(cancel), cancel, false},
		{"native at byte limit", true, len(request) + len(cancel), cancel, false},
		{"native over byte limit", true, len(request) + len(cancel) - 1, cancel, true},
		{"unmatched at frame limit", true, len(request) + len(cancel), strings.Replace(cancel, "pending", "missing", 1), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				limits := Limits{MaxPendingFrames: 1, MaxPendingBytes: tc.bytes}
				c, peer, ctx := attachObservingPeer(t, tc.native, limits)
				peer.raw(request)
				peer.raw(tc.cancel)
				if tc.unmatched {
					peer.raw(cancel)
				}

				// Leave both dispatch and delivery slots occupied until the peer
				// confirms that its original, still-unanswered request was canceled.
				response := peer.read("")
				require.Equal(t, id, string(response.ID))
				require.NotNil(t, response.Error)
				require.Equal(t, -32800, response.Error.Code)

				event, err := c.Receive(ctx)
				require.NoError(t, err)
				require.Equal(t, request, string(event.Raw))
				require.NotNil(t, event.Permission)
				require.ErrorIs(t, event.Permission.AllowOnce(), ErrInteractionResolved)
				require.ErrorIs(t, event.Permission.WaitSent(ctx), ErrInteractionResolved)
				if tc.native {
					if tc.unmatched {
						unmatched, err := c.Receive(ctx)
						require.NoError(t, err)
						require.Equal(t, tc.cancel, string(unmatched.Raw))
					}
					event, err = c.Receive(ctx)
					require.NoError(t, err)
					require.Truef(t, bytes.Equal([]byte(cancel), event.Raw), "unexpected cancel frame %s", event.Raw)
				}
				update := peer.notify(`{"sessionId":"test-session","update":{"sessionUpdate":"future_event"}}`)
				event, err = c.Receive(ctx)
				require.NoError(t, err)
				require.Equal(t, update, string(event.Raw))
			})
		})
	}
}

func TestSessionObservationConfigRepliesWithBacklog(t *testing.T) {
	for _, native := range []bool{false, true} {
		t.Run(fmt.Sprintf("native=%t", native), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, peer, ctx := attachObservingPeer(t, native, Limits{MaxPendingFrames: 1})

				update := peer.notify(`{"sessionId":"test-session","update":{"sessionUpdate":"future_event"}}`)
				mode := async(func() (Response, error) { return c.SetSessionMode(ctx, testSession, "default") })
				modeRaw := peer.reply(peer.read(setSessionModeMethod), `{"extension":{"value":9007199254740993,"null":null}}`)
				modeReply := await(t, ctx, mode)
				require.NoError(t, modeReply.err)
				require.Equal(t, modeRaw, string(modeReply.result.Raw))
				require.NoError(t, c.Err())
				next := peer.notify(`{"sessionId":"test-session","update":{"sessionUpdate":"future_event","sequence":2}}`)
				config := async(func() (ConfigResponse, error) {
					return c.SetSessionConfigOption(ctx, testSession, "model", "sample")
				})
				configRaw := peer.reply(peer.read(setSessionConfigMethod), `{"configOptions":[],"extension":null}`)
				configReply := await(t, ctx, config)
				require.NoError(t, configReply.err)
				require.Equal(t, configRaw, string(configReply.result.Raw))
				require.NoError(t, c.Err())

				last := peer.notify(`{"sessionId":"test-session","update":{"sessionUpdate":"future_event","sequence":3}}`)
				want := []string{update, next, last}
				if native {
					want = []string{update, modeRaw, next, configRaw, last}
				}
				for _, raw := range want {
					event, err := c.Receive(ctx)
					require.NoError(t, err)
					require.Equal(t, raw, string(event.Raw))
				}
				require.NoError(t, c.Close())
				_, err := c.Receive(ctx)
				require.ErrorIs(t, err, ErrClosed)
			})
		})
	}
}

func attachObservingPeer(t *testing.T, native bool, limits Limits) (*Client, *testPeer, context.Context) {
	t.Helper()
	c, peer, ctx := attachPeer(t, ConnectionOptions{Limits: limits})
	ctx = antigravitycontrol.WithSessionObservation(ctx, native)
	initialized := async(func() (InitializeResponse, error) { return c.Initialize(ctx, nil) })
	peer.reply(peer.read("initialize"), `{"protocolVersion":1}`)
	require.NoError(t, await(t, ctx, initialized).err)
	attached := async(func() (SessionResponse, error) { return c.NewSession(ctx, SessionOptions{Cwd: "/example"}) })
	attachRaw := peer.reply(peer.read("session/new"), `{"sessionId":"test-session"}`)
	require.NoError(t, await(t, ctx, attached).err)
	if native {
		event, err := c.Receive(ctx)
		require.NoError(t, err)
		require.Equal(t, attachRaw, string(event.Raw))
	}
	return c, peer, ctx
}
