package componentintegration

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/client/codex"
	"github.com/zoumo/agent-sdk-go/client/codex/types"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/codexstream"
)

type lateStartFrame struct {
	ID     codex.ID
	Method string
	Params json.RawMessage
}

type lateStartPeer struct {
	client *codex.Client
	frames <-chan lateStartFrame
	writer io.Writer
}

func newLateStartPeer(t *testing.T, limits codex.Limits) lateStartPeer {
	t.Helper()
	return newLateStartPeerWithWriter(t, limits, nil)
}

func newLateStartPeerWithWriter(t *testing.T, limits codex.Limits, wrap func(io.WriteCloser) io.WriteCloser) lateStartPeer {
	t.Helper()
	sdkReader, peerWriter := io.Pipe()
	peerReader, sdkWriter := io.Pipe()
	frames := make(chan lateStartFrame, 8)
	peerDone := make(chan error, 1)
	go func() {
		defer peerWriter.Close()
		defer peerReader.Close()
		scan := bufio.NewScanner(peerReader)
		for scan.Scan() {
			var frame lateStartFrame
			if err := json.Unmarshal(scan.Bytes(), &frame); err != nil {
				peerDone <- err
				return
			}
			if frame.Method == "initialize" {
				if _, err := fmt.Fprintf(peerWriter, "{\"id\":%s,\"result\":{\"userAgent\":\"synthetic\",\"codexHome\":\"/synthetic\",\"platformFamily\":\"unix\",\"platformOs\":\"linux\"}}\n", frame.ID); err != nil {
					peerDone <- err
					return
				}
			} else if frame.Method != "initialized" {
				select {
				case frames <- frame:
				default:
					peerDone <- errors.New("synthetic peer received too many unread frames")
					return
				}
			}
		}
		peerDone <- scan.Err()
	}()
	t.Cleanup(func() {
		_ = sdkWriter.Close()
		_ = sdkReader.Close()
		assert.NoError(t, <-peerDone)
	})
	var writer io.WriteCloser = sdkWriter
	if wrap != nil {
		writer = wrap(writer)
	}
	client, err := codexstream.NewClient(t.Context(), codexstream.Options{Limits: limits}, codexstream.Transport{
		Reader: sdkReader, Writer: writer,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		err := client.Close()
		if wrap == nil {
			assert.NoError(t, err)
		}
	})
	return lateStartPeer{client: client, frames: frames, writer: peerWriter}
}

type heldStartWrite struct {
	io.WriteCloser
	release   <-chan struct{}
	closed    chan struct{}
	closeOnce sync.Once
	writeErr  error
}

func (writer *heldStartWrite) Write(payload []byte) (int, error) {
	written, err := writer.WriteCloser.Write(payload)
	if err != nil || !bytes.Contains(payload, []byte(`"method":"thread/start"`)) {
		return written, err
	}
	select {
	case <-writer.release:
		return written, writer.writeErr
	case <-writer.closed:
		return written, io.ErrClosedPipe
	}
}

func (writer *heldStartWrite) Close() error {
	writer.closeOnce.Do(func() { close(writer.closed) })
	return writer.WriteCloser.Close()
}

func (peer lateStartPeer) next(t *testing.T, method string) lateStartFrame {
	t.Helper()
	synctest.Wait()
	select {
	case frame := <-peer.frames:
		require.Equal(t, method, frame.Method)
		return frame
	default:
		require.FailNow(t, "no frame from client", "expected %s", method)
		return lateStartFrame{}
	}
}

func (peer lateStartPeer) send(t *testing.T, line string) {
	t.Helper()
	_, err := fmt.Fprintln(peer.writer, line)
	require.NoError(t, err)
	synctest.Wait()
}

func (peer lateStartPeer) result(t *testing.T, id codex.ID, result string) {
	t.Helper()
	peer.send(t, fmt.Sprintf(`{"id":%s,"result":%s}`, id, result))
}

func syntheticThreadStartResult(id string) string {
	return fmt.Sprintf(`{"thread":{"id":%q,"sessionId":"synthetic-session","cliVersion":"0.160.1","createdAt":1,"updatedAt":1,"cwd":"/synthetic","ephemeral":true,"modelProvider":"mock","preview":"","projectId":null,"source":"appServer","status":{"type":"idle"},"turns":[]},"approvalPolicy":"never","approvalsReviewer":"user","cwd":"/synthetic","model":"fake","modelProvider":"mock","sandbox":{"type":"readOnly"}}`, id)
}

type lateStartOpen struct {
	session *codex.Session
	err     error
}

func (peer lateStartPeer) open(ctx context.Context) <-chan lateStartOpen {
	result := make(chan lateStartOpen, 1)
	go func() {
		session, err := codex.Open(ctx, codex.SessionOptions{Client: peer.client})
		result <- lateStartOpen{session: session, err: err}
	}()
	return result
}

func (peer lateStartPeer) cancelOpen(t *testing.T) lateStartFrame {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	opening := peer.open(ctx)
	start := peer.next(t, "thread/start")
	cancel()
	synctest.Wait()
	select {
	case got := <-opening:
		require.Nil(t, got.session)
		callError(t, got.err, codex.OutcomeUnknown, context.Canceled)
		var call *codex.CallError
		require.ErrorAs(t, got.err, &call)
		require.Equal(t, start.ID, call.ID)
	default:
		require.FailNow(t, "canceled Open did not return before peer replied")
	}
	return start
}

func (peer lateStartPeer) startSession(t *testing.T, id string) *codex.Session {
	t.Helper()
	opening := peer.open(t.Context())
	start := peer.next(t, "thread/start")
	peer.result(t, start.ID, syntheticThreadStartResult(id))
	got := <-opening
	require.NoError(t, got.err)
	t.Cleanup(func() {
		assert.NoError(t, peer.client.Close())
		assert.NoError(t, got.session.Abort())
	})
	require.Equal(t, id, got.session.ThreadID())
	return got.session
}

func (peer lateStartPeer) list(t *testing.T) {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		_, err := peer.client.ListThreads(t.Context(), types.ThreadListParams{})
		done <- err
	}()
	frame := peer.next(t, "thread/list")
	peer.result(t, frame.ID, `{"data":[],"nextCursor":null,"backwardsCursor":null}`)
	require.NoError(t, <-done)
}

func TestSharedOpenCleansUpLateStartWithoutBlockingOtherCalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer := newLateStartPeer(t, codex.Limits{PendingCalls: 2, ShutdownTimeout: time.Second})
		active := peer.startSession(t, "active")

		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		opening := peer.open(ctx)
		start := peer.next(t, "thread/start")
		time.Sleep(50 * time.Millisecond)
		synctest.Wait()
		select {
		case got := <-opening:
			require.Nil(t, got.session)
			var call *codex.CallError
			require.ErrorAs(t, got.err, &call)
			assert.Equal(t, start.ID, call.ID)
			assert.Equal(t, "thread/start", call.Method)
			assert.Equal(t, codex.OutcomeUnknown, call.Dispatch)
			assert.ErrorIs(t, got.err, context.DeadlineExceeded)
		default:
			require.FailNow(t, "Open must return on its deadline before any late reply")
		}

		peer.send(t, `{"method":"thread/started","params":{"thread":{"id":"late"}}}`)
		require.Empty(t, peer.frames, "a notification is not a correlated start response")
		peer.result(t, start.ID, syntheticThreadStartResult("late"))
		cleanup := peer.next(t, "thread/unsubscribe")
		require.JSONEq(t, `{"threadId":"late"}`, string(cleanup.Params))
		require.NotEqual(t, start.ID, cleanup.ID)
		_, err := peer.client.UnsubscribeThread(t.Context(), types.ThreadUnsubscribeParams{ThreadID: "late"})
		callError(t, err, codex.NotSent, codex.ErrOwnershipConflict)
		peer.list(t)
		peer.send(t, `{"method":"future/update","params":{"threadId":"active"}}`)
		event, err := active.Receive(t.Context())
		require.NoError(t, err)
		require.Equal(t, "active", event.Source.ThreadID)
		peer.result(t, cleanup.ID, `{"status":"unsubscribed"}`)
		peer.result(t, start.ID, syntheticThreadStartResult("late"))
		require.Empty(t, peer.frames, "the canceled start permits at most one cleanup call")
		peer.startSession(t, "late")
		require.NoError(t, peer.client.Err())
		require.NoError(t, active.Err())
	})
}

func TestSharedOpenCancellationDoesNotAbortDispatchedWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		peer := newLateStartPeerWithWriter(t, codex.Limits{PendingCalls: 1}, func(writer io.WriteCloser) io.WriteCloser {
			return &heldStartWrite{WriteCloser: writer, release: release, closed: make(chan struct{})}
		})
		start := peer.cancelOpen(t)
		require.NoError(t, peer.client.Err(), "Open canceled after the peer received the complete frame")

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		queued := peer.open(ctx)
		synctest.Wait()
		cancel()
		synctest.Wait()
		got := <-queued
		require.Nil(t, got.session)
		callError(t, got.err, codex.NotSent, context.Canceled)

		peer.result(t, start.ID, syntheticThreadStartResult("late"))
		require.Empty(t, peer.frames, "the connection writer must complete the first write")
		close(release)
		cleanup := peer.next(t, "thread/unsubscribe")
		require.JSONEq(t, `{"threadId":"late"}`, string(cleanup.Params))
		peer.result(t, cleanup.ID, `{"status":"unsubscribed"}`)
		peer.list(t)
		require.NoError(t, peer.client.Err())
	})
}

func TestSharedOpenCanceledWriteStillHasConnectionWriteTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer := newLateStartPeerWithWriter(t, codex.Limits{WriteTimeout: 2 * time.Second}, func(writer io.WriteCloser) io.WriteCloser {
			return &heldStartWrite{WriteCloser: writer, closed: make(chan struct{})}
		})
		peer.cancelOpen(t)
		time.Sleep(2*time.Second - time.Nanosecond)
		synctest.Wait()
		require.NoError(t, peer.client.Err())
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		require.ErrorIs(t, peer.client.Err(), codex.ErrWriteTimeout)
	})
}

func TestSharedOpenCanceledWriteStillReportsTransportFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		peer := newLateStartPeerWithWriter(t, codex.Limits{}, func(writer io.WriteCloser) io.WriteCloser {
			return &heldStartWrite{WriteCloser: writer, release: release, closed: make(chan struct{}), writeErr: io.ErrShortWrite}
		})
		peer.cancelOpen(t)
		require.NoError(t, peer.client.Err())
		close(release)
		synctest.Wait()
		require.ErrorIs(t, peer.client.Err(), io.ErrShortWrite)
	})
}

func TestSharedOpenLateCleanupThatExpiresBeforeWritingDoesNotFenceIdentity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		peer := newLateStartPeerWithWriter(t, codex.Limits{Subscriptions: 1, ShutdownTimeout: time.Second}, func(writer io.WriteCloser) io.WriteCloser {
			return &heldStartWrite{WriteCloser: writer, release: release, closed: make(chan struct{})}
		})
		start := peer.cancelOpen(t)
		peer.result(t, start.ID, syntheticThreadStartResult("late"))
		_, err := peer.client.UnsubscribeThread(t.Context(), types.ThreadUnsubscribeParams{ThreadID: "late"})
		callError(t, err, codex.NotSent, codex.ErrOwnershipConflict)
		time.Sleep(time.Second)
		synctest.Wait()
		close(release)
		peer.startSession(t, "late")
	})
}

func TestSharedOpenCleanupLeavesForegroundPendingSlotAvailable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer := newLateStartPeer(t, codex.Limits{Subscriptions: 1, PendingCalls: 1, OutboundQueue: 1})
		start := peer.cancelOpen(t)
		peer.result(t, start.ID, syntheticThreadStartResult("late"))
		cleanup := peer.next(t, "thread/unsubscribe")
		peer.list(t)
		peer.startSession(t, "unrelated")
		peer.result(t, cleanup.ID, `{"status":"unsubscribed"}`)
	})
}

func TestSharedOpenDoesNotCleanUpLateStartWithoutReleaseAuthority(t *testing.T) {
	for _, scenario := range []string{"RPC error", "invalid result", "active session", "active observer", "native operation"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				peer := newLateStartPeer(t, codex.Limits{})
				start := peer.cancelOpen(t)
				switch scenario {
				case "RPC error":
					peer.send(t, fmt.Sprintf(`{"id":%s,"error":{"code":-32603,"message":"start did not complete"}}`, start.ID))
				case "invalid result":
					peer.result(t, start.ID, `{}`)
				case "active session":
					active := peer.startSession(t, "in-use")
					peer.result(t, start.ID, syntheticThreadStartResult(active.ThreadID()))
				case "active observer":
					active := peer.startSession(t, "main")
					peer.send(t, `{"method":"thread/started","params":{"thread":{"id":"child","parentThreadId":"main"}}}`)
					received, err := active.Receive(t.Context())
					require.NoError(t, err)
					require.NotNil(t, received.Observation)
					require.Equal(t, "child", received.Observation.ThreadID)
					require.Equal(t, "member-confirmed", received.Observation.Reason)
					peer.result(t, start.ID, syntheticThreadStartResult("child"))
				case "native operation":
					done := make(chan error, 1)
					go func() {
						_, err := peer.client.UnsubscribeThread(t.Context(), types.ThreadUnsubscribeParams{ThreadID: "in-use"})
						done <- err
					}()
					operation := peer.next(t, "thread/unsubscribe")
					peer.result(t, start.ID, syntheticThreadStartResult("in-use"))
					peer.result(t, operation.ID, `{"status":"unsubscribed"}`)
					require.NoError(t, <-done)
				}
				require.Empty(t, peer.frames)
				peer.list(t)
				switch scenario {
				case "RPC error", "invalid result":
					peer.result(t, start.ID, syntheticThreadStartResult("late"))
					require.Empty(t, peer.frames, "the first response settles the correlation")
				}
			})
		})
	}
}

func TestSharedOpenRetainsLateStartBeyondShutdownTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer := newLateStartPeer(t, codex.Limits{Subscriptions: 1, PendingCalls: 1, ShutdownTimeout: time.Second})
		start := peer.cancelOpen(t)
		peer.list(t)
		peer.startSession(t, "unrelated")
		time.Sleep(5 * time.Second)
		peer.result(t, start.ID, syntheticThreadStartResult("late"))
		cleanup := peer.next(t, "thread/unsubscribe")
		require.JSONEq(t, `{"threadId":"late"}`, string(cleanup.Params))
		peer.result(t, cleanup.ID, `{"status":"unsubscribed"}`)
	})
}

func TestSharedOpenEvictsOldestUnansweredStartAtCapacity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer := newLateStartPeer(t, codex.Limits{Subscriptions: 2, PendingCalls: 1})
		oldest := peer.cancelOpen(t)
		second := peer.cancelOpen(t)
		latest := peer.cancelOpen(t)
		peer.result(t, oldest.ID, syntheticThreadStartResult("evicted"))
		require.Empty(t, peer.frames)
		for _, start := range []lateStartFrame{second, latest} {
			peer.result(t, start.ID, syntheticThreadStartResult("retained"))
			cleanup := peer.next(t, "thread/unsubscribe")
			require.JSONEq(t, `{"threadId":"retained"}`, string(cleanup.Params))
			peer.result(t, cleanup.ID, `{"status":"unsubscribed"}`)
		}
		peer.list(t)
	})
}

func TestSharedOpenLateStartWaitsOnlyForBackgroundCallCapacity(t *testing.T) {
	for _, scenario := range []string{"capacity becomes free", "client closes while waiting"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				peer := newLateStartPeer(t, codex.Limits{Subscriptions: 2, PendingCalls: 1, OutboundQueue: 1, ShutdownTimeout: time.Second})
				first := peer.cancelOpen(t)
				second := peer.cancelOpen(t)
				done := make(chan error, 1)
				go func() {
					_, err := peer.client.ListThreads(t.Context(), types.ThreadListParams{})
					done <- err
				}()
				inFlight := peer.next(t, "thread/list")
				peer.result(t, first.ID, syntheticThreadStartResult("one"))
				cleanup := peer.next(t, "thread/unsubscribe")
				require.JSONEq(t, `{"threadId":"one"}`, string(cleanup.Params))
				peer.result(t, second.ID, syntheticThreadStartResult("two"))
				require.Empty(t, peer.frames, "only one cleanup can use the background pending slot")
				_, err := peer.client.UnsubscribeThread(t.Context(), types.ThreadUnsubscribeParams{ThreadID: "two"})
				callError(t, err, codex.NotSent, codex.ErrOwnershipConflict)
				if scenario == "client closes while waiting" {
					before := time.Now()
					require.NoError(t, peer.client.Close())
					require.Equal(t, before, time.Now())
					require.ErrorIs(t, <-done, codex.ErrClosed)
					require.Empty(t, peer.frames)
					return
				}
				peer.result(t, cleanup.ID, `{"status":"unsubscribed"}`)
				cleanup = peer.next(t, "thread/unsubscribe")
				require.JSONEq(t, `{"threadId":"two"}`, string(cleanup.Params))
				peer.result(t, cleanup.ID, `{"status":"unsubscribed"}`)
				require.Empty(t, peer.frames)
				peer.result(t, inFlight.ID, `{"data":[],"nextCursor":null,"backwardsCursor":null}`)
				require.NoError(t, <-done)
			})
		})
	}
}

func TestSharedOpenLateStartReleaseFailureKeepsIdentityFenced(t *testing.T) {
	for _, scenario := range []string{"release deadline", "unknown status", "RPC error"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				peer := newLateStartPeer(t, codex.Limits{Subscriptions: 1, PendingCalls: 1, ShutdownTimeout: time.Second})
				start := peer.cancelOpen(t)
				peer.result(t, start.ID, syntheticThreadStartResult("late"))
				release := peer.next(t, "thread/unsubscribe")
				require.JSONEq(t, `{"threadId":"late"}`, string(release.Params))
				switch scenario {
				case "release deadline":
					time.Sleep(time.Second - time.Nanosecond)
					peer.list(t)
					time.Sleep(time.Nanosecond)
					synctest.Wait()
				case "unknown status":
					peer.result(t, release.ID, `{"status":"pending"}`)
				case "RPC error":
					peer.send(t, fmt.Sprintf(`{"id":%s,"error":{"code":-32603,"message":"release failed"}}`, release.ID))
				}
				_, err := peer.client.UnsubscribeThread(t.Context(), types.ThreadUnsubscribeParams{ThreadID: "late"})
				callError(t, err, codex.NotSent, codex.ErrOwnershipConflict)
				another := peer.cancelOpen(t)
				peer.result(t, another.ID, syntheticThreadStartResult("different"))
				cleanup := peer.next(t, "thread/unsubscribe")
				require.JSONEq(t, `{"threadId":"different"}`, string(cleanup.Params))
				peer.result(t, cleanup.ID, `{"status":"unsubscribed"}`)
				colliding := peer.cancelOpen(t)
				peer.result(t, colliding.ID, syntheticThreadStartResult("late"))
				require.Empty(t, peer.frames, "the original uncertain identity remains protected")
				peer.startSession(t, "unrelated")
			})
		})
	}
}

func TestSharedOpenLateReleaseConfirmationFreesOnlyMatchingFence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer := newLateStartPeer(t, codex.Limits{Subscriptions: 1, PendingCalls: 1, ShutdownTimeout: time.Second})
		timeOutRelease := func(threadID string) lateStartFrame {
			start := peer.cancelOpen(t)
			peer.result(t, start.ID, syntheticThreadStartResult(threadID))
			release := peer.next(t, "thread/unsubscribe")
			require.JSONEq(t, fmt.Sprintf(`{"threadId":%q}`, threadID), string(release.Params))
			time.Sleep(time.Second)
			synctest.Wait()
			return release
		}
		first := timeOutRelease("first")
		second := timeOutRelease("second")
		peer.result(t, second.ID, `{"status":"pending"}`)
		noFenceCapacity := peer.cancelOpen(t)
		peer.result(t, noFenceCapacity.ID, syntheticThreadStartResult("skipped"))
		require.Empty(t, peer.frames, "cleanup cannot start unless it can retain an unconfirmed fence")
		session, err := codex.Open(t.Context(), codex.SessionOptions{
			Client: peer.client, Resume: &types.ThreadResumeParams{ThreadID: "first"},
		})
		require.Nil(t, session)
		callError(t, err, codex.NotSent, codex.ErrOwnershipConflict)

		peer.result(t, first.ID, `{"status":"unsubscribed"}`)
		peer.result(t, second.ID, `{"status":"unsubscribed"}`)
		_, err = peer.client.UnsubscribeThread(t.Context(), types.ThreadUnsubscribeParams{ThreadID: "second"})
		callError(t, err, codex.NotSent, codex.ErrOwnershipConflict)
		third := peer.cancelOpen(t)
		peer.result(t, third.ID, syntheticThreadStartResult("third"))
		cleanup := peer.next(t, "thread/unsubscribe")
		require.JSONEq(t, `{"threadId":"third"}`, string(cleanup.Params))
		peer.result(t, cleanup.ID, `{"status":"notLoaded"}`)
		peer.startSession(t, "first")
		peer.result(t, first.ID, `{"status":"unsubscribed"}`)
		_, err = peer.client.UnsubscribeThread(t.Context(), types.ThreadUnsubscribeParams{ThreadID: "first"})
		callError(t, err, codex.NotSent, codex.ErrOwnershipConflict)
		require.Empty(t, peer.frames, "duplicate completion cannot clear a new owner")
	})
}

func TestSharedOpenNotSentDoesNotReserveLateCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer := newLateStartPeer(t, codex.Limits{Subscriptions: 1, PendingCalls: 1})
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		session, err := codex.Open(ctx, codex.SessionOptions{Client: peer.client})
		require.Nil(t, session)
		require.ErrorIs(t, err, context.Canceled)
		require.Empty(t, peer.frames)
		done := make(chan error, 1)
		go func() {
			_, err := peer.client.ListThreads(t.Context(), types.ThreadListParams{})
			done <- err
		}()
		inFlight := peer.next(t, "thread/list")
		session, err = codex.Open(t.Context(), codex.SessionOptions{Client: peer.client})
		require.Nil(t, session)
		callError(t, err, codex.NotSent, codex.ErrLimit)
		require.Empty(t, peer.frames)
		peer.result(t, inFlight.ID, `{"data":[],"nextCursor":null,"backwardsCursor":null}`)
		require.NoError(t, <-done)
		peer.startSession(t, "after-not-sent")
	})
}

func TestSharedOpenLateStartCleanupStopsWithClientClose(t *testing.T) {
	for _, replied := range []bool{false, true} {
		t.Run(fmt.Sprintf("start replied %t", replied), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				peer := newLateStartPeer(t, codex.Limits{ShutdownTimeout: time.Second})
				start := peer.cancelOpen(t)
				if replied {
					peer.result(t, start.ID, syntheticThreadStartResult("late"))
					peer.next(t, "thread/unsubscribe")
				}
				before := time.Now()
				require.NoError(t, peer.client.Close())
				require.NoError(t, peer.client.Close())
				require.Equal(t, before, time.Now(), "Close need not wait for correlation or release deadlines")
				require.Empty(t, peer.frames)
			})
		})
	}
}
