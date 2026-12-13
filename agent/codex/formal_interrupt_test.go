package agentcodex

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/codex"
	"github.com/zoumo/agent-sdk-go/internal/codexbridge"
)

type interruptPeer struct {
	*io.PipeWriter
	controls    []string
	unconfirmed bool
	start       string
}

func (peer *interruptPeer) Write(frame []byte) (int, error) {
	var request struct {
		ID     json.RawMessage
		Method string
		Params struct{ ThreadID, TurnID string }
	}
	if err := json.Unmarshal(frame, &request); err != nil {
		return 0, err
	}
	id := string(request.ID)
	var result string
	switch request.Method {
	case "initialize":
		result = `{"userAgent":"test","codexHome":"/test","platformFamily":"unix","platformOs":"linux"}`
	case "initialized", "":
		return len(frame), nil
	case "thread/start":
		result = recoveryResult("1")
	case "thread/unsubscribe":
		result = `{"status":"unsubscribed"}`
	case "turn/start":
		peer.start = id
		return len(frame), nil
	case "turn/interrupt":
		if request.Params.ThreadID != "1" || request.Params.TurnID != "T3" {
			return 0, fmt.Errorf("wrong interrupt target %s", frame)
		}
		peer.controls = append(peer.controls, id)
		if peer.unconfirmed {
			return 0, codex.ErrInputClosed
		}
		return len(frame), nil
	default:
		return 0, fmt.Errorf("unexpected frame %s", frame)
	}
	_, err := fmt.Fprintf(peer.PipeWriter, "{\"id\":%s,\"result\":%s}\n", id, result)
	return len(frame), err
}

func (peer *interruptPeer) send(t *testing.T, frame string) {
	t.Helper()
	_, err := io.WriteString(peer.PipeWriter, frame+"\n")
	require.NoError(t, err)
	synctest.Wait()
}

func withInterruptPeer(t *testing.T, run func(*testing.T, context.Context, *interruptPeer, agent.Session)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		reader, writer := io.Pipe()
		peer := &interruptPeer{PipeWriter: writer}
		stop := context.AfterFunc(ctx, func() { _ = reader.Close() })
		defer stop()
		defer reader.Close()
		core := New(Config{Connect: Endpoint("ws://127.0.0.1")})
		core.dial = func(ctx context.Context) (*codex.Client, error) {
			open := codexbridge.NewClient.(func(context.Context, codex.StdioOptions, codexbridge.Transport) (*codex.Client, error))
			return open(ctx, codex.StdioOptions{}, codexbridge.Transport{Reader: reader, Writer: peer})
		}
		_, err := core.Start(ctx)
		require.NoError(t, err)
		defer core.Stop(ctx)
		session, err := core.Open(ctx, agent.OpenOptions{Cwd: "/test", Tools: agent.ToolOptions{DisableSubagents: true}})
		require.NoError(t, err)
		defer session.Close(ctx)
		run(t, ctx, peer, session)
	})
}

type interruptResult struct {
	receipt agent.InterruptReceipt
	err     error
}

func requestInterrupt(ctx context.Context, session agent.Session, once bool) <-chan interruptResult {
	done := make(chan interruptResult, 1)
	go func() {
		receipt, err := session.Interrupt(ctx, agent.InterruptOptions{OncePerTarget: once})
		done <- interruptResult{receipt, err}
	}()
	synctest.Wait()
	return done
}

func interruptReply(t *testing.T, done <-chan interruptResult, expected agent.InterruptReceipt, code agent.ErrorCode) error {
	t.Helper()
	synctest.Wait()
	require.Len(t, done, 1)
	got := <-done
	require.Equal(t, expected, got.receipt)
	require.Equal(t, code, agent.CodeOf(got.err))
	if code == "" {
		require.NoError(t, got.err)
	}
	return got.err
}

func codexAcknowledged() agent.InterruptReceipt {
	return agent.InterruptReceipt{
		Target: "T3", Result: agent.InterruptAcknowledged,
		Acceptance: agent.Acceptance{Sent: new(true), NativeAccepted: new(true)},
	}
}

func TestFormalInterruptCodexUnconfirmed(t *testing.T) {
	withInterruptPeer(t, func(t *testing.T, ctx context.Context, peer *interruptPeer, session agent.Session) {
		peer.send(t, startT3)
		peer.unconfirmed = true
		unknown := agent.InterruptReceipt{Target: "T3"}
		first := interruptReply(t, requestInterrupt(ctx, session, true), unknown, agent.ErrorOutcomeUnknown)
		require.Len(t, peer.controls, 1)
		peer.unconfirmed = false
		repeated := requestInterrupt(ctx, session, true)
		require.Len(t, peer.controls, 1, "unconfirmed write was dispatched again")
		require.Same(t, first, interruptReply(t, repeated, unknown, agent.ErrorOutcomeUnknown))
	})
}

func TestFormalInterruptCodexWaiters(t *testing.T) {
	withInterruptPeer(t, func(t *testing.T, ctx context.Context, peer *interruptPeer, session agent.Session) {
		peer.send(t, startT3)
		owner := requestInterrupt(ctx, session, true)
		wait, cancel := context.WithCancel(ctx)
		defer cancel()
		canceled := requestInterrupt(wait, session, true)
		remaining := requestInterrupt(ctx, session, true)
		require.Len(t, peer.controls, 1)
		require.Empty(t, canceled)
		cancel()
		err := interruptReply(t, canceled, agent.InterruptReceipt{Target: "T3"}, agent.ErrorOutcomeUnknown)
		require.ErrorIs(t, err, context.Canceled)
		require.Empty(t, remaining, "canceling one waiter settled another")
		require.Empty(t, owner)
		peer.send(t, `{"id":`+peer.controls[0]+`,"error":{"code":-32602,"message":"refused"}}`)
		rejected := agent.InterruptReceipt{Target: "T3", Acceptance: agent.Acceptance{Sent: new(true), NativeAccepted: new(false)}}
		first := interruptReply(t, owner, rejected, agent.ErrorNativeRejected)
		require.Same(t, first, interruptReply(t, remaining, rejected, agent.ErrorNativeRejected))
		require.Same(t, first, interruptReply(t, requestInterrupt(ctx, session, true), rejected, agent.ErrorNativeRejected))
		require.Len(t, peer.controls, 1)
	})
}

func TestFormalInterruptCodexRetry(t *testing.T) {
	withInterruptPeer(t, func(t *testing.T, ctx context.Context, peer *interruptPeer, session agent.Session) {
		peer.send(t, startT3)
		stopped, stop := context.WithCancel(ctx)
		stop()
		receipt, err := session.Interrupt(stopped, agent.InterruptOptions{OncePerTarget: true})
		require.ErrorIs(t, err, context.Canceled)
		require.Equal(t, agent.InterruptReceipt{Target: "T3", Acceptance: agent.Acceptance{Sent: new(false)}}, receipt)
		require.Empty(t, peer.controls)
		retry := requestInterrupt(ctx, session, true)
		require.Len(t, peer.controls, 1, "explicitly unsent request blocked retry")
		peer.send(t, `{"id":`+peer.controls[0]+`,"result":{}}`)
		interruptReply(t, retry, codexAcknowledged(), "")
		for count := range 2 {
			independent := requestInterrupt(ctx, session, false)
			require.Len(t, peer.controls, count+2)
			peer.send(t, `{"id":`+peer.controls[count+1]+`,"result":{}}`)
			interruptReply(t, independent, codexAcknowledged(), "")
		}
		interruptReply(t, requestInterrupt(ctx, session, true), codexAcknowledged(), "")
		require.Len(t, peer.controls, 3)
	})
}

func (peer *interruptPeer) submit(t *testing.T, ctx context.Context, session agent.Session, beforeResponse func()) {
	t.Helper()
	type submission struct {
		receipt agent.InputReceipt
		err     error
	}
	done := make(chan submission, 1)
	peer.start = ""
	go func() {
		input := agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "run"}}}}
		receipt, err := session.StartOrSteer(ctx, input)
		done <- submission{receipt, err}
	}()
	synctest.Wait()
	require.NotEmpty(t, peer.start)
	if beforeResponse != nil {
		beforeResponse()
	}
	peer.send(t, `{"id":`+peer.start+`,"result":{"turn":{"id":"T3","items":[],"status":"inProgress"}}}`)
	require.Len(t, done, 1)
	got := <-done
	require.NoError(t, got.err)
	require.Equal(t, "T3", got.receipt.WorkID)
}

func TestFormalInterruptCodexReplacement(t *testing.T) {
	withInterruptPeer(t, func(t *testing.T, ctx context.Context, peer *interruptPeer, session agent.Session) {
		peer.send(t, startT3)
		old := requestInterrupt(ctx, session, true)
		require.Len(t, peer.controls, 1)
		peer.send(t, endT3)
		peer.submit(t, ctx, session, nil)
		current := requestInterrupt(ctx, session, true)
		require.Len(t, peer.controls, 2, "same ID suppressed new work")
		require.NotEqual(t, peer.controls[0], peer.controls[1])
		peer.send(t, `{"id":`+peer.controls[1]+`,"error":{"code":-32602,"message":"second"}}`)
		rejected := agent.InterruptReceipt{Target: "T3", Acceptance: agent.Acceptance{Sent: new(true), NativeAccepted: new(false)}}
		first := interruptReply(t, current, rejected, agent.ErrorNativeRejected)
		require.Empty(t, old)
		peer.send(t, `{"id":`+peer.controls[0]+`,"result":{}}`)
		interruptReply(t, old, codexAcknowledged(), "")
		repeated := requestInterrupt(ctx, session, true)
		require.Len(t, repeated, 1)
		got := <-repeated
		require.Equal(t, rejected, got.receipt, "late reply replaced current evidence")
		require.Same(t, first, got.err)
		require.Len(t, peer.controls, 2)
	})
}

type interruptDeadlineGate struct {
	context.Context
	pause func()
}

func (gate interruptDeadlineGate) Deadline() (time.Time, bool) {
	gate.pause()
	return gate.Context.Deadline()
}

func TestFormalInterruptCodexRegisteredReplacement(t *testing.T) {
	withInterruptPeer(t, func(t *testing.T, ctx context.Context, peer *interruptPeer, session agent.Session) {
		peer.send(t, startT3)
		old := requestInterrupt(ctx, session, true)
		require.Len(t, peer.controls, 1)
		peer.send(t, endT3)
		peer.submit(t, ctx, session, nil)

		resume := make(chan struct{})
		release := sync.OnceFunc(func() { close(resume) })
		defer release()
		entered := false
		gate := interruptDeadlineGate{ctx, sync.OnceFunc(func() {
			entered = true
			select {
			case <-resume:
			case <-ctx.Done():
			}
		})}
		current := requestInterrupt(gate, session, true)
		require.True(t, entered)
		require.Len(t, peer.controls, 1)
		peer.send(t, `{"id":`+peer.controls[0]+`,"result":{}}`)
		interruptReply(t, old, codexAcknowledged(), "")
		repeated := requestInterrupt(ctx, session, true)
		require.Len(t, peer.controls, 1)
		require.Empty(t, current)
		if len(repeated) != 0 {
			interruptReply(t, repeated, codexAcknowledged(), "")
			t.Fatal("late acknowledgement reused before replacement dispatch")
		}

		release()
		synctest.Wait()
		require.Len(t, peer.controls, 2)
		require.NotEqual(t, peer.controls[0], peer.controls[1])
		peer.send(t, `{"id":`+peer.controls[1]+`,"error":{"code":-32602,"message":"second"}}`)
		rejected := agent.InterruptReceipt{Target: "T3", Acceptance: agent.Acceptance{Sent: new(true), NativeAccepted: new(false)}}
		first := interruptReply(t, current, rejected, agent.ErrorNativeRejected)
		require.Same(t, first, interruptReply(t, repeated, rejected, agent.ErrorNativeRejected))
		require.Len(t, peer.controls, 2)
	})
}

func TestFormalInterruptCodexPendingReplacement(t *testing.T) {
	withInterruptPeer(t, func(t *testing.T, ctx context.Context, peer *interruptPeer, session agent.Session) {
		peer.send(t, startT3)
		old := requestInterrupt(ctx, session, true)
		require.Len(t, peer.controls, 1)
		peer.send(t, endT3)
		peer.submit(t, ctx, session, nil)
		current := requestInterrupt(ctx, session, true)
		require.Len(t, peer.controls, 2, "same ID suppressed new work")
		peer.send(t, `{"id":`+peer.controls[0]+`,"result":{}}`)
		interruptReply(t, old, codexAcknowledged(), "")
		repeated := requestInterrupt(ctx, session, true)
		require.Empty(t, repeated, "late reply replaced pending request")
		peer.send(t, `{"id":`+peer.controls[1]+`,"error":{"code":-32602,"message":"second"}}`)
		rejected := agent.InterruptReceipt{Target: "T3", Acceptance: agent.Acceptance{Sent: new(true), NativeAccepted: new(false)}}
		first := interruptReply(t, current, rejected, agent.ErrorNativeRejected)
		require.Same(t, first, interruptReply(t, repeated, rejected, agent.ErrorNativeRejected))
		require.Len(t, peer.controls, 2)
	})
}

func TestFormalInterruptCodexApproval(t *testing.T) {
	withInterruptPeer(t, func(t *testing.T, ctx context.Context, peer *interruptPeer, session agent.Session) {
		peer.submit(t, ctx, session, func() {
			peer.send(t, `{"id":"ask","method":"item/commandExecution/requestApproval","params":{"threadId":"1","turnId":"T3","itemId":"cmd","startedAtMs":1700000200000,"command":"echo hello","cwd":"/test","availableDecisions":["accept","decline"]}}`)
			pending, err := session.(agent.PendingInteractionReader).PendingInteractions()
			require.NoError(t, err)
			require.Len(t, pending, 1)
			first := requestInterrupt(ctx, session, true)
			require.Len(t, peer.controls, 1)
			peer.send(t, `{"id":`+peer.controls[0]+`,"result":{}}`)
			interruptReply(t, first, codexAcknowledged(), "")
		})
		interruptReply(t, requestInterrupt(ctx, session, true), codexAcknowledged(), "")
		peer.send(t, `{"method":"serverRequest/resolved","params":{"threadId":"1","requestId":"ask"}}`)
		peer.submit(t, ctx, session, nil)
		interruptReply(t, requestInterrupt(ctx, session, true), codexAcknowledged(), "")
		require.Len(t, peer.controls, 1)
	})
}

func TestFormalInterruptCodexRecovery(t *testing.T) {
	withCheckpoint(t, func(t *testing.T, test *checkpointRun) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		peer, next := &test.peers[0], &test.peers[1]
		peer.holdInterrupt = true
		peer.notifyLifecycle(t, startT3)
		owner := requestInterrupt(ctx, test.session, true)
		require.Len(t, peer.inputs, 1)
		require.Equal(t, "turn/interrupt", (<-peer.inputs).Method)
		require.NoError(t, peer.replies.Close())
		unknown := agent.InterruptReceipt{Target: "T3", Acceptance: agent.Acceptance{Sent: new(true)}}
		first := interruptReply(t, owner, unknown, agent.ErrorOutcomeUnknown)
		require.Same(t, first, interruptReply(t, requestInterrupt(ctx, test.session, true), unknown, agent.ErrorOutcomeUnknown))
		blocked := agent.InterruptReceipt{Acceptance: agent.Acceptance{Sent: new(false)}}
		interruptReply(t, requestInterrupt(ctx, test.session, false), blocked, agent.ErrorUnavailable)
		next.resumeActive(t, `{"data":[{"id":"T3","status":"inProgress","items":[]}]}`)
		require.Same(t, first, interruptReply(t, requestInterrupt(ctx, test.session, true), unknown, agent.ErrorOutcomeUnknown))
		require.Empty(t, next.inputs)
		require.NoError(t, test.session.Close(ctx))
		interruptReply(t, requestInterrupt(ctx, test.session, false), blocked, agent.ErrorClosed)
		require.Same(t, first, interruptReply(t, requestInterrupt(ctx, test.session, true), unknown, agent.ErrorOutcomeUnknown))
		require.Empty(t, next.inputs)
	})
}
