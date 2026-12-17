package agentclaude_test

import (
	"context"
	"encoding/json"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentclaude "github.com/zoumo/agent-sdk-go/agent/claude"
	"github.com/zoumo/agent-sdk-go/client/claude"
)

type formalInputFrame struct {
	Type, UUID, Priority string
	ShouldQuery          *bool
	Message              struct{ Content string }
}

type formalInputWriter struct {
	io.WriteCloser
	ctx     context.Context
	frames  chan formalInputFrame
	release chan error
}

func (writer *formalInputWriter) Write(data []byte) (int, error) {
	var frame formalInputFrame
	if err := json.Unmarshal(data, &frame); err != nil {
		return 0, err
	}
	if frame.Type != "user" {
		return writer.WriteCloser.Write(data)
	}
	select {
	case writer.frames <- frame:
	case <-writer.ctx.Done():
		return 0, writer.ctx.Err()
	}
	select {
	case err := <-writer.release:
		return len(data), err
	case <-writer.ctx.Done():
		return len(data), writer.ctx.Err()
	}
}

type formalInputPeer struct {
	agent.Session
	*formalInputWriter
	peer   *dynamicToolsPeer
	stream agent.EventStream
}

func withFormalInputPeer(t *testing.T, run func(*testing.T, context.Context, *formalInputPeer)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		t.Cleanup(cancel)
		peer := newDynamicToolsPeer(t, ctx)
		writer := &formalInputWriter{
			WriteCloser: peer.transport.Writer, ctx: ctx,
			frames: make(chan formalInputFrame, 4), release: make(chan error, 1),
		}
		peer.transport.Writer = writer
		core := agentclaude.NewWithStream(agentclaude.Config{DisableContextSampling: true},
			func(context.Context, claude.SessionOptions) (agentclaude.TestStreamOpen, error) {
				return agentclaude.TestStreamOpen{Transport: peer.transport}, nil
			})
		_, err := core.Start(ctx)
		require.NoError(t, err)
		t.Cleanup(func() {
			assert.NoError(t, core.Stop(ctx))
			assert.Empty(t, writer.frames, "unexpected retry or queued input")
		})
		cwd := t.TempDir()
		open := attachDynamicTools(ctx, core, "open", agent.OpenOptions{Cwd: cwd})
		peer.reply(peer.expectControl("initialize").RequestID, `{"current_permission_mode":"bypassPermissions"}`)
		peer.confirmPermissions()
		session := finishDynamicAttachment(t, ctx, open)
		stream, err := session.Events()
		require.NoError(t, err)
		defer func() {
			assert.NoError(t, session.Close(ctx))
			for {
				if _, err := stream.Next(ctx); err != nil {
					assert.ErrorIs(t, err, io.EOF)
					return
				}
			}
		}()
		requireStartupForwardingGap(t, ctx, stream)
		peer.send("%s", claudeSessionInitFrame(t, session.ID(), cwd)[1:])
		synctest.Wait()
		require.True(t, agentclaude.InjectSupportedForTest(session))
		run(t, ctx, &formalInputPeer{Session: session, formalInputWriter: writer, peer: peer, stream: stream})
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
			receipt, err := peer.Session.(agent.Injector).Inject(ctx, claudeTextInput(text))
			result <- formalInputResult{agent.InputReceipt{Acceptance: receipt.Acceptance}, err}
			return
		}
		receipt, err := peer.StartOrSteer(ctx, claudeTextInput(text))
		result <- formalInputResult{receipt, err}
	}()
	return result
}

func (peer *formalInputPeer) begin(t *testing.T, ctx context.Context, inject bool) (<-chan formalInputResult, string) {
	t.Helper()
	return peer.beginText(t, ctx, inject, "input")
}

func (peer *formalInputPeer) beginText(t *testing.T, ctx context.Context, inject bool, text string) (<-chan formalInputResult, string) {
	t.Helper()
	done := peer.write(ctx, inject, text)
	synctest.Wait()
	require.Len(t, peer.frames, 1, "expected native user frame")
	frame := <-peer.frames
	require.Equal(t, text, frame.Message.Content)
	require.Equal(t, new(!inject), frame.ShouldQuery)
	if inject {
		require.Empty(t, frame.UUID)
		require.Empty(t, frame.Priority)
	} else {
		require.NotEmpty(t, frame.UUID)
		require.Equal(t, "next", frame.Priority)
	}
	require.Empty(t, done)
	return done, frame.UUID
}

func (peer *formalInputPeer) finish(t *testing.T, done <-chan formalInputResult) formalInputResult {
	t.Helper()
	synctest.Wait()
	if len(peer.frames) != 0 {
		frame := <-peer.frames
		peer.release <- nil
		synctest.Wait()
		require.FailNowf(t, "unexpected native user frame", "content=%s uuid=%s", frame.Message.Content, frame.UUID)
	}
	require.Len(t, done, 1, "write did not return")
	return <-done
}

func (peer *formalInputPeer) state(t *testing.T, ctx context.Context, state agent.SessionState) {
	t.Helper()
	peer.peer.send(`{"type":"system","subtype":"session_state_changed","session_id":%q,"state":%q}`, peer.ID(), state)
	require.Equal(t, state, nextStateValue(t, ctx, peer.stream))
}

func (peer *formalInputPeer) refused(t *testing.T, ctx context.Context) {
	t.Helper()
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

func (peer *formalInputPeer) success(t *testing.T, done <-chan formalInputResult, id string) {
	t.Helper()
	peer.release <- nil
	got := peer.finish(t, done)
	require.NoError(t, got.err)
	want := agent.InputReceipt{Acceptance: agent.Acceptance{Sent: new(true)}}
	if id != "" {
		want.Submission, want.WorkID, want.Result = id, id, agent.InputAppliedBestEffort
	}
	require.Equal(t, want, got.InputReceipt)
}

func TestFormalInputClaudeOverlap(t *testing.T) {
	withFormalInputPeer(t, func(t *testing.T, ctx context.Context, peer *formalInputPeer) {
		for _, inject := range []bool{false, true} {
			canceled, stop := context.WithCancel(ctx)
			stop()
			got := peer.finish(t, peer.write(canceled, inject, "not sent"))
			require.ErrorIs(t, got.err, context.Canceled)
			require.Equal(t, agent.Acceptance{Sent: new(false)}, got.Acceptance)
			if !inject {
				require.Equal(t, agent.InputNotApplied, got.Result)
				require.Empty(t, got.Submission)
			}
		}
		contextOnly, empty := peer.begin(t, ctx, true)
		peer.refused(t, ctx)
		peer.success(t, contextOnly, empty)
		idle, err := peer.Interrupt(ctx, agent.InterruptOptions{})
		require.NoError(t, err)
		require.Equal(t, agent.InterruptReceipt{Result: agent.InterruptNoActiveWork, Acceptance: agent.Acceptance{Sent: new(false)}}, idle)
		first, target := peer.begin(t, ctx, false)
		peer.refused(t, ctx)
		peer.success(t, first, target)
		more, empty := peer.begin(t, ctx, true)
		peer.success(t, more, empty)
		control := interruptClaudeAsync(ctx, peer.Session)
		peer.peer.reply(peer.peer.expectControl("interrupt").RequestID, `{}`)
		synctest.Wait()
		require.Len(t, control, 1)
		result := <-control
		require.NoError(t, result.err)
		require.Equal(t, acknowledgedInterrupt(target), result.receipt)
		peer.state(t, ctx, agent.StateIdle)
		second, next := peer.begin(t, ctx, false)
		peer.success(t, second, next)
		require.NotEqual(t, target, next)
	})
}

func TestFormalInputClaudeEvidence(t *testing.T) {
	for _, order := range []string{"RunningFirst", "UnknownFirst", "IdleFirst", "InjectUnknown"} {
		t.Run(order, func(t *testing.T) {
			withFormalInputPeer(t, func(t *testing.T, ctx context.Context, peer *formalInputPeer) {
				done, first := peer.begin(t, ctx, order == "InjectUnknown")
				switch order {
				case "RunningFirst":
					peer.state(t, ctx, agent.StateRunning)
				case "IdleFirst":
					peer.state(t, ctx, agent.StateIdle)
					assert.Equal(t, agent.StateIdle, peer.Status().State, "status while the write is in flight")
					peer.peer.send(`{"type":"system","subtype":"background_tasks_changed","session_id":%q,"tasks":[{"task_id":"a","task_type":"local_bash"}]}`, peer.ID())
					event, err := peer.stream.Next(ctx)
					require.NoError(t, err)
					payload, ok := event.Payload.(agent.StateUpdatePayload)
					require.True(t, ok, "expected background state update, got %T", event.Payload)
					assert.Equal(t, agent.StateIdle, payload.State, "background update while the write is in flight")
					assert.Equal(t, agent.StateIdle, payload.PreviousState)
					assert.Nil(t, event.Work)
					require.Len(t, payload.Background, 1)
					assert.Equal(t, "a", payload.Background[0].TerminalID)
					assert.Equal(t, payload.SessionStatus, peer.Status())
					peer.refused(t, ctx)
				}
				peer.release <- claude.ErrInputClosed
				got := peer.finish(t, done)
				require.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(got.err))
				require.Equal(t, agent.InputReceipt{Submission: first, Acceptance: agent.Acceptance{Sent: new(true)}}, got.InputReceipt)
				if order == "UnknownFirst" {
					peer.state(t, ctx, agent.StateRunning)
				}
				if order == "RunningFirst" || order == "UnknownFirst" {
					injection, _ := peer.begin(t, ctx, true)
					peer.success(t, injection, "")
					peer.state(t, ctx, agent.StateIdle)
				}
				next, id := peer.begin(t, ctx, false)
				if order == "IdleFirst" {
					assert.Equal(t, agent.StateRunning, peer.Status().State, "new write after Idle")
				}
				peer.success(t, next, id)
			})
		})
	}
}

func TestFormalInputClaudeDuplicateIdle(t *testing.T) {
	withFormalInputPeer(t, func(t *testing.T, ctx context.Context, peer *formalInputPeer) {
		peer.state(t, ctx, agent.StateIdle)
		done, first := peer.begin(t, ctx, false)
		peer.peer.send(`{"type":"system","subtype":"session_state_changed","session_id":%q,"state":"idle"}`, peer.ID())
		synctest.Wait()
		assert.Equal(t, agent.StateRunning, peer.Status().State, "duplicate Idle during a new write")
		peer.release <- claude.ErrInputClosed
		got := peer.finish(t, done)
		require.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(got.err))
		require.Equal(t, agent.InputReceipt{Submission: first, Acceptance: agent.Acceptance{Sent: new(true)}}, got.InputReceipt)
		require.Equal(t, agent.StateIdle, peer.Status().State)
		peer.state(t, ctx, agent.StateRunning)
		peer.state(t, ctx, agent.StateIdle)
		next, id := peer.begin(t, ctx, false)
		peer.success(t, next, id)
	})
}

func TestFormalInputClaudeIndependent(t *testing.T) {
	for _, name := range []string{"Submit", "Inject"} {
		t.Run(name, func(t *testing.T) {
			withFormalInputPeer(t, func(t *testing.T, ctx context.Context, peer *formalInputPeer) {
				peer.state(t, ctx, agent.StateIdle)
				done, first := peer.beginText(t, ctx, false, "A")
				peer.refused(t, ctx)
				peer.release <- claude.ErrInputClosed
				got := peer.finish(t, done)
				require.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(got.err))
				require.Equal(t, agent.InputReceipt{Submission: first, Acceptance: agent.Acceptance{Sent: new(true)}}, got.InputReceipt)
				require.Equal(t, agent.StateIdle, peer.Status().State)
				next, id := peer.beginText(t, ctx, name == "Inject", "B")
				require.NotEqual(t, first, id)
				peer.success(t, next, id)
				if name == "Submit" {
					peer.peer.send(`{"type":"system","subtype":"session_state_changed","session_id":%q,"state":"idle"}`, peer.ID())
					synctest.Wait()
					require.Equal(t, agent.StateRunning, peer.Status().State)
					control := interruptClaudeAsync(ctx, peer.Session)
					peer.peer.reply(peer.peer.expectControl("interrupt").RequestID, `{}`)
					result := <-control
					require.NoError(t, result.err)
					require.Equal(t, acknowledgedInterrupt(id), result.receipt)
				}
			})
		})
	}
}
