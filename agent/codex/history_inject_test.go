package agentcodex_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentcodex "github.com/zoumo/agent-sdk-go/agent/codex"
	"github.com/zoumo/agent-sdk-go/client/codex"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/codexstream"
)

func historyMsg(role agent.HistoryRole, text string) agent.HistoryMessage {
	return agent.HistoryMessage{
		Role:    role,
		Content: agent.ContentBlock{Text: &agent.ContentBlockText{Text: text}},
	}
}

func TestInjectHistorySendsOrderedMixedRolesInSingleRPCWithoutTurnStart(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	messages := []agent.HistoryMessage{
		historyMsg(agent.HistoryRoleUser, "以下为历史，不执行旧请求；以新问题为准。"),
		historyMsg(agent.HistoryRoleUser, "改为 10 分钟，只讨论。"),
		historyMsg(agent.HistoryRoleAssistant, "现为 10 分钟。"),
	}

	frames := append([]string(nil), mockCodexInit...)
	frames = append(frames,
		`>{"id":92,"method":"thread/start","params":{"cwd":"/synthetic"}}`,
		`<{"id":92,"result":`+codexThreadStartResult("root-a")+`}`,
		`>{"id":93,"method":"thread/inject_items","params":{"items":[`+
			`{"content":[{"text":"以下为历史，不执行旧请求；以新问题为准。","type":"input_text"}],"role":"user","type":"message"},`+
			`{"content":[{"text":"改为 10 分钟，只讨论。","type":"input_text"}],"role":"user","type":"message"},`+
			`{"content":[{"text":"现为 10 分钟。","type":"output_text"}],"role":"assistant","type":"message"}`+
			`],"threadId":"root-a"}}`,
		`<{"id":93,"result":{}}`,
		`>{"id":94,"method":"thread/unsubscribe","params":{"threadId":"root-a"}}`,
		`<{"id":94,"result":{"status":"unsubscribed"}}`,
	)
	session := openStartOrSteerSession(t, ctx, frames...)

	readinessReader, ok := session.(agent.InjectReadinessReader)
	require.True(t, ok)
	historyInjector, ok := session.(agent.HistoryInjector)
	require.True(t, ok)
	measurer, ok := session.(agent.InjectHistoryMeasurer)
	require.True(t, ok)

	// Read-only readiness before any write must be unknown without probe writes.
	before := readinessReader.InjectReadiness()
	assert.Equal(t, agent.InjectReadinessUnknown, before.Status)
	assert.Equal(t, agent.InjectChannelBatch, before.Channel)
	assert.Equal(t, "no_authoritative_capability_query", before.Reason)
	assert.False(t, before.MixedRolesVerified)

	measured, err := measurer.MeasureInjectHistory(messages)
	require.NoError(t, err)
	assert.True(t, measured.Conservative)
	assert.True(t, measured.FitsFrame())
	assert.Greater(t, measured.EnvelopeBytes, measured.PayloadBytes)

	receipt, err := historyInjector.InjectHistory(ctx, messages)
	require.NoError(t, err)
	assert.Equal(t, agent.Acceptance{Sent: new(true), NativeAccepted: new(true)}, receipt.Acceptance)
	assert.Nil(t, receipt.Acceptance.NativeRecorded)

	// Acceptance never claims persistence, model adoption, or universal mixed-role support.
	after := readinessReader.InjectReadiness()
	assert.Equal(t, agent.InjectReadinessSupported, after.Status)
	assert.Equal(t, agent.InjectChannelBatch, after.Channel)
	assert.False(t, after.MixedRolesVerified)
	assert.Contains(t, after.Reason, "unverified")

	// No turn was started.
	interrupted, err := session.Interrupt(ctx, agent.InterruptOptions{})
	require.NoError(t, err)
	assert.Equal(t, agent.InterruptNoActiveWork, interrupted.Result)
}

func TestInjectHistoryRejectsInvalidEmptyCanceledAndClosedBeforeWrite(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	frames := append([]string(nil), mockCodexInit...)
	frames = append(frames,
		`>{"id":92,"method":"thread/start","params":{"cwd":"/synthetic"}}`,
		`<{"id":92,"result":`+codexThreadStartResult("root-a")+`}`,
		`>{"id":93,"method":"thread/unsubscribe","params":{"threadId":"root-a"}}`,
		`<{"id":93,"result":{"status":"unsubscribed"}}`,
	)
	session := openStartOrSteerSession(t, ctx, frames...)
	hi := session.(agent.HistoryInjector)
	rr := session.(agent.InjectReadinessReader)

	for _, tc := range []struct {
		name string
		msgs []agent.HistoryMessage
	}{
		{"nil batch", nil},
		{"empty batch", []agent.HistoryMessage{}},
		{"system role", []agent.HistoryMessage{historyMsg("system", "no")}},
		{"developer role", []agent.HistoryMessage{historyMsg("developer", "no")}},
		{"tool role", []agent.HistoryMessage{historyMsg("tool", "no")}},
		{"empty text", []agent.HistoryMessage{historyMsg(agent.HistoryRoleUser, "")}},
		{"invalid utf8", []agent.HistoryMessage{historyMsg(agent.HistoryRoleAssistant, string([]byte{0xff}))}},
		{"non-text block", []agent.HistoryMessage{{
			Role:    agent.HistoryRoleUser,
			Content: agent.ContentBlock{Image: &agent.ContentBlockImage{Data: "aGk=", MIMEType: "image/png"}},
		}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			receipt, err := hi.InjectHistory(ctx, tc.msgs)
			require.Error(t, err)
			assert.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
			assert.Equal(t, agent.Acceptance{Sent: new(false)}, receipt.Acceptance)
		})
	}

	receipt, err := hi.InjectHistory(nil, []agent.HistoryMessage{historyMsg(agent.HistoryRoleUser, "ok")}) //nolint:staticcheck // Verify explicit nil-context rejection.
	require.Error(t, err)
	assert.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
	assert.Equal(t, agent.Acceptance{Sent: new(false)}, receipt.Acceptance)

	canceled, stop := context.WithCancel(ctx)
	stop()
	receipt, err = hi.InjectHistory(canceled, []agent.HistoryMessage{historyMsg(agent.HistoryRoleUser, "ok")})
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, agent.Acceptance{Sent: new(false)}, receipt.Acceptance)

	require.NoError(t, session.Close(ctx))
	assert.Equal(t, agent.InjectReadinessUnknown, rr.InjectReadiness().Status)
	assert.Equal(t, "session_closed", rr.InjectReadiness().Reason)

	receipt, err = hi.InjectHistory(ctx, []agent.HistoryMessage{historyMsg(agent.HistoryRoleUser, "closed")})
	require.Error(t, err)
	assert.Equal(t, agent.ErrorClosed, agent.CodeOf(err))
	assert.Equal(t, agent.Acceptance{Sent: new(false)}, receipt.Acceptance)
}

func TestInjectHistoryReadinessAndErrorsWithoutFallbackOrRetry(t *testing.T) {
	for _, tc := range []struct {
		name          string
		code          string
		wantErrCode   agent.ErrorCode
		wantReadiness agent.InjectReadinessStatus
		wantReason    string
	}{
		{"method not found marks unsupported", "-32601", agent.ErrorUnsupported, agent.InjectReadinessUnsupported, "native_method_not_found"},
		{"invalid params keeps unknown", "-32602", agent.ErrorNativeRejected, agent.InjectReadinessUnknown, "no_authoritative_capability_query"},
		{"server error keeps unknown", "-32010", agent.ErrorNativeRejected, agent.InjectReadinessUnknown, "no_authoritative_capability_query"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			frames := append([]string(nil), mockCodexInit...)
			frames = append(frames,
				`>{"id":92,"method":"thread/start","params":{"cwd":"/synthetic"}}`,
				`<{"id":92,"result":`+codexThreadStartResult("root-a")+`}`,
				`>{"id":93,"method":"thread/inject_items","params":{"items":[{"content":[{"text":"bg","type":"input_text"}],"role":"user","type":"message"}],"threadId":"root-a"}}`,
				`<{"id":93,"error":{"code":`+tc.code+`,"message":"synthetic rejection"}}`,
				`>{"id":94,"method":"thread/unsubscribe","params":{"threadId":"root-a"}}`,
				`<{"id":94,"result":{"status":"unsubscribed"}}`,
			)
			session := openStartOrSteerSession(t, ctx, frames...)
			receipt, err := session.(agent.HistoryInjector).InjectHistory(ctx, []agent.HistoryMessage{
				historyMsg(agent.HistoryRoleUser, "bg"),
			})
			require.Error(t, err)
			assert.Equal(t, tc.wantErrCode, agent.CodeOf(err))
			assert.Equal(t, agent.Acceptance{Sent: new(true), NativeAccepted: new(false)}, receipt.Acceptance)
			got := session.(agent.InjectReadinessReader).InjectReadiness()
			assert.Equal(t, tc.wantReadiness, got.Status)
			assert.Equal(t, tc.wantReason, got.Reason)
		})
	}
}

func TestInjectHistoryOutcomeUnknownDoesNotRetryOrDowngrade(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	frames := append([]string(nil), mockCodexInit...)
	frames = append(frames,
		`>{"id":92,"method":"thread/start","params":{"cwd":"/synthetic"}}`,
		`<{"id":92,"result":`+codexThreadStartResult("root-a")+`}`,
		`>{"id":93,"method":"thread/inject_items","params":{"items":[{"content":[{"text":"bg","type":"input_text"}],"role":"user","type":"message"}],"threadId":"root-a"}}`,
		`<{"id":93,"result":{}}`,
		`>{"id":94,"method":"thread/unsubscribe","params":{"threadId":"root-a"}}`,
		`<{"id":94,"result":{"status":"unsubscribed"}}`,
	)
	peer := prepareCodexPeerWithFrameDelays(t, "passed", map[int]time.Duration{6: 800 * time.Millisecond}, frames...)
	session := openStartOrSteerSessionWithPeer(t, ctx, peer)
	unknownCtx, stop := context.WithTimeout(ctx, 200*time.Millisecond)
	defer stop()
	_, err := session.(agent.HistoryInjector).InjectHistory(unknownCtx, []agent.HistoryMessage{
		historyMsg(agent.HistoryRoleUser, "bg"),
	})
	require.Error(t, err)
	assert.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(err))
	got := session.(agent.InjectReadinessReader).InjectReadiness()
	assert.Equal(t, agent.InjectReadinessUnknown, got.Status)
	assert.Equal(t, "no_authoritative_capability_query", got.Reason)
	interrupted, err := session.Interrupt(ctx, agent.InterruptOptions{})
	require.NoError(t, err)
	assert.Equal(t, agent.InterruptNoActiveWork, interrupted.Result)
}

func TestInjectHistoryPartialWriteAndDisconnectPreserveEvidence(t *testing.T) {
	for _, tc := range []struct {
		name           string
		partial        bool
		wantAcceptance agent.Acceptance
		wantCause      error
	}{
		{"partial write", true, agent.Acceptance{}, io.ErrShortWrite},
		{"disconnect after write", false, agent.Acceptance{Sent: new(true)}, codex.ErrUnexpectedEOF},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stopCause := tc.wantCause
			withRPCOutcomePeer(t, stopCause, func(t *testing.T, ctx context.Context, _ *agentcodex.Core, peer *formalInputPeer, writer *rpcOutcomeWriter) {
				synctest.Wait()
				start := len(writer.methods)
				if tc.partial {
					writer.interruptWrite = "thread/inject_items"
				}
				done := make(chan struct {
					receipt agent.InjectReceipt
					err     error
				}, 1)
				go func() {
					receipt, err := peer.Session.(agent.HistoryInjector).InjectHistory(ctx, []agent.HistoryMessage{
						historyMsg(agent.HistoryRoleUser, "u1"),
						historyMsg(agent.HistoryRoleAssistant, "a1"),
					})
					done <- struct {
						receipt agent.InjectReceipt
						err     error
					}{receipt, err}
				}()
				synctest.Wait()
				if !tc.partial {
					request := takeRPCOutcomeRequest(t, peer, "thread/inject_items")
					require.Equal(t, "thread/inject_items", request.Method)
					require.NoError(t, peer.output.Close())
				}
				synctest.Wait()
				require.Len(t, done, 1)
				got := <-done
				assert.Equal(t, []string{"thread/inject_items"}, writer.methods[start:])
				assert.Equal(t, tc.wantAcceptance, got.receipt.Acceptance)
				assert.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(got.err))
				assert.ErrorIs(t, got.err, tc.wantCause)
				assert.Equal(t, agent.InjectReadinessUnknown, peer.Session.(agent.InjectReadinessReader).InjectReadiness().Status)
			})
		})
	}
}

func TestInjectHistoryMeasuresEscapingMultibyteAndEnforcesExactFrameBoundary(t *testing.T) {
	messages := []agent.HistoryMessage{
		historyMsg(agent.HistoryRoleUser, "<>&\"\\\n\x00\u2028\u2029 你好🚀 "+strings.Repeat("背景", 256)),
		historyMsg(agent.HistoryRoleAssistant, "答：<ok> & 10 分钟\n"),
	}

	var actualWireFrame []byte
	var mu sync.Mutex
	runWithLimit := func(t *testing.T, maxFrameBytes int, expectSent bool) (agent.InjectEncodingMeasurement, agent.InjectReceipt, error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		reader, output := io.Pipe()
		input, writer := io.Pipe()
		defer reader.Close()
		defer writer.Close()

		var captured []byte
		peer := startHistoryInjectPeer(input, output, func(raw json.RawMessage) {
			mu.Lock()
			captured = append([]byte(nil), bytes.TrimSpace(raw)...)
			mu.Unlock()
		})

		cfg := agentcodex.Config{}
		if maxFrameBytes > 0 {
			cfg.Limits = codex.Limits{MaxFrameBytes: maxFrameBytes}
		}
		core := codexstream.NewCore(cfg, codexstream.Transport{Reader: reader, Writer: writer}, nil)
		t.Cleanup(func() {
			_ = core.Stop(context.Background())
			assert.NoError(t, peer.wait())
		})
		_, err := core.Start(ctx)
		require.NoError(t, err)
		session, err := core.Open(ctx, agent.OpenOptions{Cwd: "/synthetic"})
		require.NoError(t, err)
		t.Cleanup(func() { _ = session.Close(context.Background()) })

		measured, err := session.(agent.InjectHistoryMeasurer).MeasureInjectHistory(messages)
		require.NoError(t, err)
		singleMeasured, err := session.(agent.InjectMeasurer).MeasureInject(textInput("<>&\"\\\n你好🚀"))
		require.NoError(t, err)
		assert.True(t, singleMeasured.Conservative)
		assert.Greater(t, singleMeasured.PayloadBytes, len("<>&\"\\\n你好🚀"))

		receipt, injectErr := session.(agent.HistoryInjector).InjectHistory(ctx, messages)
		require.NoError(t, session.Close(ctx))
		require.NoError(t, core.Stop(ctx))
		require.NoError(t, peer.wait())
		mu.Lock()
		if expectSent {
			actualWireFrame = append([]byte(nil), captured...)
		} else {
			assert.Empty(t, captured, "must not write oversized frame (limit=%d)", maxFrameBytes)
		}
		mu.Unlock()
		return measured, receipt, injectErr
	}

	measured, receipt, err := runWithLimit(t, 0, true)
	require.NoError(t, err)
	assert.Equal(t, agent.Acceptance{Sent: new(true), NativeAccepted: new(true)}, receipt.Acceptance)
	require.NotEmpty(t, actualWireFrame)
	exactLen := len(actualWireFrame)
	assert.GreaterOrEqual(t, measured.EnvelopeBytes, exactLen)
	assert.LessOrEqual(t, measured.EnvelopeBytes-exactLen, 19)

	// Confirm escaping expanded UTF-8 length beyond raw message text length.
	rawLen := len(messages[0].Content.Text.Text) + len(messages[1].Content.Text.Text)
	assert.Greater(t, measured.PayloadBytes, rawLen)

	// Exact boundary: MaxFrameBytes == exactLen must succeed.
	measuredExact, receiptExact, errExact := runWithLimit(t, exactLen, true)
	require.NoError(t, errExact)
	assert.Equal(t, exactLen, measuredExact.MaxFrameBytes)
	assert.Equal(t, agent.Acceptance{Sent: new(true), NativeAccepted: new(true)}, receiptExact.Acceptance)

	// One byte short: MaxFrameBytes == exactLen - 1 must fail before writing.
	measuredOver, receiptOver, errOver := runWithLimit(t, exactLen-1, false)
	require.Error(t, errOver)
	assert.Equal(t, agent.ErrorResourceExhausted, agent.CodeOf(errOver))
	assert.ErrorIs(t, errOver, codex.ErrFrameTooLarge)
	assert.Equal(t, agent.Acceptance{Sent: new(false)}, receiptOver.Acceptance)
	assert.False(t, measuredOver.FitsFrame())

	// Way over limit (rejected in preflight before even reaching native.Inject).
	largeMessages := []agent.HistoryMessage{
		historyMsg(agent.HistoryRoleUser, strings.Repeat("超", 1024)),
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	reader, output := io.Pipe()
	input, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	var preflightCaptured []byte
	peer := startHistoryInjectPeer(input, output, func(raw json.RawMessage) {
		preflightCaptured = append([]byte(nil), bytes.TrimSpace(raw)...)
	})
	core := codexstream.NewCore(agentcodex.Config{Limits: codex.Limits{MaxFrameBytes: exactLen}}, codexstream.Transport{Reader: reader, Writer: writer}, nil)
	t.Cleanup(func() {
		_ = core.Stop(context.Background())
		assert.NoError(t, peer.wait())
	})
	_, err = core.Start(ctx)
	require.NoError(t, err)
	session, err := core.Open(ctx, agent.OpenOptions{Cwd: "/synthetic"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close(context.Background()) })
	_, receiptSmall, errSmall := func() (agent.InjectEncodingMeasurement, agent.InjectReceipt, error) {
		m, _ := session.(agent.InjectHistoryMeasurer).MeasureInjectHistory(largeMessages)
		r, e := session.(agent.HistoryInjector).InjectHistory(ctx, largeMessages)
		return m, r, e
	}()
	require.NoError(t, session.Close(ctx))
	require.NoError(t, core.Stop(ctx))
	require.NoError(t, peer.wait())
	require.Error(t, errSmall)
	assert.Equal(t, agent.ErrorResourceExhausted, agent.CodeOf(errSmall))
	assert.ErrorIs(t, errSmall, codex.ErrFrameTooLarge)
	assert.Equal(t, agent.Acceptance{Sent: new(false)}, receiptSmall.Acceptance)
	assert.Empty(t, preflightCaptured)
}

type historyInjectPeer struct {
	done chan struct{}
	err  error
}

func startHistoryInjectPeer(input io.ReadCloser, output io.WriteCloser, onInject func(json.RawMessage)) *historyInjectPeer {
	peer := &historyInjectPeer{done: make(chan struct{})}
	go func() {
		defer close(peer.done)
		peer.err = serveHistoryInjectPeer(input, output, onInject)
	}()
	return peer
}

func (peer *historyInjectPeer) wait() error {
	select {
	case <-peer.done:
		return peer.err
	case <-time.After(5 * time.Second):
		return errors.New("synthetic Codex peer did not stop")
	}
}

func serveHistoryInjectPeer(input io.ReadCloser, output io.WriteCloser, onInject func(json.RawMessage)) error {
	defer output.Close()
	defer input.Close()
	dec := json.NewDecoder(input)
	enc := json.NewEncoder(output)
	for {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.Unmarshal(raw, &req); err != nil {
			return err
		}
		var result string
		switch req.Method {
		case "initialize":
			result = `{"userAgent":"synthetic","codexHome":"/synthetic","platformFamily":"unix","platformOs":"linux"}`
		case "initialized":
			continue
		case "config/read":
			result = configuredCodexFeature
		case "thread/start":
			result = codexThreadStartResult("root-a")
		case "thread/inject_items":
			onInject(raw)
			result = `{}`
		case "thread/unsubscribe":
			result = `{"status":"unsubscribed"}`
		default:
			return fmt.Errorf("unexpected Codex request %q", req.Method)
		}
		if err := enc.Encode(struct {
			ID     json.RawMessage `json:"id"`
			Result json.RawMessage `json:"result"`
		}{ID: req.ID, Result: json.RawMessage(result)}); err != nil {
			return err
		}
	}
}

type failingHistoryInjectWriter struct{ err error }

func (writer failingHistoryInjectWriter) Write([]byte) (int, error) { return 0, writer.err }
func (failingHistoryInjectWriter) Close() error                     { return nil }

func TestHistoryInjectPeerPropagatesResponseWriteFailure(t *testing.T) {
	failure := errors.New("synthetic response write failure")
	peer := startHistoryInjectPeer(
		io.NopCloser(strings.NewReader(`{"id":1,"method":"initialize"}`+"\n")),
		failingHistoryInjectWriter{err: failure},
		func(json.RawMessage) {},
	)
	require.ErrorIs(t, peer.wait(), failure)
}

func TestValidateHistoryMessagesPreservesMessageIndex(t *testing.T) {
	err := agent.ValidateHistoryMessages([]agent.HistoryMessage{
		historyMsg(agent.HistoryRoleUser, "ok"),
		historyMsg("system", "no"),
	})
	require.Error(t, err)
	assert.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
	assert.Contains(t, err.Error(), "history message[1]:")
}
