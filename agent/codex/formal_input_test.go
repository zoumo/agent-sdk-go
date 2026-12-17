package agentcodex_test

import (
	"bytes"
	"context"
	"encoding/json"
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
	"github.com/zoumo/agent-sdk-go/internal/testsupport/codexstream"
)

type formalInputRPC struct {
	ID     json.RawMessage
	Method string
	Params struct {
		ThreadID, TurnID string
		Input            []struct{ Text string }
		Items            []struct{ Content []struct{ Text string } }
	}
}

type formalInputPeer struct {
	agent.Session
	stream agent.EventStream
	frames chan formalInputRPC
	output *io.PipeWriter
}

func (peer *formalInputPeer) serve(ctx context.Context, input *io.PipeReader) error {
	defer peer.output.Close()
	defer input.Close()
	decoder := json.NewDecoder(input)
	encoder := json.NewEncoder(peer.output)
	for {
		var frame formalInputRPC
		if err := decoder.Decode(&frame); err != nil {
			return err
		}
		var result string
		switch frame.Method {
		case "initialize":
			result = `{"userAgent":"synthetic","codexHome":"/synthetic","platformFamily":"unix","platformOs":"linux"}`
		case "initialized":
			continue
		case "config/read":
			result = configuredCodexFeature
		case "thread/start":
			result = codexThreadStartResult("root-a")
		case "thread/unsubscribe":
			result = `{"status":"unsubscribed"}`
		default:
			select {
			case peer.frames <- frame:
			case <-ctx.Done():
				return ctx.Err()
			}
			continue
		}
		if err := encoder.Encode(map[string]json.RawMessage{"id": frame.ID, "result": json.RawMessage(result)}); err != nil {
			return err
		}
	}
}

func withFormalInputPeer(t *testing.T, run func(*testing.T, context.Context, *formalInputPeer)) {
	t.Helper()
	withInputWriter(t, nil, run)
}

type inputGate struct {
	io.WriteCloser
	release chan struct{}
}

func (g *inputGate) Write(data []byte) (int, error) {
	n, err := g.WriteCloser.Write(data)
	if bytes.Contains(data, []byte(`"turn/start"`)) {
		<-g.release
	}
	return n, err
}

func withInputWriter(t *testing.T, gate *inputGate, run func(*testing.T, context.Context, *formalInputPeer)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		reader, output := io.Pipe()
		input, writer := io.Pipe()
		peer := &formalInputPeer{frames: make(chan formalInputRPC, 8), output: output}
		done := make(chan error, 1)
		go func() { done <- peer.serve(ctx, input) }()
		stop := context.AfterFunc(ctx, func() { reader.Close(); writer.Close() })
		defer stop()
		transport := codexstream.Transport{Reader: reader, Writer: writer}
		if gate != nil {
			gate.WriteCloser = writer
			gate.release = make(chan struct{})
			transport.Writer = gate
		}
		core := codexstream.NewCore(agentcodex.Config{}, transport, nil)
		_, err := core.Start(ctx)
		require.NoError(t, err)
		defer func() {
			assert.NoError(t, core.Stop(ctx))
			writer.Close()
			reader.Close()
			synctest.Wait()
			require.Len(t, done, 1)
			assert.ErrorIs(t, <-done, io.EOF)
			assert.Empty(t, peer.frames, "unexpected retry or queued input")
		}()
		peer.Session, err = core.Open(ctx, agent.OpenOptions{Cwd: "/synthetic"})
		require.NoError(t, err)
		defer func() {
			assert.NoError(t, peer.Close(ctx))
			if peer.stream != nil {
				for {
					if _, err := peer.stream.Next(ctx); err != nil {
						assert.ErrorIs(t, err, io.EOF)
						break
					}
				}
			}
		}()
		peer.stream, err = peer.Events()
		require.NoError(t, err)
		run(t, ctx, peer)
	})
}

type formalInputResult struct {
	agent.InputReceipt
	err error
}

func (peer *formalInputPeer) write(ctx context.Context, inject bool, text string) <-chan formalInputResult {
	result := make(chan formalInputResult, 1)
	go func() {
		if inject {
			receipt, err := peer.Session.(agent.Injector).Inject(ctx, textInput(text))
			result <- formalInputResult{agent.InputReceipt{Acceptance: receipt.Acceptance}, err}
			return
		}
		receipt, err := peer.StartOrSteer(ctx, textInput(text))
		result <- formalInputResult{receipt, err}
	}()
	return result
}

func (peer *formalInputPeer) request(t *testing.T, method, text string) formalInputRPC {
	t.Helper()
	synctest.Wait()
	require.Len(t, peer.frames, 1, "expected native %s for %s", method, text)
	frame := <-peer.frames
	require.Equal(t, method, frame.Method)
	require.Equal(t, peer.ID(), frame.Params.ThreadID)
	switch method {
	case "turn/start":
		require.Len(t, frame.Params.Input, 1)
		require.Equal(t, text, frame.Params.Input[0].Text)
	case "thread/inject_items":
		require.Len(t, frame.Params.Items, 1)
		require.Len(t, frame.Params.Items[0].Content, 1)
		require.Equal(t, text, frame.Params.Items[0].Content[0].Text)
	case "turn/interrupt":
		require.Equal(t, text, frame.Params.TurnID)
	}
	return frame
}

func (peer *formalInputPeer) reply(t *testing.T, frame formalInputRPC, body string) {
	t.Helper()
	_, err := fmt.Fprintf(peer.output, "{\"id\":%s,%s}\n", frame.ID, body)
	require.NoError(t, err)
}

func (peer *formalInputPeer) finish(t *testing.T, result <-chan formalInputResult) formalInputResult {
	t.Helper()
	synctest.Wait()
	if len(peer.frames) != 0 {
		frame := <-peer.frames
		require.FailNowf(t, "unexpected native input", "method=%s params=%+v", frame.Method, frame.Params)
	}
	require.Len(t, result, 1, "write did not return")
	return <-result
}

func (peer *formalInputPeer) refused(t *testing.T, ctx context.Context) {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	defer func() {
		cancel()
		synctest.Wait()
	}()
	for _, inject := range []bool{false, true} {
		got := peer.finish(t, peer.write(ctx, inject, "blocked"))
		want := agent.InputReceipt{Acceptance: agent.Acceptance{Sent: new(false)}}
		if inject {
			require.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(got.err))
		} else {
			require.NoError(t, got.err)
			want.Result = agent.InputNotApplied
		}
		require.Equal(t, want, got.InputReceipt)
	}
}

func (peer *formalInputPeer) submit(t *testing.T, ctx context.Context, turn string, want agent.InputResult) {
	t.Helper()
	done := peer.write(ctx, false, "query")
	synctest.Wait()
	if len(done) != 0 {
		got := peer.finish(t, done)
		require.NoError(t, got.err)
		require.Equal(t, agent.InputReceipt{Result: agent.InputNotApplied, Acceptance: agent.Acceptance{Sent: new(false)}}, got.InputReceipt)
		require.FailNow(t, "query refused locally with not_applied and no native frame")
	}
	frame := peer.request(t, "turn/start", "query")
	peer.reply(t, frame, fmt.Sprintf(`"result":{"turn":{"id":%q,"items":[],"status":"inProgress"}}`, turn))
	got := peer.finish(t, done)
	require.NoError(t, got.err)
	require.Equal(t, agent.InputReceipt{
		Submission: turn, WorkID: turn, Result: want,
		Acceptance: agent.Acceptance{Sent: new(true), NativeAccepted: new(true)},
	}, got.InputReceipt)
}

func TestFormalInputCodexOverlap(t *testing.T) {
	for _, first := range []string{"Inject", "Submit"} {
		t.Run(first, func(t *testing.T) {
			withFormalInputPeer(t, func(t *testing.T, ctx context.Context, peer *formalInputPeer) {
				inject := first == "Inject"
				method := "turn/start"
				if inject {
					method = "thread/inject_items"
				}
				done := peer.write(ctx, inject, "first")
				frame := peer.request(t, method, "first")
				peer.refused(t, ctx)
				if inject {
					peer.reply(t, frame, `"result":{}`)
				} else {
					peer.reply(t, frame, `"result":{"turn":{"id":"A","items":[],"status":"inProgress"}}`)
				}
				got := peer.finish(t, done)
				require.NoError(t, got.err)
				require.Equal(t, agent.Acceptance{Sent: new(true), NativeAccepted: new(true)}, got.Acceptance)
				if inject {
					idle, err := peer.Interrupt(ctx, agent.InterruptOptions{})
					require.NoError(t, err)
					require.Equal(t, agent.InterruptReceipt{Result: agent.InterruptNoActiveWork, Acceptance: agent.Acceptance{Sent: new(false)}}, idle)
				} else {
					require.Equal(t, agent.InputAppliedNewWork, got.Result)
					require.Equal(t, "A", got.WorkID)
				}
				peer.submit(t, ctx, "B", agent.InputAppliedNewWork)
			})
		})
	}
}

func TestFormalInputCodexTarget(t *testing.T) {
	withFormalInputPeer(t, func(t *testing.T, ctx context.Context, peer *formalInputPeer) {
		peer.submit(t, ctx, "A", agent.InputAppliedNewWork)
		done := peer.write(ctx, true, "context")
		peer.reply(t, peer.request(t, "thread/inject_items", "context"), `"result":{}`)
		got := peer.finish(t, done)
		require.NoError(t, got.err)
		require.Equal(t, agent.Acceptance{Sent: new(true), NativeAccepted: new(true)}, got.Acceptance)
		peer.interrupt(t, ctx, "A")
	})
}

func (peer *formalInputPeer) interrupt(t *testing.T, ctx context.Context, target string) {
	t.Helper()
	type interrupted struct {
		receipt agent.InterruptReceipt
		err     error
	}
	control := make(chan interrupted, 1)
	go func() {
		receipt, err := peer.Interrupt(ctx, agent.InterruptOptions{})
		control <- interrupted{receipt, err}
	}()
	synctest.Wait()
	if len(control) != 0 {
		local := <-control
		require.NoError(t, local.err)
		require.Empty(t, peer.frames)
		require.FailNowf(t, "expected native turn/interrupt for active turn", "result=%s target=%q", local.receipt.Result, local.receipt.Target)
	}
	peer.reply(t, peer.request(t, "turn/interrupt", target), `"result":{}`)
	synctest.Wait()
	require.Len(t, control, 1)
	result := <-control
	require.NoError(t, result.err)
	require.Equal(t, agent.InterruptReceipt{
		Target: target, Result: agent.InterruptAcknowledged,
		Acceptance: agent.Acceptance{Sent: new(true), NativeAccepted: new(true)},
	}, result.receipt)
}

func TestFormalInputCodexEvidence(t *testing.T) {
	for _, order := range []string{"StartedFirst", "UnknownFirst", "ActiveUnknown"} {
		t.Run(order, func(t *testing.T) {
			withFormalInputPeer(t, func(t *testing.T, ctx context.Context, peer *formalInputPeer) {
				if order == "ActiveUnknown" {
					peer.submit(t, ctx, "turn-a", agent.InputAppliedNewWork)
				}
				writeCtx, cancel := context.WithCancel(ctx)
				defer cancel()
				done := peer.write(writeCtx, false, "uncertain")
				peer.request(t, "turn/start", "uncertain")
				started := func() {
					_, err := fmt.Fprintln(peer.output, codexTurnStartedFrame[1:])
					require.NoError(t, err)
					require.Equal(t, agent.StateRunning, nextState(t, ctx, peer.stream))
				}
				if order == "StartedFirst" {
					started()
					peer.refused(t, ctx)
				}
				cancel()
				got := peer.finish(t, done)
				require.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(got.err))
				require.Equal(t, agent.InputReceipt{Acceptance: agent.Acceptance{Sent: new(true)}}, got.InputReceipt)
				if order != "StartedFirst" {
					started()
				}
				peer.submit(t, ctx, "turn-a", agent.InputAppliedCurrentWork)
			})
		})
	}
}

func TestFormalInputCodexRecovery(t *testing.T) {
	withFormalInputPeer(t, func(t *testing.T, ctx context.Context, peer *formalInputPeer) {
		for _, method := range []string{"turn/start", "thread/inject_items"} {
			inject := method == "thread/inject_items"
			canceled, stop := context.WithCancel(ctx)
			stop()
			local := peer.finish(t, peer.write(canceled, inject, "not sent"))
			require.ErrorIs(t, local.err, context.Canceled)
			require.Equal(t, agent.Acceptance{Sent: new(false)}, local.Acceptance)
			done := peer.write(ctx, inject, "refused")
			frame := peer.request(t, method, "refused")
			peer.reply(t, frame, `"error":{"code":-32602,"message":"no active turn to steer"}`)
			got := peer.finish(t, done)
			require.Equal(t, agent.Acceptance{Sent: new(true), NativeAccepted: new(false)}, got.Acceptance)
			if inject {
				require.Equal(t, agent.ErrorNativeRejected, agent.CodeOf(got.err))
			} else {
				require.NoError(t, got.err)
				require.Equal(t, agent.InputNotApplied, local.Result)
				require.Equal(t, agent.InputNotApplied, got.Result)
				require.Empty(t, local.Submission)
				require.Empty(t, got.Submission)
			}
		}
		writeCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		done := peer.write(writeCtx, true, "uncertain")
		peer.request(t, "thread/inject_items", "uncertain")
		cancel()
		got := peer.finish(t, done)
		require.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(got.err))
		require.Equal(t, agent.Acceptance{Sent: new(true)}, got.Acceptance)
		peer.submit(t, ctx, "A", agent.InputAppliedNewWork)
	})
}

func TestFormalInputCodexUnscopedIdle(t *testing.T) {
	withFormalInputPeer(t, func(t *testing.T, ctx context.Context, peer *formalInputPeer) {
		writeCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		done := peer.write(writeCtx, false, "uncertain")
		peer.request(t, "turn/start", "uncertain")
		cancel()
		got := peer.finish(t, done)
		require.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(got.err))
		require.Equal(t, agent.InputReceipt{Acceptance: agent.Acceptance{Sent: new(true)}}, got.InputReceipt)
		_, err := fmt.Fprintf(peer.output,
			"{\"method\":\"thread/status/changed\",\"params\":{\"threadId\":%q,\"status\":{\"type\":\"idle\"}}}\n", peer.ID())
		require.NoError(t, err)
		synctest.Wait()
		require.Equal(t, agent.StateIdle, nextState(t, ctx, peer.stream))
		require.Equal(t, agent.StateIdle, peer.Status().State)
		_, err = fmt.Fprintln(peer.output, codexTurnStartedFrame[1:])
		require.NoError(t, err)
		require.Equal(t, agent.StateRunning, nextState(t, ctx, peer.stream))
		peer.submit(t, ctx, "turn-a", agent.InputAppliedCurrentWork)
	})
}

func TestFormalInputCodexIndependent(t *testing.T) {
	for _, name := range []string{"Submit", "Inject"} {
		t.Run(name, func(t *testing.T) {
			withFormalInputPeer(t, func(t *testing.T, ctx context.Context, peer *formalInputPeer) {
				wait, cancel := context.WithCancel(ctx)
				defer cancel()
				done := peer.write(wait, false, "A")
				first := peer.request(t, "turn/start", "A")
				peer.refused(t, ctx)
				cancel()
				got := peer.finish(t, done)
				require.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(got.err))
				require.Equal(t, agent.InputReceipt{Acceptance: agent.Acceptance{Sent: new(true)}}, got.InputReceipt)
				if name == "Inject" {
					next := peer.write(ctx, true, "B")
					peer.reply(t, peer.request(t, "thread/inject_items", "B"), `"result":{}`)
					result := peer.finish(t, next)
					require.NoError(t, result.err)
					require.Equal(t, agent.Acceptance{Sent: new(true), NativeAccepted: new(true)}, result.Acceptance)
					return
				}
				peer.submit(t, ctx, "B", agent.InputAppliedNewWork)
				peer.reply(t, first, `"result":{"turn":{"id":"turn-a","items":[],"status":"inProgress"}}`)
				_, err := fmt.Fprintln(peer.output, codexTurnStartedFrame[1:])
				require.NoError(t, err)
				synctest.Wait()
				peer.interrupt(t, ctx, "B")
				stale := nextBusinessEvent(t, ctx, peer.stream)
				require.Equal(t, "stale_native_turn", sessionErrorReason(t, stale))
				_, err = fmt.Fprintln(peer.output, commandApprovalRequest("late")[1:])
				require.NoError(t, err)
				synctest.Wait()
				require.Len(t, peer.frames, 1)
				require.JSONEq(t, `"late"`, string((<-peer.frames).ID))
				gap := nextBusinessEvent(t, ctx, peer.stream)
				require.Equal(t, agent.EventSessionError, gap.Type())
				require.Equal(t, "stale_native_request", sessionErrorReason(t, gap))
				peer.interrupt(t, ctx, "B")
			})
		})
	}
}

func TestFormalInputCodexEarlyReply(t *testing.T) {
	gate := &inputGate{}
	withInputWriter(t, gate, func(t *testing.T, ctx context.Context, peer *formalInputPeer) {
		release := sync.OnceFunc(func() { close(gate.release) })
		defer release()
		wait, cancel := context.WithCancel(ctx)
		defer cancel()
		done := peer.write(wait, false, "A")
		frame := peer.request(t, "turn/start", "A")
		peer.reply(t, frame, `"result":{"turn":{"id":"","items":[],"status":"inProgress"}}`)
		synctest.Wait()
		cancel()
		got := peer.finish(t, done)
		require.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(got.err))
		require.Equal(t, agent.Acceptance{Sent: new(true)}, got.Acceptance)
		peer.refused(t, ctx)
		release()
		synctest.Wait()
		require.Empty(t, peer.frames)
		next := peer.write(ctx, true, "context")
		peer.reply(t, peer.request(t, "thread/inject_items", "context"), `"result":{}`)
		require.NoError(t, peer.finish(t, next).err)
		peer.submit(t, ctx, "B", agent.InputAppliedNewWork)
	})
}

func TestFormalInputCodexConsecutive(t *testing.T) {
	for _, order := range []string{"DuringB", "AfterB"} {
		t.Run(order, func(t *testing.T) {
			withFormalInputPeer(t, func(t *testing.T, ctx context.Context, peer *formalInputPeer) {
				completeA := func() {
					_, err := fmt.Fprintln(peer.output, `{"method":"turn/completed","params":{"threadId":"root-a","turn":{"id":"turn-a","items":[],"status":"completed","startedAt":1700000200,"completedAt":1700000201}}}`)
					require.NoError(t, err)
					synctest.Wait()
					nextState(t, ctx, peer.stream)
				}
				for _, text := range []string{"A", "B"} {
					wait, cancel := context.WithCancel(ctx)
					done := peer.write(wait, false, text)
					peer.request(t, "turn/start", text)
					if text == "B" && order == "DuringB" {
						completeA()
					}
					cancel()
					got := peer.finish(t, done)
					require.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(got.err))
					require.Equal(t, agent.Acceptance{Sent: new(true)}, got.Acceptance)
				}
				if order == "AfterB" {
					completeA()
				}
				_, err := fmt.Fprintln(peer.output, commandApprovalRequest("late-a")[1:])
				require.NoError(t, err)
				synctest.Wait()
				require.Len(t, peer.frames, 1)
				require.JSONEq(t, `"late-a"`, string((<-peer.frames).ID))
				require.Equal(t, "stale_native_request", sessionErrorReason(t, nextBusinessEvent(t, ctx, peer.stream)))
				_, err = fmt.Fprintln(peer.output, strings.ReplaceAll(commandApprovalRequest("approval-b")[1:], "turn-a", "turn-b"))
				require.NoError(t, err)
				synctest.Wait()
				pending := pendingInteractionEvents(t, peer.Session)
				require.Len(t, pending, 1, "B approval lost")
				ref := payloadOf[agent.InteractionRequestedPayload](t, pending[0]).Interaction
				answer := agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "allow-once"}
				_, err = peer.Answer(ctx, ref, answer)
				require.NoError(t, err)
				synctest.Wait()
				require.Len(t, peer.frames, 1)
				require.JSONEq(t, `"approval-b"`, string((<-peer.frames).ID))
				_, err = peer.Answer(ctx, ref, answer)
				require.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(err))
				peer.interrupt(t, ctx, "turn-b")
			})
		})
	}
}
