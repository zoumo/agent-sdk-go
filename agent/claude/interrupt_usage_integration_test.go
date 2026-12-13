package agentclaude_test

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

func TestClaudeUnsentInterruptPreservesTurnUsageAndSampling(t *testing.T) {
	for _, scenario := range []struct {
		name   string
		queued bool
	}{
		{name: "precanceled"},
		{name: "canceled waiting for writer", queued: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				peer, session, stream := openContextPeer(t, ctx)
				sample := expectContextSummary(t, peer)
				input := submitContextInput(t, ctx, peer, session)

				interruptCtx, stopInterrupt := context.WithCancel(ctx)
				defer stopInterrupt()
				var releaseWriter func()
				if scenario.queued {
					releaseWriter = holdClaudeWriter(t, ctx, peer, session)
				} else {
					stopInterrupt()
				}
				interrupted := interruptClaudeAsync(interruptCtx, session)
				if scenario.queued {
					synctest.Wait()
					require.Empty(t, interrupted)
					stopInterrupt()
				}
				outcome := <-interrupted
				require.ErrorIs(t, outcome.err, context.Canceled)
				assert.NotEqual(t, agent.ErrorOutcomeUnknown, agent.CodeOf(outcome.err))
				assert.Equal(t, agent.InterruptReceipt{Target: input.Submission, Acceptance: agent.Acceptance{Sent: new(false)}}, outcome.receipt)
				if releaseWriter != nil {
					releaseWriter()
				}

				peer.reply(sample.RequestID, `{"totalTokens":8}`)
				assertInterruptContextUsage(t, nextClaudeUsage(t, ctx, stream), 8)
				sendInterruptUsageResult(peer, session.ID(), input.Submission)
				assertInterruptUsage(t, nextClaudeUsage(t, ctx, stream), input.Submission)
				peer.reply(expectContextSummary(t, peer).RequestID, `{"totalTokens":14}`)
				assertInterruptContextUsage(t, nextClaudeUsage(t, ctx, stream), 14)
			})
		})
	}
}

func TestClaudeInterruptWriteAdmissionSuppressesOriginalTurnBeforeControlResponse(t *testing.T) {
	for _, response := range []string{"acknowledged", "rejected", "unknown"} {
		t.Run(response, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				peer, session, stream := openContextPeer(t, ctx)
				sample := expectContextSummary(t, peer)
				input := submitContextInput(t, ctx, peer, session)

				interruptCtx, stopInterrupt := context.WithCancel(ctx)
				defer stopInterrupt()
				interrupted := interruptClaudeAsync(interruptCtx, session)
				synctest.Wait()
				require.Empty(t, interrupted)
				peer.reply(sample.RequestID, `{"totalTokens":8}`)
				peer.send(`{"type":"system","subtype":"session_state_changed","session_id":%q,"state":"running"}`, session.ID())
				require.Equal(t, agent.StateRunning, nextStateValue(t, ctx, stream))
				sendInterruptUsageResult(peer, session.ID(), input.Submission)
				assertInterruptUsage(t, nextClaudeUsage(t, ctx, stream), "")
				require.Empty(t, interrupted)

				request := peer.expectControl("interrupt")
				synctest.Wait()
				switch response {
				case "acknowledged":
					peer.reply(request.RequestID, `{}`)
					outcome := <-interrupted
					require.NoError(t, outcome.err)
					assert.Equal(t, acknowledgedInterrupt(input.Submission), outcome.receipt)
				case "rejected":
					peer.send(`{"type":"control_response","response":{"subtype":"error","request_id":%q,"error":"rejected"}}`, request.RequestID)
					outcome := <-interrupted
					require.Error(t, outcome.err)
					assert.Equal(t, agent.ErrorNativeRejected, agent.CodeOf(outcome.err))
					assert.Equal(t, agent.InterruptReceipt{Target: input.Submission, Acceptance: agent.Acceptance{Sent: new(true), NativeAccepted: new(false)}}, outcome.receipt)
				case "unknown":
					stopInterrupt()
					outcome := <-interrupted
					require.ErrorIs(t, outcome.err, context.Canceled)
					assert.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(outcome.err))
					assert.Equal(t, agent.InterruptReceipt{Target: input.Submission, Acceptance: agent.Acceptance{Sent: new(true)}}, outcome.receipt)
				}
				peer.reply(expectContextSummary(t, peer).RequestID, `{"totalTokens":14}`)
				assertInterruptContextUsage(t, nextClaudeUsage(t, ctx, stream), 14)
			})
		})
	}
}

func TestClaudeLateInterruptWriteDoesNotInvalidateSettledTurnOrNextTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		peer, session, stream := openContextPeer(t, ctx)
		sample := expectContextSummary(t, peer)
		first := submitContextInput(t, ctx, peer, session)

		releaseWriter := holdClaudeWriter(t, ctx, peer, session)
		interrupted := interruptClaudeAsync(ctx, session)
		synctest.Wait()
		require.Empty(t, interrupted)
		sendInterruptUsageResult(peer, session.ID(), first.Submission)
		assertInterruptUsage(t, nextClaudeUsage(t, ctx, stream), first.Submission)

		releaseWriter()
		request := peer.expectControl("interrupt")
		peer.reply(sample.RequestID, `{"totalTokens":8}`)
		peer.reply(expectContextSummary(t, peer).RequestID, `{"totalTokens":14}`)
		assertInterruptContextUsage(t, nextClaudeUsage(t, ctx, stream), 14)
		peer.send(`{"type":"system","subtype":"session_state_changed","session_id":%q,"state":"idle"}`, session.ID())
		require.Equal(t, agent.StateIdle, nextStateValue(t, ctx, stream))

		later := submitContextInput(t, ctx, peer, session)
		peer.reply(request.RequestID, `{}`)
		outcome := <-interrupted
		require.NoError(t, outcome.err)
		assert.Equal(t, acknowledgedInterrupt(first.Submission), outcome.receipt)
		sendInterruptUsageResult(peer, session.ID(), later.Submission)
		assertInterruptUsage(t, nextClaudeUsage(t, ctx, stream), later.Submission)
		peer.reply(expectContextSummary(t, peer).RequestID, `{}`)
	})
}

func TestClaudeInterruptWriteAdmissionAfterIdleStillMarksPendingTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		peer, session, stream := openContextPeer(t, ctx)
		sample := expectContextSummary(t, peer)
		first := submitContextInput(t, ctx, peer, session)

		releaseWriter := holdClaudeWriter(t, ctx, peer, session)
		interrupted := interruptClaudeAsync(ctx, session)
		synctest.Wait()
		require.Empty(t, interrupted)
		peer.send(`{"type":"system","subtype":"session_state_changed","session_id":%q,"state":"idle"}`, session.ID())
		require.Equal(t, agent.StateIdle, nextStateValue(t, ctx, stream))

		releaseWriter()
		request := peer.expectControl("interrupt")
		later := submitContextInput(t, ctx, peer, session)
		peer.reply(sample.RequestID, `{"totalTokens":8}`)
		assertInterruptContextUsage(t, nextClaudeUsage(t, ctx, stream), 8)

		sendInterruptUsageResult(peer, session.ID(), first.Submission)
		assertInterruptUsage(t, nextClaudeUsage(t, ctx, stream), "")
		afterFirst := expectContextSummary(t, peer)
		sendInterruptUsageResult(peer, session.ID(), later.Submission)
		assertInterruptUsage(t, nextClaudeUsage(t, ctx, stream), later.Submission)

		peer.reply(request.RequestID, `{}`)
		outcome := <-interrupted
		require.NoError(t, outcome.err)
		assert.Equal(t, acknowledgedInterrupt(first.Submission), outcome.receipt)
		peer.reply(afterFirst.RequestID, `{}`)
		peer.reply(expectContextSummary(t, peer).RequestID, `{"totalTokens":14}`)
		assertInterruptContextUsage(t, nextClaudeUsage(t, ctx, stream), 14)
	})
}

func TestClaudeInterruptWriteAdmissionPreservesIndependentlySettledSteerUsage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		peer, session, stream := openContextPeer(t, ctx)
		sample := expectContextSummary(t, peer)
		first := submitContextInput(t, ctx, peer, session)
		steer := submitContextInput(t, ctx, peer, session)

		interrupted := interruptClaudeAsync(ctx, session)
		request := peer.expectControl("interrupt")
		sendInterruptUsageResult(peer, session.ID(), first.Submission)
		assertInterruptUsage(t, nextClaudeUsage(t, ctx, stream), "")
		sendInterruptUsageResult(peer, session.ID(), steer.Submission)
		assertInterruptUsage(t, nextClaudeUsage(t, ctx, stream), steer.Submission)
		peer.reply(request.RequestID, `{}`)
		outcome := <-interrupted
		require.NoError(t, outcome.err)
		assert.Equal(t, acknowledgedInterrupt(first.Submission), outcome.receipt)
		peer.reply(sample.RequestID, `{}`)
		peer.reply(expectContextSummary(t, peer).RequestID, `{}`)
	})
}

func TestClaudeInterruptWriteAdmissionScopesMatchedBatch(t *testing.T) {
	for _, batch := range []bool{false, true} {
		name := "independent results after mismatch"
		if batch {
			name = "matched batch contains interrupted submission"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				peer, session, stream := openContextPeer(t, ctx)
				sample := expectContextSummary(t, peer)
				first := submitContextInput(t, ctx, peer, session)
				peer.send(`{"type":"system","subtype":"session_state_changed","session_id":%q,"state":"idle"}`, session.ID())
				require.Equal(t, agent.StateIdle, nextStateValue(t, ctx, stream))
				second := submitContextInput(t, ctx, peer, session)

				var interrupts [2]struct {
					requestID string
					result    <-chan claudeInterruptOutcome
				}
				for index := range interrupts {
					interrupts[index].result = interruptClaudeAsync(ctx, session)
					interrupts[index].requestID = peer.expectControl("interrupt").RequestID
				}
				const pairResult = `{"type":"result","subtype":"success","session_id":%q,"uuid":%q,"user_message_uuids":[%q,%q],
					"usage":{"input_tokens":10,"output_tokens":4,"cache_read_input_tokens":0,"cache_creation_input_tokens":0},
					"modelUsage":{"main":{"inputTokens":10,"outputTokens":4,"cacheReadInputTokens":0,"cacheCreationInputTokens":0}}}`
				sendContextFrame(peer, pairResult, session.ID(), "unmatched-result", first.Submission, "unmatched-submission")
				assertInterruptUsage(t, nextClaudeUsage(t, ctx, stream), "")
				if batch {
					sendContextFrame(peer, pairResult, session.ID(), "matched-result", first.Submission, second.Submission)
				} else {
					sendInterruptUsageResult(peer, session.ID(), first.Submission)
					assertInterruptUsage(t, nextClaudeUsage(t, ctx, stream), first.Submission)
					sendInterruptUsageResult(peer, session.ID(), second.Submission)
				}
				assertInterruptUsage(t, nextClaudeUsage(t, ctx, stream), "")
				for _, interrupt := range slices.Backward(interrupts[:]) {
					peer.reply(interrupt.requestID, `{}`)
					outcome := <-interrupt.result
					require.NoError(t, outcome.err)
					assert.Equal(t, acknowledgedInterrupt(second.Submission), outcome.receipt)
				}
				peer.reply(sample.RequestID, `{}`)
				peer.reply(expectContextSummary(t, peer).RequestID, `{}`)
			})
		})
	}
}

func acknowledgedInterrupt(target string) agent.InterruptReceipt {
	return agent.InterruptReceipt{
		Target: target, Result: agent.InterruptAcknowledged,
		Acceptance: agent.Acceptance{Sent: new(true), NativeAccepted: new(true)},
	}
}

type claudeInterruptOutcome struct {
	receipt agent.InterruptReceipt
	err     error
}

func interruptClaudeAsync(ctx context.Context, session agent.Session) <-chan claudeInterruptOutcome {
	return interruptWithOptions(ctx, session, agent.InterruptOptions{})
}

func interruptWithOptions(ctx context.Context, session agent.Session, options agent.InterruptOptions) <-chan claudeInterruptOutcome {
	outcome := make(chan claudeInterruptOutcome, 1)
	go func() {
		receipt, err := session.Interrupt(ctx, options)
		outcome <- claudeInterruptOutcome{receipt, err}
	}()
	return outcome
}

func TestClaudeInterruptOncePerTarget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		peer, session, stream := openContextPeer(t, ctx)
		peer.reply(expectContextSummary(t, peer).RequestID, `{}`)
		first := submitContextInput(t, ctx, peer, session)
		options := agent.InterruptOptions{OncePerTarget: true}
		old := interruptWithOptions(ctx, session, options)
		request := peer.expectControl("interrupt")
		joined := interruptWithOptions(ctx, session, options)
		synctest.Wait()
		require.Empty(t, joined)
		peer.send(`{"type":"system","subtype":"session_state_changed","session_id":%q,"state":"idle"}`, session.ID())
		require.Equal(t, agent.StateIdle, nextStateValue(t, ctx, stream))
		second := submitContextInput(t, ctx, peer, session)
		control, stop := context.WithCancel(ctx)
		defer stop()
		current := interruptWithOptions(control, session, options)
		peer.expectControl("interrupt")
		synctest.Wait()
		stop()
		unknown := <-current
		require.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(unknown.err))
		require.Equal(t, second.Submission, unknown.receipt.Target)
		require.Equal(t, new(true), unknown.receipt.Acceptance.Sent)
		*unknown.receipt.Acceptance.Sent = false
		var invalid context.Context
		invalidReceipt, err := session.Interrupt(invalid, options)
		require.Error(t, err)
		require.Equal(t, new(false), invalidReceipt.Acceptance.Sent)
		peer.reply(request.RequestID, `{}`)
		for _, result := range []claudeInterruptOutcome{<-old, <-joined} {
			require.NoError(t, result.err)
			require.Equal(t, acknowledgedInterrupt(first.Submission), result.receipt)
		}
		repeated, err := session.Interrupt(ctx, options)
		require.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(err))
		require.Equal(t, second.Submission, repeated.Target)
		require.Equal(t, new(true), repeated.Acceptance.Sent)
		independent := interruptClaudeAsync(ctx, session)
		peer.reply(peer.expectControl("interrupt").RequestID, `{}`)
		require.NoError(t, (<-independent).err)
	})
}

func TestClaudeInterruptOnceRetiredBeforeWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		peer, session, stream := openContextPeer(t, ctx)
		peer.reply(expectContextSummary(t, peer).RequestID, `{}`)
		first := submitContextInput(t, ctx, peer, session)
		release := holdClaudeWriter(t, ctx, peer, session)
		pending := interruptWithOptions(ctx, session, agent.InterruptOptions{OncePerTarget: true})
		synctest.Wait()
		peer.send(`{"type":"system","subtype":"session_state_changed","session_id":%q,"state":"idle"}`, session.ID())
		require.Equal(t, agent.StateIdle, nextStateValue(t, ctx, stream))
		release()
		result := <-pending
		require.Error(t, result.err)
		require.Equal(t, first.Submission, result.receipt.Target)
		require.Equal(t, new(false), result.receipt.Acceptance.Sent)
	})
}

func holdClaudeWriter(t *testing.T, ctx context.Context, peer *dynamicToolsPeer, session agent.Session) func() {
	t.Helper()
	titleSetter, ok := session.(agent.TitleSetter)
	require.True(t, ok)
	titled := make(chan error, 1)
	go func() { titled <- titleSetter.SetTitle(ctx, "hold writer") }()
	synctest.Wait()
	return func() {
		peer.reply(peer.expectControl("rename_session").RequestID, `{}`)
		require.NoError(t, <-titled)
	}
}

func sendInterruptUsageResult(peer *dynamicToolsPeer, sessionID, submission string) {
	sendContextFrame(peer, `{"type":"result","subtype":"success","session_id":%q,"uuid":%q,"user_message_uuid":%q,
		"usage":{"input_tokens":10,"output_tokens":4,"cache_read_input_tokens":0,"cache_creation_input_tokens":0},
		"modelUsage":{"main":{"inputTokens":10,"outputTokens":4,"cacheReadInputTokens":0,"cacheCreationInputTokens":0}}}`,
		sessionID, submission, submission)
}

func assertInterruptContextUsage(t *testing.T, usage agent.UsageUpdatePayload, total int64) {
	t.Helper()
	require.NotNil(t, usage.Context)
	assert.Equal(t, &total, usage.Context.UsedTokens)
}

func assertInterruptUsage(t *testing.T, usage agent.UsageUpdatePayload, submission string) {
	t.Helper()
	require.NotNil(t, usage.Totals)
	assert.Equal(t, new(int64(14)), usage.Totals.TotalTokens)
	if submission == "" {
		assert.Nil(t, usage.Turn)
	} else {
		assert.Equal(t, &agent.TurnUsagePayload{TurnID: submission, TotalTokens: 14, Coverage: agent.UsageCoverageMain}, usage.Turn)
	}
}
