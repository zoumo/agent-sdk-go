package agentcodex_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentcodex "github.com/zoumo/agent-sdk-go/agent/codex"
	"github.com/zoumo/agent-sdk-go/client/codex"
	codextypes "github.com/zoumo/agent-sdk-go/client/codex/types"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/codexstream"
)

func TestSetTitleWritesAndReadsOwnOpenedAndResumedThread(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	provider, writes := startTitlePeer(t, ctx)
	options := agent.OpenOptions{Cwd: "/synthetic"}
	opened, err := provider.Open(ctx, options)
	require.NoError(t, err)
	closeSessionOnCleanup(t, opened)
	resumed, err := provider.Resume(ctx, agent.ResumeOptions{SessionID: "resumed", OpenOptions: options})
	require.NoError(t, err)
	closeSessionOnCleanup(t, resumed)

	for _, test := range []struct {
		session agent.Session
		id      string
		title   string
	}{
		{opened, "opened", "  新建 会话  "},
		{resumed, "resumed", "恢复 会话"},
		{opened, "opened", "重命名 新会话"},
	} {
		require.NoError(t, titleSetter(t, test.session).SetTitle(ctx, test.title))
		assertTitleWrite(t, ctx, writes, test.id, test.title)
		assert.Equal(t, test.id, test.session.ID())
		assert.Equal(t, test.title, readThreadTitle(t, ctx, provider, test.id))
	}
	assert.Equal(t, "恢复 会话", readThreadTitle(t, ctx, provider, "resumed"))
	for _, session := range []agent.Session{opened, resumed} {
		stream, err := session.Events()
		require.NoError(t, err)
		require.NoError(t, session.Close(ctx))
		_, err = stream.Next(ctx)
		assert.ErrorIs(t, err, io.EOF, "an acknowledgement alone must not emit an event")
	}
}

func TestSetTitleRejectsInvalidCanceledAndClosedWithoutDispatch(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	provider, writes := startTitlePeer(t, ctx)
	session, err := provider.Open(ctx, agent.OpenOptions{Cwd: "/synthetic"})
	require.NoError(t, err)
	closeSessionOnCleanup(t, session)
	setter := titleSetter(t, session)
	for _, title := range []string{"", " \t\u3000", "\xff", "标题\x00"} {
		err := setter.SetTitle(ctx, title)
		assert.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
		assert.ErrorIs(t, err, codex.ErrInvalidInput)
	}
	canceled, stop := context.WithCancel(ctx)
	stop()
	err = setter.SetTitle(canceled, "未派发")
	var call *codex.CallError
	require.ErrorAs(t, err, &call)
	assert.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, codex.NotSent, call.Dispatch)
	require.NoError(t, session.Close(ctx))
	err = setter.SetTitle(ctx, "关闭之后")
	assert.Equal(t, agent.ErrorClosed, agent.CodeOf(err))
	assert.Empty(t, readThreadTitle(t, ctx, provider, "opened"))
	assert.Empty(t, writes)
}

func TestSetTitlePreservesNativeRejectionAndMethodNotFound(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	provider, writes := startTitlePeer(t, ctx)
	session, err := provider.Open(ctx, agent.OpenOptions{Cwd: "/synthetic"})
	require.NoError(t, err)
	closeSessionOnCleanup(t, session)
	setter := titleSetter(t, session)
	for _, test := range []struct {
		title string
		code  agent.ErrorCode
		rpc   int64
	}{
		{"method not found", agent.ErrorUnsupported, -32601},
		{"unknown Codex variant", agent.ErrorUnsupported, -32600},
		{"name rejected", agent.ErrorNativeRejected, -32600},
		{"invalid acknowledgement", agent.ErrorOutcomeUnknown, 0},
	} {
		t.Run(test.title, func(t *testing.T) {
			err := setter.SetTitle(ctx, test.title)
			assert.Equal(t, test.code, agent.CodeOf(err))
			var call *codex.CallError
			require.ErrorAs(t, err, &call)
			assert.Equal(t, codex.Responded, call.Dispatch)
			if test.rpc == 0 {
				assert.ErrorIs(t, err, codex.ErrProtocol)
			} else {
				var rpc *codex.RPCError
				require.ErrorAs(t, err, &rpc)
				assert.Equal(t, test.rpc, rpc.Code)
			}
			assertTitleWrite(t, ctx, writes, "opened", test.title)
		})
	}
	require.NoError(t, session.Close(ctx))
	assert.Empty(t, writes)
}

func TestSetTitleUnknownAfterDispatchDoesNotRetry(t *testing.T) {
	for _, mode := range []string{"cancel", "close"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			provider, writes := startTitlePeer(t, ctx)
			session, err := provider.Open(ctx, agent.OpenOptions{Cwd: "/synthetic"})
			require.NoError(t, err)
			closeSessionOnCleanup(t, session)

			setter := titleSetter(t, session)
			requestCtx, stopRequest := context.WithCancel(ctx)
			defer stopRequest()
			result := make(chan error, 1)
			go func() { result <- setter.SetTitle(requestCtx, "no acknowledgement") }()
			assertTitleWrite(t, ctx, writes, "opened", "no acknowledgement")
			assert.Equal(t, "no acknowledgement", readThreadTitle(t, ctx, provider, "opened"))

			cause := context.Canceled
			if mode == "cancel" {
				stopRequest()
			} else {
				require.NoError(t, session.Close(ctx))
				cause = codex.ErrClosed
			}
			select {
			case err := <-result:
				assert.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(err))
				assert.ErrorIs(t, err, cause)
				var call *codex.CallError
				require.ErrorAs(t, err, &call)
				assert.Equal(t, codex.OutcomeUnknown, call.Dispatch)
				assert.Equal(t, "thread/name/set", call.Method)
			case <-ctx.Done():
				t.Fatal("title request did not settle")
			}
			require.NoError(t, session.Close(ctx))
			assert.Equal(t, "no acknowledgement", readThreadTitle(t, ctx, provider, "opened"))
			assert.Empty(t, writes, "the peer must not receive a retry")
		})
	}
}

func titleSetter(t *testing.T, session agent.Session) agent.TitleSetter {
	t.Helper()
	setter, ok := session.(agent.TitleSetter)
	require.True(t, ok)
	return setter
}

type titleWrite struct {
	ThreadID string `json:"threadId"`
	Name     string `json:"name"`
}

func assertTitleWrite(t *testing.T, ctx context.Context, writes <-chan titleWrite, id, title string) {
	t.Helper()
	select {
	case write := <-writes:
		assert.Equal(t, titleWrite{ThreadID: id, Name: title}, write)
	case <-ctx.Done():
		t.Fatal("title request did not reach the peer")
	}
}

func readThreadTitle(t *testing.T, ctx context.Context, provider *agentcodex.Core, id string) string {
	t.Helper()
	client, err := provider.NativeClient()
	require.NoError(t, err)
	read, err := client.ReadThread(ctx, codextypes.ThreadReadParams{ThreadID: id})
	require.NoError(t, err)
	assert.Equal(t, id, read.Thread.ID)
	return read.Thread.Name.ValueOr("")
}

func startTitlePeer(t *testing.T, ctx context.Context) (*agentcodex.Core, <-chan titleWrite) {
	t.Helper()
	reader, output := io.Pipe()
	input, writer := io.Pipe()
	writes := make(chan titleWrite, 8)
	peerDone := make(chan error, 1)
	go func() {
		defer output.Close()
		peerDone <- serveTitlePeer(input, output, writes)
	}()
	provider := codexstream.NewCore(agentcodex.Config{}, codexstream.Transport{Reader: reader, Writer: writer}, nil)
	t.Cleanup(func() {
		stopCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		assert.NoError(t, provider.Stop(stopCtx))
		_ = writer.Close()
		_ = reader.Close()
		select {
		case err := <-peerDone:
			assert.NoError(t, err)
		case <-stopCtx.Done():
			t.Error("synthetic title peer did not stop")
		}
		_ = input.Close()
	})
	_, err := provider.Start(ctx)
	require.NoError(t, err)
	return provider, writes
}

func serveTitlePeer(input io.Reader, output io.Writer, writes chan<- titleWrite) error {
	names := map[string]string{"opened": "", "resumed": ""}
	scanner := bufio.NewScanner(input)
	encoder := json.NewEncoder(output)
	for scanner.Scan() {
		var frame struct {
			ID     json.RawMessage
			Method string
			Params json.RawMessage
		}
		if err := json.Unmarshal(scanner.Bytes(), &frame); err != nil {
			return err
		}
		var params titleWrite
		if len(frame.Params) != 0 {
			decoder := json.NewDecoder(bytes.NewReader(frame.Params))
			if frame.Method == "thread/name/set" {
				decoder.DisallowUnknownFields()
			}
			if err := decoder.Decode(&params); err != nil {
				return err
			}
		}
		result := `"result":{}`
		switch frame.Method {
		case "initialize":
			result = `"result":{"userAgent":"synthetic","codexHome":"/synthetic","platformFamily":"unix","platformOs":"linux"}`
		case "initialized":
			continue
		case "config/read":
			result = `"result":` + configuredCodexFeature
		case "thread/start":
			result = `"result":` + codexThreadStartResult("opened")
		case "thread/resume":
			result = `"result":` + codexThreadResumeResult(params.ThreadID)
		case "thread/name/set":
			if _, ok := names[params.ThreadID]; !ok {
				return fmt.Errorf("unexpected title target %q", params.ThreadID)
			}
			switch params.Name {
			case "method not found":
				result = `"error":{"code":-32601,"message":"Method not found"}`
			case "unknown Codex variant":
				result = "\"error\":{\"code\":-32600,\"message\":\"Invalid request: unknown variant `thread/name/set`, expected `thread/start`\"}"
			case "name rejected":
				result = `"error":{"code":-32600,"message":"Name rejected"}`
			case "invalid acknowledgement":
				result = `"result":[]`
			default:
				names[params.ThreadID] = params.Name
			}
			select {
			case writes <- params:
			default:
				return errors.New("too many title writes")
			}
			if params.Name == "no acknowledgement" {
				continue
			}
		case "thread/read":
			name, err := json.Marshal(names[params.ThreadID])
			if err != nil {
				return err
			}
			thread := codexThread(params.ThreadID, "")
			result = `"result":{"thread":{"name":` + string(name) + `,` + thread[1:] + `}`
		case "thread/unsubscribe":
			result = `"result":{"status":"unsubscribed"}`
		default:
			return fmt.Errorf("unexpected native method %q", frame.Method)
		}
		if err := encoder.Encode(json.RawMessage(fmt.Sprintf(`{"id":%s,%s}`, frame.ID, result))); err != nil {
			return err
		}
	}
	return scanner.Err()
}
