package agentcodex_test

import (
	"bytes"
	"context"
	"io"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/codex"
)

type ledgerAnswerWriter struct {
	io.WriteCloser
	received atomic.Int32
}

func (writer *ledgerAnswerWriter) Write(data []byte) (int, error) {
	written, err := writer.WriteCloser.Write(data)
	if err == nil && written == len(data) && bytes.Contains(data, []byte(`"id":"approval-1"`)) {
		writer.received.Add(1)
	}
	return written, err
}

func TestFormalInteractionLedgerCodexRetry(t *testing.T) {
	replayCodexLedger(t, false)
}

func TestFormalInteractionLedgerCodexUnknown(t *testing.T) {
	replayCodexLedger(t, true)
}

func replayCodexLedger(t *testing.T, resolveBeforeReceipt bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const frame = `{"id":"approval-1","result":{"decision":"accept"}}`
	frames := interactionSessionFrames(
		commandApprovalRequest("approval-1"),
		">"+frame,
		`<{"method":"serverRequest/resolved","params":{"threadId":"root-a","requestId":"approval-1"}}`,
	)
	frames = append(frames, codexCloseFrames(94, "root-a")...)
	var notification *gatedFrameReader
	var writer *matchingAnswerWriter
	var peer ledgerAnswerWriter
	session, stream := openControlledInteractionSession(t, ctx, frames, testStreamWrappers{
		reader: func(reader io.ReadCloser) io.ReadCloser {
			notification = newGatedFrameReader(reader, []byte("serverRequest/resolved"))
			return notification
		},
		writer: func(inner io.WriteCloser) io.WriteCloser {
			peer.WriteCloser = inner
			writer = newMatchingAnswerWriter(&peer, []byte(frame))
			return writer
		},
	})
	defer writer.releaseOnce()
	defer notification.releaseOnce()
	submitInteractionTurn(t, ctx, session)
	require.Equal(t, agent.StateRunning, nextState(t, ctx, stream))
	require.Equal(t, agent.StateRequiresAction, nextState(t, ctx, stream))
	ref := nextInteractionRequested(t, ctx, stream).Interaction
	answer := agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "allow-once"}
	_, err := session.Answer(ctx, ref, agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "absent"})
	require.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
	require.Len(t, pendingInteractionEvents(t, session), 1)

	type response struct {
		receipt agent.InteractionReceipt
		err     error
	}
	results := make(chan response, 1)
	submit := func(call context.Context) {
		receipt, failure := session.Answer(call, ref, answer)
		results <- response{receipt, failure}
	}
	await := func() response {
		select {
		case result := <-results:
			return result
		case <-ctx.Done():
			t.Fatal("answer did not return")
			return response{}
		}
	}
	if !resolveBeforeReceipt {
		beforeWrite, stop := context.WithCancel(ctx)
		defer stop()
		gate := newAnswerDeadlineGate(beforeWrite)
		defer gate.release()
		go submit(gate)
		awaitSignal(t, gate.entered, "admission")
		stop()
		gate.release()
		unsent := await()
		var failure *codex.AnswerError
		require.ErrorAs(t, unsent.err, &failure)
		require.Equal(t, codex.NotSent, failure.Dispatch)
		require.Equal(t, new(false), unsent.receipt.Acceptance.Sent)
		require.Zero(t, peer.received.Load())
		require.Len(t, pendingInteractionEvents(t, session), 1)
	}
	go submit(ctx)
	awaitSignal(t, writer.entered, "delivered answer")
	awaitSignal(t, notification.entered, "peer confirmation")
	require.Empty(t, pendingInteractionEvents(t, session))
	go submit(ctx)
	require.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(await().err))
	want := agent.InteractionClosedPayload{Interaction: ref, Outcome: agent.InteractionAnswered, Reason: "native_resolved"}
	if resolveBeforeReceipt {
		notification.releaseOnce()
		result := await()
		require.ErrorIs(t, result.err, codex.ErrRequestResolved)
		require.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(result.err))
		require.Nil(t, result.receipt.Acceptance.Sent)
		want.Outcome, want.Reason = agent.InteractionFailed, "answer_outcome_unknown"
	} else {
		writer.releaseOnce()
		result := await()
		require.NoError(t, result.err)
		require.Equal(t, new(true), result.receipt.Acceptance.Sent)
		notification.releaseOnce()
	}
	closed := nextInteractionClosed(t, ctx, stream)
	require.Equal(t, want, closed)
	require.Equal(t, agent.StateRunning, nextState(t, ctx, stream))
	_, err = session.Answer(ctx, ref, answer)
	require.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
	require.Equal(t, "invalid_interaction_ref", errorReason(t, err))
	writer.releaseOnce()
	require.NoError(t, session.Close(ctx))
	_, err = stream.Next(ctx)
	require.ErrorIs(t, err, io.EOF)
	assert.Equal(t, int32(1), peer.received.Load())
	t.Logf("peer received=%d closures=1 result=%+v", peer.received.Load(), closed)
}

func TestFormalInteractionLedgerCodexRemoved(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	frames := interactionSessionFrames(
		commandApprovalRequest("approval-1"),
		`<{"method":"serverRequest/resolved","params":{"threadId":"root-a","requestId":"approval-1"}}`,
	)
	frames = append(frames, codexCloseFrames(94, "root-a")...)
	var notification *gatedFrameReader
	var peer ledgerAnswerWriter
	session, stream := openControlledInteractionSession(t, ctx, frames, testStreamWrappers{
		reader: func(reader io.ReadCloser) io.ReadCloser {
			notification = newGatedFrameReader(reader, []byte("serverRequest/resolved"))
			return notification
		},
		writer: func(inner io.WriteCloser) io.WriteCloser {
			peer.WriteCloser = inner
			return &peer
		},
	})
	defer notification.releaseOnce()
	submitInteractionTurn(t, ctx, session)
	require.Equal(t, agent.StateRunning, nextState(t, ctx, stream))
	require.Equal(t, agent.StateRequiresAction, nextState(t, ctx, stream))
	ref := nextInteractionRequested(t, ctx, stream).Interaction
	answer := agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "allow-once"}
	beforeWrite := newAnswerDeadlineGate(ctx)
	defer beforeWrite.release()
	result := make(chan error, 1)
	go func() {
		_, err := session.Answer(beforeWrite, ref, answer)
		result <- err
	}()
	awaitSignal(t, beforeWrite.entered, "pre-write admission")
	awaitSignal(t, notification.entered, "native resolution")
	notification.releaseOnce()
	removed := make(chan error, 1)
	go func() {
		for {
			_, err := session.Answer(ctx, ref, answer)
			if agent.CodeOf(err) != agent.ErrorFailedPrecondition || ctx.Err() != nil {
				removed <- err
				return
			}
			runtime.Gosched()
		}
	}()
	select {
	case err := <-removed:
		require.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
		require.Equal(t, "invalid_interaction_ref", errorReason(t, err))
	case <-ctx.Done():
		t.Fatal("reference remained registered while Resolve waited")
	}
	beforeWrite.release()
	select {
	case err := <-result:
		var failure *codex.AnswerError
		require.ErrorAs(t, err, &failure)
		require.Equal(t, codex.NotSent, failure.Dispatch)
		require.ErrorIs(t, err, codex.ErrRequestResolved)
	case <-ctx.Done():
		t.Fatal("non-delivery did not return")
	}
	closed := nextInteractionClosed(t, ctx, stream)
	require.Equal(t, agent.InteractionClosedPayload{
		Interaction: ref, Outcome: agent.InteractionCancelled, Reason: "native_resolved",
	}, closed)
	require.Equal(t, agent.StateRunning, nextState(t, ctx, stream))
	_, err := session.Answer(ctx, ref, answer)
	require.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
	require.NoError(t, session.Close(ctx))
	_, err = stream.Next(ctx)
	require.ErrorIs(t, err, io.EOF)
	assert.Zero(t, peer.received.Load())
	t.Logf("peer received=%d closures=1 result=%+v", peer.received.Load(), closed)
}
