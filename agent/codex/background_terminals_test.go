package agentcodex

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/codex"
)

func TestBackgroundTerminalSnapshotAndNativeStop(t *testing.T) {
	const a = `{"processId":"native-a","itemId":"cmd-a","command":"sleep 10","cwd":"/test"}`
	const b = `{"processId":"native-b","itemId":"cmd-b","command":"sleep 20","cwd":"/test"}`
	for _, tc := range []struct {
		name string
		data string
	}{
		{"includes completed terminal", a + "," + b},
		{"empty", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testBackgroundTerminalSnapshotAndNativeStop(t, a, b, tc.data)
		})
	}
}

func testBackgroundTerminalSnapshotAndNativeStop(t *testing.T, a, b, lateData string) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		peer := &recoveryPeer{userAgent: "Codex Desktop/0.177.3 (test)", terminals: make(chan recoveryRequest, 4)}
		core := New(Config{Connect: Endpoint("unix:///tmp/test.sock")})
		core.dial = peer.dial
		_, err := core.Start(ctx)
		require.NoError(t, err)
		defer core.Stop(ctx)
		opened, err := core.Open(ctx, agent.OpenOptions{Cwd: "/test", Tools: agent.ToolOptions{DisableSubagents: true}})
		require.NoError(t, err)
		defer opened.Close(ctx)

		const list = "thread/backgroundTerminals/list"
		request := func(method string) recoveryRequest {
			t.Helper()
			synctest.Wait()
			require.NotEmpty(t, peer.terminals)
			req := <-peer.terminals
			require.Equal(t, method, req.Method)
			require.Equal(t, "1", req.Params.ThreadID)
			return req
		}
		reply := func(req recoveryRequest, body string) {
			t.Helper()
			peer.respond(req, body)
			synctest.Wait()
		}
		peer.notifyLifecycle(t, activeStatus)
		peer.notifyLifecycle(t, startT3)
		peer.notifyItem(t, "1", "T3", "started", `{"type":"commandExecution","id":"cmd-a","command":"sleep 10","cwd":"/test","commandActions":[],"status":"inProgress"}`)
		first := request(list)
		require.Empty(t, opened.Status().Background, "tool start alone is not native background evidence")
		reply(first, `"result":{"data":[`+a+`],"nextCursor":"page-two"}`)
		pageTwo := request(list)
		require.Equal(t, "page-two", pageTwo.Params.Cursor)
		require.Empty(t, opened.Status().Background, "partial snapshot must not publish")
		reply(pageTwo, `"result":{"data":[`+b+`]}`)

		snapshot := opened.Status()
		require.Equal(t, agent.StateRunning, snapshot.State)
		require.Len(t, snapshot.Background, 2)
		require.Equal(t, "native-a", snapshot.Background[0].TerminalID)
		require.Nil(t, snapshot.Background[0].Cancel)
		require.Nil(t, snapshot.Background[1].Cancel)
		stale, err := agent.NewBackgroundCancel([]byte(`{"threadId":"1","processId":"native-a","itemId":"cmd-a"}`))
		require.NoError(t, err)
		require.Equal(t, agent.ErrorUnsupported, agent.CodeOf(opened.CancelBackground(ctx, stale)))
		require.Empty(t, peer.terminals)

		native := opened.(*session).native
		type stopResult struct {
			terminated bool
			err        error
		}
		result := make(chan stopResult, 1)
		stopNative := func(processID string, terminated bool) {
			t.Helper()
			go func() {
				stopped, err := native.TerminateBackgroundTerminal(ctx, processID)
				result <- stopResult{stopped, err}
			}()
			stop := request("thread/backgroundTerminals/terminate")
			require.Equal(t, processID, stop.Params.ProcessID)
			if terminated {
				reply(stop, `"result":{"terminated":true}`)
			} else {
				reply(stop, `"result":{"terminated":false}`)
			}
			got := <-result
			require.NoError(t, got.err)
			assert.Equal(t, terminated, got.terminated)
		}
		stopNative("native-a", true)
		stopNative("native-a", false)
		require.Len(t, opened.Status().Background, 2, "acknowledgement is not terminal evidence")

		time.Sleep(terminalPollInterval)
		poll := request(list)
		reply(poll, `"result":{"data":[`+b+`],"nextCursor":"unavailable"}`)
		reply(request(list), `"error":{"code":-32603,"message":"page unavailable"}`)
		require.Len(t, opened.Status().Background, 2)

		time.Sleep(terminalPollInterval)
		poll = request(list)
		const completed = `{"type":"commandExecution","id":"cmd-a","command":"sleep 10","cwd":"/test","commandActions":[],"status":"failed","exitCode":-1}`
		peer.notifyItem(t, "1", "T3", "completed", completed)
		synctest.Wait()
		require.Len(t, opened.Status().Background, 1)
		reply(poll, `"result":{"data":[`+lateData+`]}`)
		require.Len(t, opened.Status().Background, 1)
		require.Equal(t, "native-b", opened.Status().Background[0].TerminalID)
		reply(request(list), `"result":{"data":[`+b+`]}`)
		require.Equal(t, agent.ErrorUnsupported, agent.CodeOf(opened.CancelBackground(ctx, stale)))

		peer.notifyLifecycle(t, endT3)
		reply(request(list), `"result":{"data":[]}`)
		require.Empty(t, opened.Status().Background)
		time.Sleep(3 * terminalPollInterval)
		require.Empty(t, peer.terminals, "no outstanding work needs polling")

		peer.notifyLifecycle(t, strings.ReplaceAll(startT3, "T3", "T4"))
		peer.notifyItem(t, "1", "T4", "started", `{"type":"commandExecution","id":"quick","command":"true","cwd":"/test","commandActions":[],"status":"inProgress"}`)
		quick := request(list)
		peer.notifyItem(t, "1", "T4", "completed", `{"type":"commandExecution","id":"quick","command":"true","cwd":"/test","commandActions":[],"status":"completed","exitCode":0}`)
		synctest.Wait()
		reply(quick, `"result":{"data":[]}`)
		reply(request(list), `"result":{"data":[]}`)
		require.Empty(t, opened.Status().Background)

		stream, err := opened.Events()
		require.NoError(t, err)
		require.NoError(t, opened.Close(ctx))
		var reported, settledBatch bool
		for {
			event, err := stream.Next(ctx)
			if errors.Is(err, io.EOF) {
				break
			}
			require.NoError(t, err)
			if event.Native != nil && strings.Contains(string(event.Native.Raw), `"id":"cmd-a"`) &&
				strings.Contains(string(event.Native.Raw), `"method":"item/completed"`) {
				require.False(t, settledBatch)
				wantRaw := []byte(`{"method":"item/completed","params":{"threadId":"1","turnId":"T3","completedAtMs":1234,"item":` + completed + `}}`)
				require.Equal(t, wantRaw, []byte(event.Native.Raw))
				require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventExpanded}, event.Payload)
				result, err := stream.Next(ctx)
				require.NoError(t, err)
				require.Equal(t, "cmd-a", result.Payload.(agent.ToolResultPayload).ToolCallID)
				require.Nil(t, result.Native)
				snapshot, err := stream.Next(ctx)
				require.NoError(t, err)
				require.Nil(t, snapshot.Native)
				remaining := snapshot.Payload.(agent.StateUpdatePayload).Background
				require.Len(t, remaining, 1)
				require.Equal(t, "native-b", remaining[0].TerminalID)
				settledBatch = true
				continue
			}
			state, ok := event.Payload.(agent.StateUpdatePayload)
			if !ok || len(state.Background) != 2 {
				continue
			}
			assert.Equal(t, agent.StateRunning, state.State)
			assert.Equal(t, state.State, state.PreviousState)
			assert.Nil(t, event.Native)
			reported = true
		}
		require.True(t, reported)
		require.True(t, settledBatch)
	})
}

func TestBackgroundTerminalOlderAndMissingMethod(t *testing.T) {
	for _, tc := range []struct {
		userAgent string
		wantProbe bool
	}{
		{"codex/0.177.2 (test)", false},
		{"codex/0.177.3 (test)", true},
	} {
		t.Run(tc.userAgent, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				peer := &recoveryPeer{userAgent: tc.userAgent, terminals: make(chan recoveryRequest, 4)}
				core := New(Config{Connect: Endpoint("unix:///tmp/test.sock")})
				core.dial = peer.dial
				_, err := core.Start(ctx)
				require.NoError(t, err)
				defer core.Stop(ctx)
				session, err := core.Open(ctx, agent.OpenOptions{Cwd: "/test", Tools: agent.ToolOptions{DisableSubagents: true}})
				require.NoError(t, err)
				defer session.Close(ctx)
				peer.notifyLifecycle(t, activeStatus)
				peer.notifyLifecycle(t, startT3)
				peer.notifyLifecycle(t, endT3)
				if tc.wantProbe {
					require.Len(t, peer.terminals, 1)
					peer.respond(<-peer.terminals, `"error":{"code":-32601,"message":"method not found"}`)
				}
				peer.notifyLifecycle(t, activeStatus)
				peer.notifyLifecycle(t, startT3)
				peer.notifyLifecycle(t, endT3)
				time.Sleep(3 * terminalPollInterval)
				require.Empty(t, peer.terminals)
				require.Empty(t, session.Status().Background)
			})
		})
	}
}

func TestBackgroundTerminalResumeRefreshesWithoutRestoringAuthority(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		peer := &recoveryPeer{userAgent: "codex-cli/0.177.3 (test)", terminals: make(chan recoveryRequest, 4)}
		core := New(Config{Connect: Endpoint("unix:///tmp/test.sock")})
		core.dial = peer.dial
		_, err := core.Start(ctx)
		require.NoError(t, err)
		defer core.Stop(ctx)
		result := make(chan agent.Session, 1)
		fail := make(chan error, 1)
		go func() {
			session, err := core.Resume(ctx, agent.ResumeOptions{SessionID: "stored", OpenOptions: agent.OpenOptions{Cwd: "/test", Tools: agent.ToolOptions{DisableSubagents: true}}})
			result <- session
			fail <- err
		}()
		synctest.Wait()
		require.Len(t, peer.resumes, 1)
		peer.respond(<-peer.resumes, `"result":`+recoveryResult("stored"))
		session := <-result
		require.NoError(t, <-fail)
		defer session.Close(ctx)
		synctest.Wait()
		require.Len(t, peer.terminals, 1)
		request := <-peer.terminals
		require.Equal(t, "thread/backgroundTerminals/list", request.Method)
		require.Equal(t, "stored", request.Params.ThreadID)
		require.Empty(t, session.Status().Background)
		peer.respond(request, `"result":{"data":[{"processId":"current","itemId":"cmd","command":"sleep 10","cwd":"/test"}]}`)
		synctest.Wait()
		require.Len(t, session.Status().Background, 1)
		require.Nil(t, session.Status().Background[0].Cancel)
		stale, err := agent.NewBackgroundCancel([]byte(`{"threadId":"stored","processId":"current","itemId":"cmd","_sdkCapability":"previous-attachment"}`))
		require.NoError(t, err)
		require.Equal(t, agent.ErrorUnsupported, agent.CodeOf(session.CancelBackground(ctx, stale)))
		require.Empty(t, peer.terminals)
	})
}

func TestBackgroundTerminalReconnectReconcilesIdleSnapshot(t *testing.T) {
	for _, firstList := range []string{"empty", "unchanged", "timeout", "partial", "unsupported", "older version", "terminal notification", "buffered terminal notification"} {
		t.Run(firstList, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				const version = "codex-cli/0.177.3 (test)"
				const terminal = `{"processId":"old","itemId":"cmd","command":"sleep 10","cwd":"/test"}`
				const other = `{"processId":"stale","itemId":"other","command":"sleep 20","cwd":"/test"}`
				const completed = `{"type":"commandExecution","id":"cmd","command":"sleep 10","cwd":"/test","commandActions":[],"status":"completed","exitCode":0}`
				first := &recoveryPeer{userAgent: version, terminals: make(chan recoveryRequest, 4)}
				next := &recoveryPeer{userAgent: version, terminals: make(chan recoveryRequest, 4)}
				if firstList == "older version" {
					next.userAgent = "codex-cli/0.177.2 (test)"
				}
				core := New(Config{Connect: Endpoint("unix:///tmp/test.sock")})
				core.dial = func(ctx context.Context) (*codex.Client, error) {
					if first.replies == nil {
						return first.dial(ctx)
					}
					return next.dial(ctx)
				}
				_, err := core.Start(ctx)
				require.NoError(t, err)
				defer core.Stop(ctx)
				opened, err := core.Open(ctx, agent.OpenOptions{Cwd: "/test", Tools: agent.ToolOptions{DisableSubagents: true}})
				require.NoError(t, err)
				defer opened.Close(ctx)

				list := func(peer *recoveryPeer, cursor string) recoveryRequest {
					t.Helper()
					synctest.Wait()
					require.Len(t, peer.terminals, 1)
					req := <-peer.terminals
					require.Equal(t, "thread/backgroundTerminals/list", req.Method)
					require.Equal(t, "1", req.Params.ThreadID)
					require.Equal(t, cursor, req.Params.Cursor)
					return req
				}
				first.notifyLifecycle(t, startT3)
				first.notifyLifecycle(t, endT3)
				first.respond(list(first, ""), `"result":{"data":[`+terminal+`]}`)
				synctest.Wait()
				before := opened.Status()
				require.Equal(t, agent.StateIdle, before.State)
				require.Len(t, before.Background, 1)
				require.Nil(t, before.Background[0].Cancel)

				time.Sleep(terminalPollInterval)
				list(first, "") // Disconnect with an old attachment's list still in flight.
				require.NoError(t, first.replies.Close())
				synctest.Wait()
				require.Len(t, next.resumes, 1)
				require.Equal(t, agent.StateUnknown, opened.Status().State)
				require.Equal(t, before.Background, opened.Status().Background)
				reconciledAt := time.Now()
				if firstList == "buffered terminal notification" {
					next.notifyItem(t, "1", "T3", "completed", completed)
				}
				next.respond(<-next.resumes, `"result":`+recoveryResult("1"))
				synctest.Wait()
				if firstList != "older version" && firstList != "buffered terminal notification" {
					require.Equal(t, before, opened.Status(), "initial list is still pending")
				}

				switch firstList {
				case "empty":
					next.respond(list(next, ""), `"result":{"data":[]}`)
				case "unchanged":
					next.respond(list(next, ""), `"result":{"data":[`+terminal+`]}`)
					synctest.Wait()
					require.Equal(t, before, opened.Status())
					time.Sleep(terminalPollInterval)
					reconciledAt = time.Now()
					next.respond(list(next, ""), `"result":{"data":[]}`)
				case "timeout":
					timedOut := list(next, "")
					time.Sleep(5 * time.Second)
					synctest.Wait()
					require.Empty(t, next.terminals)
					time.Sleep(terminalPollInterval)
					retry := list(next, "")
					next.respond(timedOut, `"result":{"data":[`+other+`]}`)
					synctest.Wait()
					require.Equal(t, before, opened.Status())
					reconciledAt = time.Now()
					next.respond(retry, `"result":{"data":[]}`)
				case "partial":
					next.respond(list(next, ""), `"result":{"data":[`+other+`],"nextCursor":"page-two"}`)
					next.respond(list(next, "page-two"), `"error":{"code":-32603,"message":"page unavailable"}`)
					synctest.Wait()
					require.Equal(t, before, opened.Status())
					time.Sleep(terminalPollInterval)
					reconciledAt = time.Now()
					next.respond(list(next, ""), `"result":{"data":[]}`)
				case "unsupported":
					next.respond(list(next, ""), `"error":{"code":-32601,"message":"method not found"}`)
				case "terminal notification":
					inFlight := list(next, "")
					next.notifyItem(t, "1", "T3", "completed", completed)
					synctest.Wait()
					require.Empty(t, opened.Status().Background)
					next.respond(inFlight, `"result":{"data":[`+terminal+`]}`)
					next.respond(list(next, ""), `"result":{"data":[]}`)
				case "buffered terminal notification":
					require.Empty(t, opened.Status().Background)
					next.respond(list(next, ""), `"result":{"data":[`+terminal+`]}`)
				}
				synctest.Wait()
				time.Sleep(3 * terminalPollInterval)
				require.Empty(t, next.terminals)
				require.Equal(t, agent.StateIdle, opened.Status().State)
				require.Empty(t, opened.Status().Background)

				stream, err := opened.Events()
				require.NoError(t, err)
				require.NoError(t, opened.Close(ctx))
				var sawOld bool
				var refreshed int
				for {
					event, err := stream.Next(ctx)
					if errors.Is(err, io.EOF) {
						break
					}
					require.NoError(t, err)
					state, ok := event.Payload.(agent.StateUpdatePayload)
					if !ok {
						continue
					}
					if len(state.Background) > 0 {
						require.False(t, sawOld, "old or partial listing must not publish after reconnect")
						require.Equal(t, "old", state.Background[0].TerminalID)
						sawOld = true
						continue
					}
					if sawOld {
						require.False(t, event.Time.Before(reconciledAt), "clear only after reconciliation")
						require.Equal(t, agent.StateIdle, state.State)
						require.Equal(t, agent.StateIdle, state.PreviousState)
						require.Empty(t, state.StopReason)
						require.Nil(t, state.Error)
						refreshed++
					}
				}
				require.True(t, sawOld)
				require.Equal(t, 1, refreshed, "the stream must report the recovered empty background")
			})
		})
	}
}
