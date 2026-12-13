package agentclaude_test

import (
	"context"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

func withClaudeInterrupt(t *testing.T, run func(*testing.T, context.Context, *dynamicToolsPeer, agent.Session, agent.EventStream, string)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		peer, session, stream := openContextPeer(t, ctx)
		peer.reply(expectContextSummary(t, peer).RequestID, `{}`)
		input := submitContextInput(t, ctx, peer, session)
		run(t, ctx, peer, session, stream, input.Submission)
	})
}

func claudeInterruptReply(t *testing.T, done <-chan claudeInterruptOutcome, expected agent.InterruptReceipt, code agent.ErrorCode) error {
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

func TestFormalInterruptClaudeWaiters(t *testing.T) {
	withClaudeInterrupt(t, func(t *testing.T, ctx context.Context, peer *dynamicToolsPeer, session agent.Session, _ agent.EventStream, target string) {
		options := agent.InterruptOptions{OncePerTarget: true}
		owner := interruptWithOptions(ctx, session, options)
		request := peer.expectControl("interrupt")
		wait, cancel := context.WithCancel(ctx)
		defer cancel()
		canceled := interruptWithOptions(wait, session, options)
		remaining := interruptWithOptions(ctx, session, options)
		synctest.Wait()
		require.Empty(t, canceled)
		cancel()
		err := claudeInterruptReply(t, canceled, agent.InterruptReceipt{Target: target}, agent.ErrorOutcomeUnknown)
		require.ErrorIs(t, err, context.Canceled)
		require.Empty(t, remaining, "canceling one waiter settled another")
		require.Empty(t, owner)
		peer.send(`{"type":"control_response","response":{"subtype":"error","request_id":%q,"error":"denied"}}`, request.RequestID)
		rejected := agent.InterruptReceipt{Target: target, Acceptance: agent.Acceptance{Sent: new(true), NativeAccepted: new(false)}}
		first := claudeInterruptReply(t, owner, rejected, agent.ErrorNativeRejected)
		require.Same(t, first, claudeInterruptReply(t, remaining, rejected, agent.ErrorNativeRejected))
		steer := submitContextInput(t, ctx, peer, session)
		require.NotEqual(t, target, steer.Submission)
		require.Equal(t, target, steer.WorkID)
		repeated := interruptWithOptions(ctx, session, options)
		require.Same(t, first, claudeInterruptReply(t, repeated, rejected, agent.ErrorNativeRejected))
	})
}

func TestFormalInterruptClaudeReplacement(t *testing.T) {
	withClaudeInterrupt(t, func(t *testing.T, ctx context.Context, peer *dynamicToolsPeer, session agent.Session, stream agent.EventStream, target string) {
		options := agent.InterruptOptions{OncePerTarget: true}
		old := interruptWithOptions(ctx, session, options)
		request := peer.expectControl("interrupt")
		peer.send(`{"type":"system","subtype":"session_state_changed","session_id":%q,"state":"idle"}`, session.ID())
		require.Equal(t, agent.StateIdle, nextStateValue(t, ctx, stream))
		next := submitContextInput(t, ctx, peer, session)
		require.NotEqual(t, target, next.Submission)
		control, stop := context.WithCancel(ctx)
		defer stop()
		current := interruptWithOptions(control, session, options)
		second := peer.expectControl("interrupt")
		require.NotEqual(t, request.RequestID, second.RequestID)
		synctest.Wait()
		stop()
		unknown := agent.InterruptReceipt{Target: next.Submission, Acceptance: agent.Acceptance{Sent: new(true)}}
		first := claudeInterruptReply(t, current, unknown, agent.ErrorOutcomeUnknown)
		require.Empty(t, old)
		peer.reply(request.RequestID, `{}`)
		claudeInterruptReply(t, old, acknowledgedInterrupt(target), "")
		repeated := interruptWithOptions(ctx, session, options)
		require.Same(t, first, claudeInterruptReply(t, repeated, unknown, agent.ErrorOutcomeUnknown))
	})
}

func TestFormalInterruptClaudeRetired(t *testing.T) {
	withClaudeInterrupt(t, func(t *testing.T, ctx context.Context, peer *dynamicToolsPeer, session agent.Session, stream agent.EventStream, target string) {
		release := holdClaudeWriter(t, ctx, peer, session)
		options := agent.InterruptOptions{OncePerTarget: true}
		old := interruptWithOptions(ctx, session, options)
		synctest.Wait()
		require.Empty(t, old)
		peer.send(`{"type":"system","subtype":"session_state_changed","session_id":%q,"state":"idle"}`, session.ID())
		require.Equal(t, agent.StateIdle, nextStateValue(t, ctx, stream))
		release()
		unsent := agent.InterruptReceipt{Target: target, Acceptance: agent.Acceptance{Sent: new(false)}}
		claudeInterruptReply(t, old, unsent, agent.ErrorFailedPrecondition)
		none := agent.InterruptReceipt{Result: agent.InterruptNoActiveWork, Acceptance: agent.Acceptance{Sent: new(false)}}
		claudeInterruptReply(t, interruptWithOptions(ctx, session, options), none, "")
		next := submitContextInput(t, ctx, peer, session)
		require.NotEqual(t, target, next.Submission)
	})
}

func TestFormalInterruptClaudeUnconfirmed(t *testing.T) {
	withClaudeInterrupt(t, func(t *testing.T, ctx context.Context, peer *dynamicToolsPeer, session agent.Session, _ agent.EventStream, target string) {
		control, stop := context.WithCancel(ctx)
		defer stop()
		options := agent.InterruptOptions{OncePerTarget: true}
		pending := interruptWithOptions(control, session, options)
		synctest.Wait()
		require.Empty(t, pending)
		stop()
		unknown := agent.InterruptReceipt{Target: target}
		first := claudeInterruptReply(t, pending, unknown, agent.ErrorOutcomeUnknown)
		_, err := peer.read.ReadByte()
		require.ErrorIs(t, err, io.EOF)
		repeated := interruptWithOptions(ctx, session, options)
		require.Same(t, first, claudeInterruptReply(t, repeated, unknown, agent.ErrorOutcomeUnknown))
	})
}

func TestFormalInterruptClaudeRetry(t *testing.T) {
	withClaudeInterrupt(t, func(t *testing.T, ctx context.Context, peer *dynamicToolsPeer, session agent.Session, _ agent.EventStream, target string) {
		options := agent.InterruptOptions{OncePerTarget: true}
		canceled, stop := context.WithCancel(ctx)
		stop()
		receipt, err := session.Interrupt(canceled, options)
		require.ErrorIs(t, err, context.Canceled)
		require.Equal(t, agent.InterruptReceipt{Target: target, Acceptance: agent.Acceptance{Sent: new(false)}}, receipt)
		var previous string
		for _, once := range []bool{true, false, false} {
			current := interruptWithOptions(ctx, session, agent.InterruptOptions{OncePerTarget: once})
			synctest.Wait()
			require.Empty(t, current, "expected independent dispatch")
			request := peer.expectControl("interrupt")
			require.NotEqual(t, previous, request.RequestID)
			previous = request.RequestID
			peer.reply(request.RequestID, `{}`)
			claudeInterruptReply(t, current, acknowledgedInterrupt(target), "")
		}
		claudeInterruptReply(t, interruptWithOptions(ctx, session, options), acknowledgedInterrupt(target), "")
	})
}
