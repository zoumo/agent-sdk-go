package agentcodex_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentcodex "github.com/zoumo/agent-sdk-go/agent/codex"
	"github.com/zoumo/agent-sdk-go/client/codex"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/codexstream"
)

type rpcOutcomeReceipt struct {
	agent.Acceptance
	submission string
	result     string
	change     agent.ConfigChange
	err        error
}

func TestCodexRPCOutcomeReceipts(t *testing.T) {
	const turnResult = `{"turn":{"id":"turn-rpc","items":[],"status":"inProgress"}}`
	input := textInput("first")
	model := agent.ConfigChange{ID: agent.ConfigModel, Value: "model-rpc"}
	effort := agent.ConfigChange{ID: agent.ConfigEffort, Value: "high"}
	operations := []struct {
		name, method, operation, success, readState string
		run                                         func(context.Context, *agentcodex.Core, agent.Session) rpcOutcomeReceipt
	}{
		{
			"input", "turn/start", "start_or_steer", turnResult, "",
			func(ctx context.Context, _ *agentcodex.Core, session agent.Session) rpcOutcomeReceipt {
				receipt, err := session.StartOrSteer(ctx, input)
				return rpcOutcomeReceipt{Acceptance: receipt.Acceptance, submission: receipt.Submission, result: string(receipt.Result), err: err}
			},
		},
		{
			"inject", "thread/inject_items", "inject", "{}", "",
			func(ctx context.Context, _ *agentcodex.Core, session agent.Session) rpcOutcomeReceipt {
				receipt, err := session.(agent.Injector).Inject(ctx, input)
				return rpcOutcomeReceipt{Acceptance: receipt.Acceptance, err: err}
			},
		},
		{
			"interrupt", "turn/interrupt", "interrupt", "{}", "",
			func(ctx context.Context, _ *agentcodex.Core, session agent.Session) rpcOutcomeReceipt {
				receipt, err := session.Interrupt(ctx, agent.InterruptOptions{})
				return rpcOutcomeReceipt{Acceptance: receipt.Acceptance, result: string(receipt.Result), err: err}
			},
		},
		{"model", "thread/settings/update", "set_config", "{}", "", configureRPCOutcome(model)},
		{"effort", "thread/settings/update", "set_config", "{}", "", configureRPCOutcome(effort)},
		{
			"session archive", "thread/archive", "archive", "{}", "",
			func(ctx context.Context, _ *agentcodex.Core, session agent.Session) rpcOutcomeReceipt {
				receipt, err := session.(agent.Archiver).Archive(ctx)
				return rpcOutcomeReceipt{Acceptance: receipt.Acceptance, err: err}
			},
		},
		{
			"session unarchive", "thread/unarchive", "unarchive", `{"thread":` + codexThread("root-a", "") + "}", "",
			func(ctx context.Context, _ *agentcodex.Core, session agent.Session) rpcOutcomeReceipt {
				receipt, err := session.(agent.Archiver).Unarchive(ctx)
				return rpcOutcomeReceipt{Acceptance: receipt.Acceptance, err: err}
			},
		},
		{
			"core archive", "thread/archive", "archive", "{}", "sessions",
			func(ctx context.Context, core *agentcodex.Core, _ agent.Session) rpcOutcomeReceipt {
				receipt, err := core.ArchiveSession(ctx, "saved")
				return rpcOutcomeReceipt{Acceptance: receipt.Acceptance, err: err}
			},
		},
		{
			"core unarchive", "thread/unarchive", "unarchive", `{"thread":` + storedThread("sessions") + "}", "archived_sessions",
			func(ctx context.Context, core *agentcodex.Core, _ agent.Session) rpcOutcomeReceipt {
				receipt, err := core.UnarchiveSession(ctx, "saved")
				return rpcOutcomeReceipt{Acceptance: receipt.Acceptance, err: err}
			},
		},
	}
	for _, op := range operations {
		for _, outcome := range []struct {
			name       string
			acceptance agent.Acceptance
			code       agent.ErrorCode
			cause      error
			dispatch   codex.DispatchState
		}{
			{name: "success without events", acceptance: agent.Acceptance{Sent: new(true), NativeAccepted: new(true)}},
			{"before write", agent.Acceptance{Sent: new(false)}, agent.ErrorUnavailable, context.Canceled, codex.NotSent},
			{"partial write", agent.Acceptance{}, agent.ErrorOutcomeUnknown, io.ErrShortWrite, codex.OutcomeUnknown},
			{"disconnect after write", agent.Acceptance{Sent: new(true)}, agent.ErrorOutcomeUnknown, codex.ErrUnexpectedEOF, codex.OutcomeUnknown},
			{"explicit rejection", agent.Acceptance{Sent: new(true), NativeAccepted: new(false)}, agent.ErrorNativeRejected, nil, codex.Responded},
			{"malformed result", agent.Acceptance{Sent: new(true)}, agent.ErrorUnavailable, codex.ErrProtocol, codex.Responded},
		} {
			t.Run(op.name+"/"+outcome.name, func(t *testing.T) {
				var stopCause error
				if outcome.dispatch == codex.OutcomeUnknown {
					stopCause = outcome.cause
				}
				withRPCOutcomePeer(t, stopCause, func(t *testing.T, ctx context.Context, core *agentcodex.Core, peer *formalInputPeer, writer *rpcOutcomeWriter) {
					if op.operation == "interrupt" {
						pending := peer.write(ctx, false, "setup")
						request := peer.request(t, "turn/start", "setup")
						peer.reply(t, request, `"result":`+turnResult)
						require.NoError(t, peer.finish(t, pending).err)
					}
					synctest.Wait()
					start := len(writer.methods)
					callCtx := ctx
					if outcome.dispatch == codex.NotSent {
						canceled, cancel := context.WithCancel(ctx)
						cancel()
						callCtx = canceled
					}
					if outcome.name == "partial write" {
						writer.interruptWrite = op.method
					}
					finished := make(chan rpcOutcomeReceipt, 1)
					go func() { finished <- op.run(callCtx, core, peer.Session) }()

					var methods []string
					if outcome.dispatch != codex.NotSent {
						if op.readState != "" {
							request := takeRPCOutcomeRequest(t, peer, "thread/read")
							assert.Equal(t, "saved", request.Params.ThreadID)
							replyRPCOutcome(t, peer, request, `{"thread":`+storedThread(op.readState)+"}")
							methods = append(methods, "thread/read")
						}
						methods = append(methods, op.method)
						if outcome.name != "partial write" {
							request := takeRPCOutcomeRequest(t, peer, op.method)
							switch outcome.name {
							case "success without events":
								replyRPCOutcome(t, peer, request, op.success)
							case "explicit rejection":
								peer.reply(t, request, `"error":{"code":-32010,"message":"synthetic refusal","data":{"detail":"kept"}}`)
							case "malformed result":
								peer.reply(t, request, `"result":[]`)
							case "disconnect after write":
								require.NoError(t, peer.output.Close())
							}
						}
					}
					synctest.Wait()
					require.Len(t, finished, 1, "must settle without any follow-up event")
					got := <-finished
					assert.Equal(t, append([]string{}, methods...), writer.methods[start:])
					assert.Empty(t, peer.frames, "no extra calls")
					assert.Equal(t, outcome.acceptance, got.Acceptance)
					assertRPCOutcomeBusinessReceipt(t, op.name, outcome.name, got, model, effort)
					if outcome.code == "" {
						require.NoError(t, got.err)
						return
					}
					code := outcome.code
					if outcome.name == "malformed result" && (op.operation == "archive" || op.operation == "unarchive") {
						code = agent.ErrorOutcomeUnknown
					}
					assert.Equal(t, code, agent.CodeOf(got.err))
					reason := agent.ErrorReasonForCode(op.operation, code)
					if code == agent.ErrorUnavailable {
						reason = agent.ErrorReasonForOperation(op.operation, agent.ErrorReasonSuffixFailed)
					}
					assert.Equal(t, reason, errorReason(t, got.err))
					if outcome.cause != nil {
						assert.ErrorIs(t, got.err, outcome.cause)
					}
					var call *codex.CallError
					require.ErrorAs(t, got.err, &call)
					method := op.method
					if outcome.dispatch == codex.NotSent && op.readState != "" {
						method = "thread/read"
					}
					assert.Equal(t, method, call.Method)
					assert.Equal(t, outcome.dispatch, call.Dispatch)
					if outcome.dispatch == codex.OutcomeUnknown {
						assert.Equal(t, outcome.name == "disconnect after write", call.Written)
					}
					if code == agent.ErrorNativeRejected {
						var rejection *codex.RPCError
						require.ErrorAs(t, got.err, &rejection)
						assert.EqualValues(t, -32010, rejection.Code)
						assert.Equal(t, "synthetic refusal", rejection.Message)
						assert.JSONEq(t, `{"detail":"kept"}`, string(rejection.Data))
					}
				})
			})
		}
	}
}

func TestCodexRPCOutcomeRejectionEvidenceIgnoresMessage(t *testing.T) {
	for _, test := range []struct {
		name, message, data string
	}{
		{"plain", "synthetic refusal", `{"detail":"same evidence"}`},
		{"legacy text", "no active turn to steer", `{"detail":"same evidence"}`},
		{"embedded text", "synthetic refusal: no active turn to steer; request was rejected", `{"detail":"same evidence"}`},
		{"unrelated data", "no active turn to steer", `{"message":"cannot steer a review turn","codexErrorInfo":"invalidRequest"}`},
		{"structured review", "synthetic refusal", `{"message":"request rejected","codexErrorInfo":{"activeTurnNotSteerable":{"turnKind":"review"}}}`},
		{"structured compact", "synthetic refusal", `{"message":"request rejected","codexErrorInfo":{"activeTurnNotSteerable":{"turnKind":"compact"}}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			withRPCOutcomePeer(t, nil, func(t *testing.T, ctx context.Context, _ *agentcodex.Core, peer *formalInputPeer, writer *rpcOutcomeWriter) {
				synctest.Wait()
				start := len(writer.methods)
				pending := peer.write(ctx, false, "input")
				request := peer.request(t, "turn/start", "input")
				peer.reply(t, request, fmt.Sprintf(`"error":{"code":-32603,"message":%q,"data":%s}`, test.message, test.data))
				synctest.Wait()
				require.Len(t, pending, 1, "must settle without any follow-up event")
				got := peer.finish(t, pending)
				assert.Equal(t, []string{"turn/start"}, writer.methods[start:])
				assert.Empty(t, peer.frames, "no extra calls")
				assert.Equal(t, agent.InputReceipt{
					Result:     agent.InputNotApplied,
					Acceptance: agent.Acceptance{Sent: new(true), NativeAccepted: new(false)},
				}, got.InputReceipt)
				assert.Equal(t, agent.ErrorNativeRejected, agent.CodeOf(got.err))
				if assert.Error(t, got.err) {
					assert.Equal(t, agent.ErrorReasonForCode("start_or_steer", agent.ErrorNativeRejected), errorReason(t, got.err))
				}
				var call *codex.CallError
				if assert.ErrorAs(t, got.err, &call) {
					assert.Equal(t, "turn/start", call.Method)
					assert.Equal(t, codex.Responded, call.Dispatch)
				}
				var rejection *codex.RPCError
				if assert.ErrorAs(t, got.err, &rejection) {
					assert.EqualValues(t, -32603, rejection.Code)
					assert.Equal(t, test.message, rejection.Message)
					assert.JSONEq(t, test.data, string(rejection.Data))
				}
			})
		})
	}
}

func TestCodexRPCOutcomeUnknownDoesNotBlockIndependentInput(t *testing.T) {
	withRPCOutcomePeer(t, nil, func(t *testing.T, ctx context.Context, _ *agentcodex.Core, peer *formalInputPeer, writer *rpcOutcomeWriter) {
		synctest.Wait()
		start := len(writer.methods)
		firstCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		first := peer.write(firstCtx, false, "first")
		peer.request(t, "turn/start", "first")
		cancel()
		unknown := peer.finish(t, first)
		assert.ErrorIs(t, unknown.err, context.Canceled)
		assert.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(unknown.err))
		assert.Equal(t, agent.InputReceipt{Acceptance: agent.Acceptance{Sent: new(true)}}, unknown.InputReceipt)

		second := peer.write(ctx, false, "independent")
		request := peer.request(t, "turn/start", "independent")
		peer.reply(t, request, `"result":{"turn":{"id":"turn-independent","items":[],"status":"inProgress"}}`)
		applied := peer.finish(t, second)
		require.NoError(t, applied.err)
		assert.Equal(t, agent.InputReceipt{
			Submission: "turn-independent", Result: agent.InputApplied,
			Acceptance: agent.Acceptance{Sent: new(true), NativeAccepted: new(true)},
		}, applied.InputReceipt)
		assert.Equal(t, []string{"turn/start", "turn/start"}, writer.methods[start:])
	})
}

func configureRPCOutcome(change agent.ConfigChange) func(context.Context, *agentcodex.Core, agent.Session) rpcOutcomeReceipt {
	return func(ctx context.Context, _ *agentcodex.Core, session agent.Session) rpcOutcomeReceipt {
		receipt, err := session.(agent.ConfigController).SetConfig(ctx, change)
		return rpcOutcomeReceipt{Acceptance: receipt.Acceptance, change: receipt.Change, err: err}
	}
}

func assertRPCOutcomeBusinessReceipt(t *testing.T, operation, outcome string, got rpcOutcomeReceipt, model, effort agent.ConfigChange) {
	t.Helper()
	switch operation {
	case "input":
		switch outcome {
		case "success without events":
			assert.Equal(t, string(agent.InputApplied), got.result)
			assert.Equal(t, "turn-rpc", got.submission)
			return
		case "before write", "explicit rejection":
			assert.Equal(t, string(agent.InputNotApplied), got.result)
		default:
			assert.Empty(t, got.result)
		}
		assert.Empty(t, got.submission)
	case "interrupt":
		if outcome == "success without events" {
			assert.Equal(t, string(agent.InterruptAcknowledged), got.result)
		} else {
			assert.Empty(t, got.result)
		}
	case "model":
		assert.Equal(t, model, got.change)
	case "effort":
		assert.Equal(t, effort, got.change)
	}
}

func takeRPCOutcomeRequest(t *testing.T, peer *formalInputPeer, method string) formalInputRPC {
	t.Helper()
	synctest.Wait()
	require.Len(t, peer.frames, 1, "expected %s", method)
	request := <-peer.frames
	require.Equal(t, method, request.Method)
	return request
}

func replyRPCOutcome(t *testing.T, peer *formalInputPeer, request formalInputRPC, result string) {
	t.Helper()
	var compact bytes.Buffer
	require.NoError(t, json.Compact(&compact, []byte(result)))
	peer.reply(t, request, `"result":`+compact.String())
}

type rpcOutcomeWriter struct {
	io.WriteCloser
	methods        []string
	interruptWrite string
}

func (writer *rpcOutcomeWriter) Write(data []byte) (int, error) {
	var request formalInputRPC
	if err := json.Unmarshal(data, &request); err != nil {
		return 0, fmt.Errorf("decode synthetic RPC frame: %w", err)
	}
	writer.methods = append(writer.methods, request.Method)
	if request.Method == writer.interruptWrite && writer.interruptWrite != "" {
		written, err := writer.WriteCloser.Write(data[:len(data)/2])
		if err != nil {
			return written, err
		}
		return written, io.ErrShortWrite
	}
	return writer.WriteCloser.Write(data)
}

func withRPCOutcomePeer(t *testing.T, stopCause error, run func(*testing.T, context.Context, *agentcodex.Core, *formalInputPeer, *rpcOutcomeWriter)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		reader, output := io.Pipe()
		input, writer := io.Pipe()
		closePipes := func() {
			reader.Close()
			writer.Close()
		}
		defer closePipes()
		stop := context.AfterFunc(ctx, closePipes)
		defer stop()
		var received []string
		peer := &formalInputPeer{
			output: output,
			frames: make(chan formalInputRPC, 16),
			onFrame: func(frame formalInputRPC) {
				received = append(received, frame.Method)
			},
		}
		served := make(chan error, 1)
		go func() { served <- peer.serve(ctx, input) }()
		probe := &rpcOutcomeWriter{WriteCloser: writer}
		core := codexstream.NewCore(agentcodex.Config{}, codexstream.Transport{Reader: reader, Writer: probe}, nil)
		defer func() {
			failed := t.Failed()
			if failed {
				closePipes()
			}
			synctest.Wait()
			wantWrites := slices.Clone(probe.methods)
			if stopCause == nil {
				wantWrites = append(wantWrites, "thread/unsubscribe")
			}
			var closeErr error
			if peer.Session != nil {
				closeErr = peer.Close(ctx)
			}
			stopErr := core.Stop(ctx)
			select {
			case serveErr := <-served:
				if failed {
					t.Logf("after aborting the peer: session close=%v, core stop=%v, serve=%v", closeErr, stopErr, serveErr)
					return
				}
				assert.NoError(t, closeErr, "session close")
				assert.ErrorIs(t, stopErr, stopCause, "core stop")
				assert.Equal(t, wantWrites, probe.methods, "writes including cleanup")
				wantReceived := wantWrites
				wantServe := io.EOF
				if errors.Is(stopCause, io.ErrShortWrite) {
					wantReceived = wantWrites[:len(wantWrites)-1]
					wantServe = io.ErrUnexpectedEOF
				}
				assert.ErrorIs(t, serveErr, wantServe, "peer decoder termination")
				assert.Equal(t, wantReceived, received, "complete frames decoded by the peer")
				assert.Empty(t, peer.frames, "unexpected unconsumed frames")
			case <-ctx.Done():
				t.Errorf("peer did not finish: session close=%v, core stop=%v, context=%v", closeErr, stopErr, ctx.Err())
			}
		}()
		_, err := core.Start(ctx)
		require.NoError(t, err)
		peer.Session, err = core.Open(ctx, agent.OpenOptions{Cwd: "/synthetic"})
		require.NoError(t, err)
		run(t, ctx, core, peer, probe)
	})
}
