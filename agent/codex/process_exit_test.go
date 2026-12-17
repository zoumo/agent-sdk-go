package agentcodex_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentcodex "github.com/zoumo/agent-sdk-go/agent/codex"
	"github.com/zoumo/agent-sdk-go/client/codex"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestCodexCoreSharedProcessRetainsFinalOutput(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	provider := startOwnedCodexCore(t, ctx)
	process, ok := provider.LocalProcess()
	require.True(t, ok)
	first, err := provider.Open(ctx, agent.OpenOptions{Cwd: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, first.Close(context.Background())) })
	second, err := provider.Open(ctx, agent.OpenOptions{Cwd: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, second.Close(context.Background())) })
	require.NotEqual(t, first.ID(), second.ID())
	streams := make([]agent.EventStream, 0, 2)
	for _, session := range []agent.Session{first, second} {
		stream, err := session.Events()
		require.NoError(t, err)
		streams = append(streams, stream)
	}
	require.Error(t, provider.Stop(ctx), "open sessions must still prevent Core stop")
	probe, cancelProbe := context.WithCancel(ctx)
	cancelProbe()
	require.ErrorIs(t, provider.Wait(probe), context.Canceled)
	require.ErrorIs(t, first.Wait(probe), context.Canceled)
	coreResults := make(chan error, 2)
	sessionResults := make(chan error, 2)
	for range 2 {
		go func() { coreResults <- provider.Wait(ctx) }()
		go func() { sessionResults <- first.Wait(ctx) }()
	}

	client, err := provider.NativeClient()
	require.NoError(t, err)
	require.NoError(t, client.Call(ctx, "synthetic/finalExit", nil, nil))
	exit, err := process.WaitExit(ctx)
	require.NoError(t, err)
	assert.False(t, exit.Expected, "rejected Stop must not mark exit expected")
	assert.NoError(t, exit.WaitErr)
	require.NoError(t, process.WaitRelease(ctx))
	var failure *agent.Error
	require.ErrorAs(t, provider.Wait(ctx), &failure)
	require.Equal(t, agent.ErrorReasonCoreTerminated, failure.Reason)
	for range 2 {
		require.Same(t, failure, <-coreResults)
		require.Same(t, first.Wait(ctx), <-sessionResults)
	}
	require.NoError(t, provider.Stop(ctx), "release includes Session handoff and lease removal")
	require.Same(t, failure, provider.Wait(probe))
	for index, session := range []agent.Session{first, second} {
		_ = session.Wait(ctx)
		require.NoError(t, ctx.Err())
		event, err := streams[index].Next(ctx)
		require.NoError(t, err)
		assert.Equal(t, agent.EventAgentMessage, event.Type())
		assert.Equal(t, session.ID(), event.SessionID)
		assert.Equal(t, "final-"+session.ID(), event.Meta["codex"].(map[string]any)["itemId"].(string))
		_, err = streams[index].Next(ctx)
		require.Error(t, err)
		assert.Same(t, session.Wait(ctx), err)
	}
	late, ok := provider.LocalProcess()
	require.True(t, ok)
	again, err := late.WaitExit(ctx)
	require.NoError(t, err)
	assert.Equal(t, exit, again)
}

func TestCodexCoreProcessReleaseRetainsSessionHandoffFailure(t *testing.T) {
	for _, test := range []struct {
		name       string
		thread     string
		closeFirst bool
	}{
		{name: "process exits with queued output", thread: "saved-exit"},
		{name: "session fails before process exit", thread: "saved-active", closeFirst: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			provider := startOwnedCodexCore(t, ctx)
			process, ok := provider.LocalProcess()
			require.True(t, ok)
			client, err := provider.NativeClient()
			require.NoError(t, err)

			// The peer sends the whole batch before replying to the attachment's
			// instruction injection. The Session observer has yet to start.
			session, err := provider.Resume(ctx, agent.ResumeOptions{
				SessionID: test.thread,
				OpenOptions: agent.OpenOptions{
					Cwd: t.TempDir(), AdditionalSystemPrompt: "synthetic",
				},
			})
			require.NoError(t, err)
			t.Cleanup(func() { _ = session.Close(context.Background()) })
			stream, err := session.Events()
			require.NoError(t, err)

			if test.closeFirst {
				// The malformed event ends observation while the process remains
				// alive. Closing the already-failed Session must keep its evidence.
				_ = session.Wait(ctx)
				require.NoError(t, ctx.Err())
				require.NoError(t, session.Close(ctx))
				waitCtx, cancelWait := context.WithCancel(ctx)
				cancelWait()
				require.ErrorIs(t, process.WaitRelease(waitCtx), context.Canceled)
				require.NoError(t, client.Call(ctx, "synthetic/finalExit", nil, nil))
			}

			exit, err := process.WaitExit(ctx)
			require.NoError(t, err)
			assert.False(t, exit.Expected)
			assert.NoError(t, exit.WaitErr)
			releaseErr := process.WaitRelease(ctx)
			require.NoError(t, provider.Stop(ctx))

			prefix, err := stream.Next(ctx)
			require.NoError(t, err)
			assert.Equal(t, "prefix-"+session.ID(), prefix.Meta["codex"].(map[string]any)["itemId"].(string))
			source := nextEvent(t, ctx, stream)
			require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventUnsupported}, source.Payload)
			require.NotNil(t, source.Native)
			_, streamErr := stream.Next(ctx)
			var decodeErr *agent.Error
			require.ErrorAs(t, streamErr, &decodeErr)
			assert.Equal(t, agentcodex.ErrorReasonEventDecodeFailed, decodeErr.Reason)
			assert.Same(t, streamErr, session.Wait(ctx))
			assert.ErrorIs(t, releaseErr, streamErr)
			late, ok := provider.LocalProcess()
			require.True(t, ok)
			assert.ErrorIs(t, late.WaitRelease(ctx), streamErr)
		})
	}
}

func TestCodexCoreProcessReleaseAfterFailedAttachment(t *testing.T) {
	for _, stage := range []string{"resume", "inject_items"} {
		for _, test := range []struct {
			input         string
			unsubscribe   string
			hasOutput     bool
			hasCleanupEOF bool
		}{
			{"quiet", "confirmed", false, false},
			{"quiet", "eof", false, true},
			{"output", "confirmed", true, false},
			{"output", "eof", true, true},
		} {
			thread := strings.Join([]string{"reject", stage, test.input, test.unsubscribe}, "-")
			t.Run(thread, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				provider := startOwnedCodexCore(t, ctx)
				process, ok := provider.LocalProcess()
				require.True(t, ok)
				options := agent.ResumeOptions{
					SessionID: thread,
					OpenOptions: agent.OpenOptions{
						Cwd: t.TempDir(), AdditionalSystemPrompt: "synthetic",
					},
				}
				var session agent.Session
				var resumeErr error
				resumed := make(chan struct{})
				go func() {
					defer close(resumed)
					session, resumeErr = provider.Resume(ctx, options)
				}()
				exit, err := process.WaitExit(ctx)
				require.NoError(t, err)
				require.False(t, exit.Expected)
				require.NoError(t, exit.WaitErr)
				for range 2 {
					releaseErr := process.WaitRelease(ctx)
					if test.hasOutput {
						require.ErrorIs(t, releaseErr, codex.ErrAttachmentOutputLost)
					} else {
						require.NoError(t, releaseErr)
					}
				}
				require.NoError(t, provider.Stop(ctx))
				select {
				case <-resumed:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				require.Nil(t, session)
				var call *codex.CallError
				require.ErrorAs(t, resumeErr, &call)
				require.Equal(t, "thread/"+stage, call.Method)
				var rpc *codex.RPCError
				require.ErrorAs(t, call, &rpc)
				require.Equal(t, "attachment rejected", rpc.Message)
				if test.hasCleanupEOF {
					require.ErrorIs(t, resumeErr, io.EOF)
				}
			})
		}
	}
}

func TestCodexCoreProcessExitWithoutLiveSessions(t *testing.T) {
	for _, test := range []struct {
		name       string
		hadSession bool
	}{
		{name: "no session"},
		{name: "after session close", hadSession: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			provider := startOwnedCodexCore(t, ctx)
			process, ok := provider.LocalProcess()
			require.True(t, ok)
			if test.hadSession {
				session, err := provider.Open(ctx, agent.OpenOptions{Cwd: t.TempDir()})
				require.NoError(t, err)
				t.Cleanup(func() { assert.NoError(t, session.Close(context.Background())) })
				require.NoError(t, session.Close(ctx))
			}
			client, err := provider.NativeClient()
			require.NoError(t, err)
			triggerDone := make(chan error, 1)
			go func() { triggerDone <- client.Call(ctx, "synthetic/finalExit", nil, nil) }()
			exit, err := process.WaitExit(ctx)
			require.NoError(t, err)
			require.NoError(t, <-triggerDone)
			assert.False(t, exit.Expected)
			assert.NoError(t, exit.WaitErr)
			require.NoError(t, process.WaitRelease(ctx))
			reopened, openErr := provider.Open(ctx, agent.OpenOptions{Cwd: t.TempDir()})
			require.Error(t, openErr)
			require.Nil(t, reopened)
			require.NoError(t, provider.Stop(ctx))
		})
	}
}

func TestCodexCoreStopMarksProcessExitExpected(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	provider := startOwnedCodexCore(t, ctx)
	require.NoError(t, provider.Stop(ctx))
	require.NoError(t, provider.Wait(ctx))
	process, ok := provider.LocalProcess()
	require.True(t, ok)
	exit, err := process.WaitExit(ctx)
	require.NoError(t, err)
	assert.True(t, exit.Expected)
	assert.NoError(t, exit.WaitErr)
	require.NoError(t, process.WaitRelease(ctx))
}

func startOwnedCodexCore(t *testing.T, ctx context.Context) *agentcodex.Core {
	t.Helper()
	executable, err := os.Executable()
	require.NoError(t, err)
	env := (processenv.Declaration{}).WithOverrides(
		"CODEX_CORE_EXIT_TEST_PEER=1",
		"GORACE=atexit_sleep_ms=0",
	)
	provider := agentcodex.New(agentcodex.Config{
		Launch: &agentcodex.LaunchOptions{Executable: executable, Args: []string{"-test.run=^TestOwnedCodexCoreExitPeer$"}, Env: env},
	})
	t.Cleanup(func() { _ = provider.Stop(context.Background()) })
	process, ok := provider.LocalProcess()
	require.False(t, ok)
	require.Nil(t, process)
	_, err = provider.Start(ctx)
	require.NoError(t, err)
	return provider
}

func TestOwnedCodexCoreExitPeer(t *testing.T) {
	if os.Getenv("CODEX_CORE_EXIT_TEST_PEER") != "1" {
		return
	}
	var threads []string
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				ThreadID string `json:"threadId"`
			} `json:"params"`
		}
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &request))
		var result string
		var exit bool
		thread := request.Params.ThreadID
		if strings.HasPrefix(thread, "reject-") {
			if request.Method == "thread/unsubscribe" {
				if strings.HasSuffix(thread, "-eof") {
					os.Exit(0)
				}
				exit = true
			} else if strings.HasPrefix(thread, "reject-"+strings.TrimPrefix(request.Method, "thread/")+"-") {
				if strings.Contains(thread, "-output-") {
					writeOwnedCodexMessage(t, thread, "unread")
				}
				_, err := fmt.Fprintf(os.Stdout, `{"id":%s,"error":{"code":-32000,"message":"attachment rejected"}}`+"\n", request.ID)
				require.NoError(t, err)
				continue
			}
		}
		switch request.Method {
		case "initialize":
			result = `{"userAgent":"synthetic","codexHome":"/synthetic","platformFamily":"unix","platformOs":"linux"}`
		case "initialized":
			continue
		case "config/read":
			result = configuredCodexFeature
		case "thread/start":
			thread := "thread-" + strconv.Itoa(len(threads)+1)
			threads = append(threads, thread)
			result = strings.ReplaceAll(codexThreadStartResult(thread), "\n", "")
		case "thread/read":
			result = strings.ReplaceAll(`{"thread":`+codexThread(request.Params.ThreadID, "")+`}`, "\n", "")
		case "thread/resume":
			thread := request.Params.ThreadID
			threads = append(threads, thread)
			result = strings.ReplaceAll(codexThreadResumeResult(thread), "\n", "")
		case "thread/inject_items":
			thread := request.Params.ThreadID
			writeOwnedCodexMessage(t, thread, "prefix")
			_, err := fmt.Fprintf(os.Stdout, `{"method":"item/completed","params":{"threadId":%q,"turnId":"turn","completedAtMs":1,"item":{"type":"agentMessage","id":1,"text":"bad"}}}`+"\n", thread)
			require.NoError(t, err)
			writeOwnedCodexMessage(t, thread, "final")
			result = `{}`
			exit = thread == "saved-exit"
		case "thread/unsubscribe":
			result = `{"status":"unsubscribed"}`
		case "synthetic/finalExit":
			for _, thread := range threads {
				writeOwnedCodexMessage(t, thread, "final")
			}
			result, exit = "null", true
		default:
			t.Fatalf("unexpected method %q", request.Method)
		}
		_, err := fmt.Fprintf(os.Stdout, `{"id":%s,"result":%s}`+"\n", request.ID, result)
		require.NoError(t, err)
		if exit {
			os.Exit(0)
		}
	}
	require.NoError(t, scanner.Err())
	os.Exit(0)
}

func writeOwnedCodexMessage(t *testing.T, thread, label string) {
	t.Helper()
	_, err := fmt.Fprintf(os.Stdout, `{"method":"item/completed","params":{"threadId":%q,"turnId":"turn","completedAtMs":1,"item":{"type":"agentMessage","id":%q,"text":%q}}}`+"\n", thread, label+"-"+thread, label)
	require.NoError(t, err)
}
