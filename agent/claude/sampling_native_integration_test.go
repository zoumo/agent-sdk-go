package agentclaude_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/zoumo/agent-sdk-go/agent"
	agentclaude "github.com/zoumo/agent-sdk-go/agent/claude"
)

func TestClaudeModelReplyAndCancellation(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		for _, order := range []string{"reply-first", "caller-canceled-first", "cancel-before-read"} {
			t.Run(fmt.Sprintf("disableNative=%t/%s", disabled, order), func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				changeCtx, cancelChange := context.WithCancel(ctx)
				defer cancelChange()
				gate := &modelWaitGate{
					Context: changeCtx,
					written: make(chan struct{}),
					waiting: make(chan struct{}),
					release: make(chan struct{}),
					pauseAt: 2,
				}
				if order == "cancel-before-read" {
					gate.pauseAt = 1
				}
				release := sync.OnceFunc(func() { close(gate.release) })
				defer release()
				peer := newDynamicToolsPeer(t, ctx)
				peer.transport.Writer = modelGateWriter{WriteCloser: peer.transport.Writer, written: gate.written}
				session, stream := openContextSession(t, ctx, peer, disabled, agentclaude.Config{})
				initial := expectContextSummary(t, peer)
				drainContextStartup(t, ctx, stream, disabled)
				peer.reply(initial.RequestID, `{"totalTokens":12}`)
				usage := nextRawEvent(t, ctx, stream)
				require.Equal(t, new(int64(12)), usage.Payload.(agent.UsageUpdatePayload).Context.UsedTokens)

				type result struct {
					receipt agent.ConfigReceipt
					err     error
				}
				done := make(chan result, 1)
				go func() {
					receipt, err := session.(agent.ConfigController).SetConfig(gate, agent.ConfigChange{ID: agent.ConfigModel, Value: "racing-model"})
					done <- result{receipt: receipt, err: err}
				}()
				awaitResult := func() result {
					t.Helper()
					select {
					case got := <-done:
						return got
					case <-ctx.Done():
						t.Fatal("SetConfig did not settle")
						return result{}
					}
				}
				change := peer.expectControl("set_model")
				select {
				case <-gate.waiting:
				case <-ctx.Done():
					t.Fatal("SetConfig did not reach the response wait")
				}
				raw := fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{}}}`, change.RequestID)
				if order != "reply-first" {
					cancelChange()
				}
				if order == "caller-canceled-first" {
					release()
					got := awaitResult()
					require.ErrorIs(t, got.err, context.Canceled)
					require.Equal(t, agent.Acceptance{Sent: new(true)}, got.receipt.Acceptance)
				}
				peer.send("%s", raw)
				contextCommandMarker(t, peer, session)
				if order != "caller-canceled-first" {
					usage := nextRawEvent(t, ctx, stream)
					require.IsType(t, agent.UsageUpdatePayload{}, usage.Payload)
					require.Equal(t, agent.ContextUsageUnknown, usage.Payload.(agent.UsageUpdatePayload).Context.State)
					if disabled {
						require.Nil(t, usage.Native)
					} else {
						assertClaudeNative(t, usage, raw)
					}
				} else if !disabled {
					late := nextRawEvent(t, ctx, stream)
					require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventConsumed}, late.Payload)
					assertClaudeNative(t, late, raw)
				}
				require.Equal(t, agent.EventSessionCommandsUpdate, nextRawEvent(t, ctx, stream).Type())
				if order != "caller-canceled-first" {
					cancelChange()
					release()
					got := awaitResult()
					require.NoError(t, got.err)
					require.Equal(t, agent.Acceptance{Sent: new(true), NativeAccepted: new(true)}, got.receipt.Acceptance)
					peer.reply(expectContextSummary(t, peer).RequestID, `{"totalTokens":8}`)
					usage := nextRawEvent(t, ctx, stream)
					require.Equal(t, new(int64(8)), usage.Payload.(agent.UsageUpdatePayload).Context.UsedTokens)
				}
			})
		}
	}
}

// After the write, context.AfterFunc first consults Done to unregister the
// write hook. The caller consults it again when entering the response select.
type modelWaitGate struct {
	context.Context
	written, waiting, release chan struct{}
	calls                     atomic.Int32
	pauseAt                   int32
}

func (c *modelWaitGate) Done() <-chan struct{} {
	select {
	case <-c.written:
		if c.calls.Add(1) == c.pauseAt {
			close(c.waiting)
			<-c.release
		}
	default:
	}
	return c.Context.Done()
}

type modelGateWriter struct {
	io.WriteCloser
	written chan struct{}
}

func (w modelGateWriter) Write(frame []byte) (int, error) {
	n, err := w.WriteCloser.Write(frame)
	if err == nil && bytes.Contains(frame, []byte(`"model":"racing-model"`)) {
		close(w.written)
	}
	return n, err
}

func TestClaudeMalformedContextResponse(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("disableNative=%t", disabled), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			spans := tracetest.NewSpanRecorder()
			peer, session, stream := openConfiguredContextPeer(t, ctx, disabled, agentclaude.Config{
				TracerProvider: sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)),
			})
			sample := expectContextSummary(t, peer)
			drainContextStartup(t, ctx, stream, disabled)
			raw := fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"totalTokens":"PRIVATE_SAMPLE"}}}`, sample.RequestID)
			peer.send("%s", raw)
			peer.send("%s", raw) // The same reply is no longer correlated to a sample.
			contextCommandMarker(t, peer, session)
			if !disabled {
				event := nextRawEvent(t, ctx, stream)
				assert.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventUnsupported}, event.Payload)
				assertClaudeNative(t, event, raw)
				event = nextRawEvent(t, ctx, stream)
				require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventConsumed}, event.Payload)
				assertClaudeNative(t, event, raw)
			}
			require.Equal(t, agent.EventSessionCommandsUpdate, nextRawEvent(t, ctx, stream).Type())

			var gaps []sdktrace.ReadOnlySpan
			for _, span := range spans.Ended() {
				if span.Name() == "agent.unsupported_native_event" {
					gaps = append(gaps, span)
				}
			}
			require.Len(t, gaps, 1)
			assert.ElementsMatch(t, []attribute.KeyValue{
				attribute.String("provider", "claude"),
				attribute.String("session.id", session.ID()),
				attribute.String("native.type", "control_response"),
				attribute.String("native.subtype", "get_context_usage"),
			}, gaps[0].Attributes())
			assert.Empty(t, gaps[0].Events())
		})
	}
}

func TestClaudeModelResponseBatch(t *testing.T) {
	for _, disableNative := range []bool{false, true} {
		for _, disableSampling := range []bool{false, true} {
			t.Run(fmt.Sprintf("disableNative=%t/disableSampling=%t", disableNative, disableSampling), func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				gap := &contextGapBarrier{
					SpanRecorder: tracetest.NewSpanRecorder(),
					ctx:          ctx,
					entered:      make(chan struct{}),
					release:      make(chan struct{}),
				}
				peer, session, stream := openConfiguredContextPeer(t, ctx, disableNative, agentclaude.Config{
					DisableContextSampling: disableSampling,
					TracerProvider:         sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(gap)),
				})
				var initial dynamicPeerFrame
				if !disableSampling {
					initial = expectContextSummary(t, peer)
				}
				drainContextStartup(t, ctx, stream, disableNative)

				startChange := func(ctx context.Context) <-chan error {
					done := make(chan error, 1)
					go func() {
						_, err := session.(agent.ConfigController).SetConfig(ctx, agent.ConfigChange{ID: agent.ConfigModel, Value: "test-model"})
						done <- err
					}()
					return done
				}
				done := startChange(ctx)
				change := peer.expectControl("set_model")
				blocked := fmt.Sprintf(`{"type":"x_model_order_barrier","session_id":%q}`, session.ID())
				peer.send("%s", blocked)
				select {
				case <-gap.entered:
				case <-ctx.Done():
					t.Fatal("projection did not reach the barrier")
				}
				contextCommandMarker(t, peer, session)
				var stale string
				if !disableSampling {
					stale = fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"totalTokens":-1}}}`, initial.RequestID)
					peer.send("%s", stale)
				}
				accepted := fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"future":null}}}`, change.RequestID)
				peer.send("%s", accepted)
				require.NoError(t, <-done)
				close(gap.release)
				if !disableSampling {
					initial = expectContextSummary(t, peer)
				}
				contextCommandMarker(t, peer, session)
				// Re-enter configuration while the prior response is still unread.
				done = startChange(ctx)
				change = peer.expectControl("set_model")
				rejected := fmt.Sprintf(`{"type":"control_response","response":{"subtype":"error","request_id":%q,"error":"rejected"}}`, change.RequestID)
				peer.send("%s", rejected)
				require.Error(t, <-done)

				changeCtx, stopChange := context.WithCancel(ctx)
				defer stopChange()
				done = startChange(changeCtx)
				change = peer.expectControl("set_model")
				// A second write confirms the first completed before cancellation.
				barrier := startChange(ctx)
				waiter := peer.expectControl("set_model")
				stopChange()
				require.ErrorIs(t, <-done, context.Canceled)
				rejectedBarrier := fmt.Sprintf(`{"type":"control_response","response":{"subtype":"error","request_id":%q,"error":"rejected barrier"}}`, waiter.RequestID)
				peer.send("%s", rejectedBarrier)
				require.Error(t, <-barrier)
				late := fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{}}}`, change.RequestID)
				peer.send("%s", late)
				contextCommandMarker(t, peer, session)

				if !disableNative {
					event := nextRawEvent(t, ctx, stream)
					require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventUnsupported}, event.Payload)
					assertClaudeNative(t, event, blocked)
				}
				require.Equal(t, agent.EventSessionCommandsUpdate, nextRawEvent(t, ctx, stream).Type())
				expectConsumed := func(raw string) {
					t.Helper()
					if !disableNative {
						event := nextRawEvent(t, ctx, stream)
						require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventConsumed}, event.Payload)
						assertClaudeNative(t, event, raw)
					}
				}
				if disableSampling {
					expectConsumed(accepted)
				} else {
					expectConsumed(stale)
					usage := nextRawEvent(t, ctx, stream)
					require.IsType(t, agent.UsageUpdatePayload{}, usage.Payload)
					require.Equal(t, agent.ContextUsageUnknown, usage.Payload.(agent.UsageUpdatePayload).Context.State)
					if disableNative {
						require.Nil(t, usage.Native)
					} else {
						assertClaudeNative(t, usage, accepted)
					}
				}
				require.Equal(t, agent.EventSessionCommandsUpdate, nextRawEvent(t, ctx, stream).Type())
				expectConsumed(rejected)
				expectConsumed(rejectedBarrier)
				expectConsumed(late)
				require.Equal(t, agent.EventSessionCommandsUpdate, nextRawEvent(t, ctx, stream).Type())

				if !disableSampling {
					peer.reply(initial.RequestID, `{"totalTokens":-1}`)
					expectConsumed(fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"totalTokens":-1}}}`, initial.RequestID))
					peer.reply(expectContextSummary(t, peer).RequestID, `{"totalTokens":8}`)
					usage := nextRawEvent(t, ctx, stream)
					require.Equal(t, new(int64(8)), usage.Payload.(agent.UsageUpdatePayload).Context.UsedTokens)
					require.Equal(t, disableNative, usage.Native == nil)
				}
			})
		}
	}
}

func drainContextStartup(t *testing.T, ctx context.Context, stream agent.EventStream, disabled bool) {
	t.Helper()
	if !disabled {
		for range 3 {
			require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventConsumed}, nextRawEvent(t, ctx, stream).Payload)
		}
	}
}

func contextCommandMarker(t *testing.T, peer *dynamicToolsPeer, session agent.Session) {
	t.Helper()
	peer.send(`{"type":"system","subtype":"commands_changed","session_id":%q,"commands":[]}`, session.ID())
}

// Pause the adapter's only projector while the native reader continues to
// admit frames and release the SetConfig caller.
type contextGapBarrier struct {
	*tracetest.SpanRecorder
	ctx     context.Context
	entered chan struct{}
	release chan struct{}
}

func (b *contextGapBarrier) OnEnd(span sdktrace.ReadOnlySpan) {
	for _, attr := range span.Attributes() {
		if attr.Key == "native.type" && attr.Value.AsString() == "x_model_order_barrier" {
			close(b.entered)
			select {
			case <-b.release:
			case <-b.ctx.Done():
			}
		}
	}
}
