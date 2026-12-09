package antigravity_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	adapter "github.com/zoumo/agent-sdk-go/agent/antigravity"
	native "github.com/zoumo/agent-sdk-go/client/antigravity"
)

func TestReadMainHistory(t *testing.T) {
	core, launches, ctx := newProvider(t, false)
	opts := agent.MainHistoryOptions{Cwd: t.TempDir(), SessionID: sessionID, ProcessEnv: map[string]string{"TEST_HISTORY": "isolated"}}
	result := startHistoryRead(t, ctx, core, opts)
	launch := nextLaunch(t, ctx, launches)
	assert.True(t, launch.options.Sandbox)
	assert.False(t, launch.options.DangerouslySkipPermissions)
	assert.Contains(t, launch.options.Env.Entries(), "TEST_HISTORY=isolated")
	p := launch.peer
	init := p.next(t, ctx, "initialize")
	assert.JSONEq(t, `{"protocolVersion":1}`, string(init.Params))
	load := nextHistoryLoad(t, ctx, p, opts)

	require.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(core.Stop(ctx)))
	textHistoryUpdate(t, p, "user_message_chunk", "first prompt")
	textHistoryUpdate(t, p, "agent_message_chunk", "first ")
	textHistoryUpdate(t, p, "agent_thought_chunk", "private reasoning")
	p.update(t, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "old-call"})
	for range 140 {
		textHistoryUpdate(t, p, "agent_message_chunk", "reply")
	}
	textHistoryUpdate(t, p, "user_message_chunk", "second prompt")
	p.update(t, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{
		"type": "image", "data": "YWJj", "mimeType": "image/png",
		"_meta": map[string]string{"native-extension": "ignored"},
		"annotations": map[string]any{
			"audience": []string{"user"}, "_meta": map[string]string{"native-extension": "ignored"},
		},
	}})
	reply, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": load.ID, "result": map[string]string{"sessionId": sessionID}})
	require.NoError(t, err)
	// On the same write, the response separates history from a later update.
	p.raw(t, string(reply)+"\n"+`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"synthetic-session","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"late"}}}}`)

	got := awaitHistory(t, ctx, result)
	require.NoError(t, got.err)
	assert.Equal(t, sessionID, got.history.SessionID)
	assert.ElementsMatch(t, []agent.HistoryLimitation{
		agent.HistoryNoMessageBoundaries, agent.HistoryNoNativeRecordIDs,
		agent.HistoryNoNativeParentChain, agent.HistoryNoNativeCursor, agent.HistoryNoNativePagination,
	}, got.history.Limitations)
	want := []agent.HistoryMessage{
		historyText(agent.HistoryRoleUser, "first prompt"),
		historyText(agent.HistoryRoleAssistant, "first "),
	}
	for range 140 {
		want = append(want, historyText(agent.HistoryRoleAssistant, "reply"))
	}
	want = append(want, historyText(agent.HistoryRoleUser, "second prompt"), agent.HistoryMessage{
		Role: agent.HistoryRoleAssistant, Content: agent.ContentBlock{Image: &agent.ContentBlockImage{
			Data: "YWJj", MIMEType: "image/png", Annotations: &agent.Annotations{Audience: []string{"user"}},
		}},
	})
	assert.Equal(t, want, got.history.Messages)
	requirePeerHistoryClosed(t, ctx, p, false)
	require.NoError(t, core.Stop(ctx))
}

func TestReadMainHistoryEmpty(t *testing.T) {
	core, launches, ctx := newProvider(t, false)
	opts := agent.MainHistoryOptions{Cwd: t.TempDir(), SessionID: sessionID}
	result := startHistoryRead(t, ctx, core, opts)
	p := nextLaunch(t, ctx, launches).peer
	p.next(t, ctx, "initialize")
	load := nextHistoryLoad(t, ctx, p, opts)
	p.reply(t, load, struct{}{}) // ACP can omit the sessionId on success.
	got := awaitHistory(t, ctx, result)
	require.NoError(t, got.err)
	assert.Equal(t, sessionID, got.history.SessionID)
	assert.Equal(t, []agent.HistoryMessage{}, got.history.Messages)
	assert.Contains(t, got.history.Limitations, agent.HistoryNoNativePagination)
	requirePeerHistoryClosed(t, ctx, p, false)
}

func TestReadMainHistoryFailures(t *testing.T) {
	for _, tc := range []struct {
		name   string
		send   func(*testing.T, *peer, frame)
		code   agent.ErrorCode
		reason string
		cause  error
	}{
		{
			name: "wrong update session",
			send: func(t *testing.T, p *peer, _ frame) {
				p.raw(t, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"another","update":{"sessionUpdate":"usage_update"}}}`)
			},
			code: agent.ErrorUnavailable, reason: "read_history_identity_mismatch",
		},
		{
			name: "wrong response session",
			send: func(t *testing.T, p *peer, load frame) {
				p.reply(t, load, map[string]string{"sessionId": "another"})
			},
			code: agent.ErrorUnavailable, reason: "read_history_identity_mismatch",
		},
		{
			name: "malformed response",
			send: func(t *testing.T, p *peer, load frame) {
				p.reply(t, load, nil)
			},
			code: agent.ErrorUnavailable, reason: "read_history_unavailable", cause: native.ErrProtocol,
		},
		{
			name: "invalid content",
			send: func(t *testing.T, p *peer, load frame) {
				p.update(t, map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]string{"type": "text"}})
				p.reply(t, load, struct{}{})
			},
			code: agent.ErrorUnavailable, reason: "read_history_invalid_content",
		},
		{
			name: "native rejection",
			send: func(t *testing.T, p *peer, load frame) {
				p.send(t, map[string]any{"jsonrpc": "2.0", "id": load.ID, "error": map[string]any{"code": -32602, "message": "unknown session"}})
			},
			code: agent.ErrorNativeRejected, reason: "read_history_native_rejected",
		},
		{
			name: "disconnect before load response",
			send: func(t *testing.T, p *peer, _ frame) {
				require.NoError(t, p.conn.Close())
			},
			code: agent.ErrorUnavailable, reason: "read_history_unavailable", cause: io.EOF,
		},
		{
			name: "old permission request",
			send: func(t *testing.T, p *peer, _ frame) {
				p.request(t, "old-request", "session/request_permission", map[string]any{"sessionId": sessionID})
			},
			code: agent.ErrorUnavailable, reason: "read_history_unexpected_interaction",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core, launches, ctx := newProvider(t, false)
			opts := agent.MainHistoryOptions{Cwd: t.TempDir(), SessionID: sessionID}
			result := startHistoryRead(t, ctx, core, opts)
			p := nextLaunch(t, ctx, launches).peer
			p.next(t, ctx, "initialize")
			load := nextHistoryLoad(t, ctx, p, opts)
			textHistoryUpdate(t, p, "user_message_chunk", "partial")
			tc.send(t, p, load)

			got := awaitHistory(t, ctx, result)
			var classified *agent.Error
			require.ErrorAs(t, got.err, &classified)
			assert.Equal(t, tc.code, classified.Code)
			assert.Equal(t, tc.reason, classified.Reason)
			if tc.cause != nil {
				assert.ErrorIs(t, got.err, tc.cause)
			}
			assert.Zero(t, got.history)
			requirePeerHistoryClosed(t, ctx, p, false)
			require.NoError(t, core.Stop(ctx))
		})
	}
}

func TestReadMainHistoryCancelClosesClient(t *testing.T) {
	core, launches, ctx := newProvider(t, false)
	opts := agent.MainHistoryOptions{Cwd: t.TempDir(), SessionID: sessionID}
	readCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	result := startHistoryRead(t, readCtx, core, opts)
	p := nextLaunch(t, ctx, launches).peer
	p.next(t, ctx, "initialize")
	nextHistoryLoad(t, ctx, p, opts)
	textHistoryUpdate(t, p, "user_message_chunk", "partial")
	cancel()

	got := awaitHistory(t, ctx, result)
	require.ErrorIs(t, got.err, context.Canceled)
	assert.Zero(t, got.history)
	requirePeerHistoryClosed(t, ctx, p, true)
	require.NoError(t, core.Stop(ctx))
}

func TestReadMainHistoryByteLimit(t *testing.T) {
	core, launches, ctx := newConfiguredProvider(t, false, adapter.Config{Limits: native.Limits{MaxPendingBytes: 512}})
	opts := agent.MainHistoryOptions{Cwd: t.TempDir(), SessionID: sessionID}
	result := startHistoryRead(t, ctx, core, opts)
	p := nextLaunch(t, ctx, launches).peer
	p.next(t, ctx, "initialize")
	nextHistoryLoad(t, ctx, p, opts)
	for range 3 {
		textHistoryUpdate(t, p, "user_message_chunk", "a retained message that counts toward the read limit")
	}

	got := awaitHistory(t, ctx, result)
	var classified *agent.Error
	require.ErrorAs(t, got.err, &classified)
	assert.Equal(t, agent.ErrorResourceExhausted, classified.Code)
	assert.Equal(t, "read_history_too_large", classified.Reason)
	assert.Zero(t, got.history)
	requirePeerHistoryClosed(t, ctx, p, false)
}

func TestReadMainHistoryCancelUnblocksWrite(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	local, remote := net.Pipe()
	t.Cleanup(func() {
		_ = local.Close()
		_ = remote.Close()
	})
	entered := make(chan struct{}, 1)
	core := adapter.New(adapter.Config{ClientFactory: func(_ context.Context, opts native.ProcessOptions) (*native.Client, error) {
		return native.Attach(historyBlockedWrite{Conn: local, entered: entered}, local, opts.ConnectionOptions)
	}})
	readCtx, stopRead := context.WithCancel(ctx)
	defer stopRead()
	result := startHistoryRead(t, readCtx, core, agent.MainHistoryOptions{Cwd: t.TempDir(), SessionID: sessionID})
	select {
	case <-entered:
	case <-ctx.Done():
		require.NoError(t, ctx.Err(), "waiting for the blocked initialize write")
	}
	stopRead()

	got := awaitHistory(t, ctx, result)
	require.ErrorIs(t, got.err, context.Canceled)
	assert.Zero(t, got.history)
	require.NoError(t, core.Stop(ctx))
}

type historyBlockedWrite struct {
	net.Conn
	entered chan<- struct{}
}

func (c historyBlockedWrite) Write(data []byte) (int, error) {
	select {
	case c.entered <- struct{}{}:
	default:
	}
	return c.Conn.Write(data)
}

func TestReadMainHistoryCleanupFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	local, remote := net.Pipe()
	t.Cleanup(func() {
		_ = local.Close()
		_ = remote.Close()
	})
	p := startPeer(remote, false)
	closeErr := errors.New("synthetic transport cleanup error")
	core := adapter.New(adapter.Config{ClientFactory: func(_ context.Context, opts native.ProcessOptions) (*native.Client, error) {
		return native.Attach(historyCloseError{Conn: local, err: closeErr}, local, opts.ConnectionOptions)
	}})
	opts := agent.MainHistoryOptions{Cwd: t.TempDir(), SessionID: sessionID}
	result := startHistoryRead(t, ctx, core, opts)
	p.next(t, ctx, "initialize")
	load := nextHistoryLoad(t, ctx, p, opts)
	p.reply(t, load, struct{}{})

	got := awaitHistory(t, ctx, result)
	var classified *agent.Error
	require.ErrorAs(t, got.err, &classified)
	assert.Equal(t, "read_history_close_unavailable", classified.Reason)
	assert.ErrorIs(t, got.err, closeErr)
	assert.Zero(t, got.history)
	requirePeerHistoryClosed(t, ctx, p, false)
	require.NoError(t, core.Stop(ctx))
}

type historyCloseError struct {
	net.Conn
	err error
}

func (c historyCloseError) Close() error {
	return errors.Join(c.Conn.Close(), c.err)
}

type historyReadResult struct {
	history agent.MainHistory
	err     error
}

func startHistoryRead(t *testing.T, ctx context.Context, core agent.Core, opts agent.MainHistoryOptions) <-chan historyReadResult {
	t.Helper()
	_, err := core.Start(ctx)
	require.NoError(t, err)
	reader, ok := core.(agent.HistoryReader)
	require.True(t, ok)
	assert.NotImplements(t, (*agent.ReplayCore)(nil), core)
	result := make(chan historyReadResult, 1)
	go func() {
		history, err := reader.ReadMainHistory(ctx, opts)
		result <- historyReadResult{history, err}
	}()
	return result
}

func awaitHistory(t *testing.T, ctx context.Context, result <-chan historyReadResult) historyReadResult {
	t.Helper()
	select {
	case got := <-result:
		return got
	case <-ctx.Done():
		require.NoError(t, ctx.Err(), "waiting for history read and cleanup")
		return historyReadResult{}
	}
}

func nextHistoryLoad(t *testing.T, ctx context.Context, p *peer, opts agent.MainHistoryOptions) frame {
	t.Helper()
	load := p.next(t, ctx, "session/load")
	want, err := json.Marshal(map[string]any{"sessionId": opts.SessionID, "cwd": opts.Cwd, "mcpServers": []any{}})
	require.NoError(t, err)
	require.JSONEq(t, string(want), string(load.Params))
	return load
}

func requirePeerHistoryClosed(t *testing.T, ctx context.Context, p *peer, allowRPCCancel bool) {
	t.Helper()
	for {
		select {
		case f, ok := <-p.in:
			if !ok {
				return
			}
			require.True(t, allowRPCCancel && f.Method == "$/cancel_request", "unexpected outgoing frame: method=%q id=%s", f.Method, f.ID)
		case <-ctx.Done():
			require.NoError(t, ctx.Err(), "waiting for peer EOF")
		}
	}
}

func historyText(role agent.HistoryRole, text string) agent.HistoryMessage {
	return agent.HistoryMessage{Role: role, Content: agent.ContentBlock{Text: &agent.ContentBlockText{Text: text}}}
}

func textHistoryUpdate(t *testing.T, p *peer, kind, text string) {
	t.Helper()
	p.update(t, map[string]any{"sessionUpdate": kind, "content": map[string]any{"type": "text", "text": text}})
}
