package agentcodex

import (
	"context"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/codex"
)

type checkpointRun struct {
	core    *Core
	session agent.Session
	stream  agent.EventStream
	peers   [4]recoveryPeer
}

func withCheckpoint(t *testing.T, run func(*testing.T, *checkpointRun)) {
	t.Helper()
	withCheckpointOptions(t, agent.OpenOptions{Cwd: "/test", DisableNativeEvents: true}, run)
}

func withCheckpointOptions(t *testing.T, options agent.OpenOptions, run func(*testing.T, *checkpointRun)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		test := &checkpointRun{core: New(Config{Connect: Endpoint("ws://127.0.0.1")})}
		generation := 0
		test.core.dial = func(ctx context.Context) (*codex.Client, error) {
			peer := &test.peers[generation]
			generation++
			return peer.dial(ctx)
		}
		_, err := test.core.Start(ctx)
		require.NoError(t, err)
		defer test.core.Stop(ctx)
		options.Tools.DisableSubagents = true
		test.session, err = test.core.Open(ctx, options)
		require.NoError(t, err)
		test.stream, err = test.session.Events()
		require.NoError(t, err)
		defer func() {
			_ = test.session.Close(ctx)
			for {
				if _, err := test.stream.Next(ctx); err != nil {
					return
				}
			}
		}()
		run(t, test)
	})
}

func TestChildSettlementPreservesRootStatus(t *testing.T) {
	const child = `{"method":"thread/started","params":{"thread":{"id":"child-a","parentThreadId":"1"}}}`
	const request = `{"id":"child-request","method":"item/tool/requestUserInput","params":{"threadId":"child-a","turnId":"turn-a","itemId":"child-form","isBlocking":true,"questions":[{"id":"choice","header":"Choice","question":"Pick one","options":[{"label":"A","description":"Option A"}],"isOther":false,"isSecret":false}]}}`
	const completed = `{"method":"turn/completed","params":{"threadId":"child-a","turn":{"id":"turn-a","items":[],"status":"completed"}}}`
	const idle = `{"method":"thread/status/changed","params":{"threadId":"child-a","status":{"type":"idle"}}}`
	waiting := strings.Replace(activeStatus, "[]", `["waitingOnApproval"]`, 1)
	for _, test := range []struct {
		name, initial, change, settlement string
		want                              agent.SessionState
	}{
		{"approval completion", waiting, "", completed, agent.StateRequiresAction},
		{"approval idle", waiting, "", idle, agent.StateRequiresAction},
		{"active completion", activeStatus, "", completed, agent.StateRunning},
		{"active idle", activeStatus, "", idle, agent.StateRunning},
		{"active refreshed", activeStatus, activeStatus, idle, agent.StateRunning},
		{"active after request", "", activeStatus, completed, agent.StateRunning},
		{"approval cleared", waiting, activeStatus, completed, agent.StateRunning},
		{"approval started", activeStatus, waiting, idle, agent.StateRequiresAction},
		{"root settled", waiting, idleStatus, completed, agent.StateIdle},
		{"root completed", waiting, endT3, idle, agent.StateRequiresAction},
		{"root started", waiting, startT3, idle, agent.StateRequiresAction},
		{"start snapshot", "", "", completed, agent.StateIdle},
		{"unknown root", strings.Replace(idleStatus, "idle", "future", 1), "", completed, agent.StateUnknown},
	} {
		t.Run(test.name, func(t *testing.T) {
			withCheckpoint(t, func(t *testing.T, run *checkpointRun) {
				send := func(frame string) { run.peers[0].notifyLifecycle(t, frame) }
				state := func() agent.SessionState {
					return run.nextEvent(t).Payload.(agent.StateUpdatePayload).State
				}
				if test.initial != "" {
					send(test.initial)
					require.Equal(t, run.session.Status().State, state())
				}
				send(child)
				send(request)
				pending := run.nextEvent(t).Payload.(agent.InteractionRequestedPayload)
				require.True(t, pending.Blocking)
				if test.change != "" {
					send(test.change)
					require.Equal(t, test.want, state())
				}
				send(test.settlement)
				closed := run.nextEvent(t).Payload.(agent.InteractionClosedPayload)
				require.Equal(t, pending.Interaction, closed.Interaction)
				require.Equal(t, agent.InteractionExpired, closed.Outcome)
				require.Equal(t, test.want, run.session.Status().State)
				send(idleStatus)
				update := run.nextEvent(t).Payload.(agent.StateUpdatePayload)
				require.Equal(t, test.want, update.PreviousState)
				require.Equal(t, agent.StateIdle, update.State)
				require.Equal(t, agent.StateIdle, run.session.Status().State)
			})
		})
	}
}

func TestSessionRecoveryConfirmedDirectory(t *testing.T) {
	withCheckpointOptions(t, agent.OpenOptions{Cwd: "/test/."}, func(t *testing.T, test *checkpointRun) {
		first, next := &test.peers[0], &test.peers[1]
		require.NoError(t, first.replies.Close())
		synctest.Wait()
		require.Len(t, next.resumes, 1)
		request := <-next.resumes
		next.respond(request, `"result":`+recoveryResult("1"))
		synctest.Wait()
		require.NoError(t, test.session.(agent.TitleSetter).SetTitle(t.Context(), "recovered"))
		require.Equal(t, "/test", request.Params.Cwd)
	})
}

func (queue *recoveryQueue) checkSlots(t *testing.T, running int, background bool) {
	t.Helper()
	queue.mu.Lock()
	defer queue.mu.Unlock()
	require.Equal(t, running, queue.running)
	require.Equal(t, background, queue.background)
}

func checkpointMessage(id string) string {
	return fmt.Sprintf(`{"type":"agentMessage","id":%q,"text":%q}`, id, id)
}

func checkpointTurn(id string, items ...string) string {
	return fmt.Sprintf(`{"id":%q,"itemsView":"full","status":"completed","items":[%s]}`, id, strings.Join(items, ","))
}

func (peer *recoveryPeer) notifyItem(t *testing.T, thread, turn, method, item string) {
	t.Helper()
	_, err := fmt.Fprintf(peer.replies, `{"method":"item/%s","params":{"threadId":%q,"turnId":%q,"%sAtMs":1234,"item":%s}}`+"\n", method, thread, turn, method, item)
	require.NoError(t, err)
}

func (peer *recoveryPeer) resumePage(t *testing.T, page string) {
	t.Helper()
	synctest.Wait()
	require.Len(t, peer.resumes, 1)
	request := <-peer.resumes
	require.Equal(t, "desc", request.Params.InitialTurnsPage.SortDirection)
	require.Equal(t, "full", request.Params.InitialTurnsPage.ItemsView)
	peer.respond(request, `"result":`+strings.Replace(recoveryResult(request.Params.ThreadID), `"thread":`, `"initialTurnsPage":`+page+`,"thread":`, 1))
	synctest.Wait()
}

func (peer *recoveryPeer) page(t *testing.T, cursor string) recoveryRequest {
	t.Helper()
	synctest.Wait()
	require.Len(t, peer.pages, 1)
	request := <-peer.pages
	require.Equal(t, "1", request.Params.ThreadID)
	require.Equal(t, cursor, request.Params.Cursor)
	require.Equal(t, "full", request.Params.ItemsView)
	require.Equal(t, "desc", request.Params.SortDirection)
	return request
}

func (test *checkpointRun) expect(t *testing.T, turn, id string, kind agent.EventType) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	event, err := test.stream.Next(ctx)
	require.NoError(t, err)
	require.Equal(t, kind, event.Type())
	require.Equal(t, "1", event.SessionID)
	require.Equal(t, id, event.Meta["codex"].(map[string]any)["itemId"].(string))
	require.Nil(t, event.Replay)
	require.Equal(t, turn, event.Meta["codex"].(map[string]any)["turnId"])
}

func TestCrossTurnCommandExecution(t *testing.T) {
	const started = `{"type":"commandExecution","id":"cmd","source":"unifiedExecStartup","command":"run","cwd":"/test","commandActions":[],"status":"inProgress"}`
	const delta = `{"method":"item/commandExecution/outputDelta","params":{"threadId":"1","turnId":"T3","itemId":"cmd","delta":"out"}}`
	for _, scenario := range []struct {
		name     string
		status   string
		exitCode int32
	}{
		{"idle", "completed", 0},
		{"new turn", "failed", 7},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			withCheckpoint(t, func(t *testing.T, test *checkpointRun) {
				first := &test.peers[0]
				first.notifyLifecycle(t, strings.ReplaceAll(startT3, "T3", "T2"))
				require.Equal(t, "T2", checkpointEventMeta(t, test.nextEvent(t))["turnId"])
				first.notifyLifecycle(t, strings.ReplaceAll(endT3, "T3", "T2"))
				require.Equal(t, "T2", checkpointEventMeta(t, test.nextEvent(t))["turnId"])
				first.notifyLifecycle(t, startT3)
				require.Equal(t, "T3", checkpointEventMeta(t, test.nextEvent(t))["turnId"])
				first.notifyItem(t, "1", "T3", "started", started)
				call := test.nextEvent(t)
				require.Equal(t, "exec_command", call.Payload.(agent.ToolCallPayload).ToolName)
				first.notifyItem(t, "1", "T3", "started", `{"type":"fileChange","id":"edit","changes":[],"status":"inProgress"}`)
				test.expect(t, "T3", "edit", agent.EventAgentToolCall)
				first.notifyLifecycle(t, idleStatus)
				require.Equal(t, agent.StateIdle, test.nextEvent(t).Payload.(agent.StateUpdatePayload).State)
				first.notifyLifecycle(t, endT3)
				require.Equal(t, "T3", checkpointEventMeta(t, test.nextEvent(t))["turnId"])
				if scenario.name == "new turn" {
					go func() {
						first.respond(<-first.inputs, `"result":{"turn":{"id":"T4","items":[],"status":"inProgress"}}`)
					}()
					_, err := test.session.StartOrSteer(t.Context(), agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "next"}}}})
					require.NoError(t, err)
					first.notifyLifecycle(t, activeStatus)
					require.Equal(t, agent.StateRunning, test.nextEvent(t).Payload.(agent.StateUpdatePayload).State)
					first.notifyLifecycle(t, strings.ReplaceAll(startT3, "T3", "T4"))
					require.Equal(t, "T4", checkpointEventMeta(t, test.nextEvent(t))["turnId"])
					first.notifyItem(t, "1", "T4", "completed", checkpointMessage("seen"))
					test.expect(t, "T4", "seen", agent.EventAgentMessage)
				}
				expectStale := func() {
					t.Helper()
					require.Equal(t, "stale_native_turn", test.nextEvent(t).Payload.(agent.SessionErrorPayload).Reason)
				}
				for _, frame := range []string{
					strings.ReplaceAll(delta, "T3", "T2"),
					strings.ReplaceAll(delta, "cmd", "unknown"),
					strings.ReplaceAll(delta, "cmd", "edit"),
					strings.ReplaceAll(delta, "commandExecution", "fileChange"),
					strings.ReplaceAll(delta, "commandExecution/outputDelta", "agentMessage/delta"),
				} {
					first.notifyLifecycle(t, frame)
					expectStale()
				}
				first.notifyItem(t, "1", "T3", "completed", `{"type":"fileChange","id":"cmd","changes":[],"status":"completed"}`)
				expectStale()
				first.notifyLifecycle(t, delta)
				chunk := test.nextEvent(t)
				require.Equal(t, agent.EventAgentToolCallChunk, chunk.Type(), "%+v", chunk.Payload)
				require.Equal(t, "T3", checkpointEventMeta(t, chunk)["turnId"])
				content := []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "out"}}}
				require.Equal(t, agent.ToolChunkPayload{ToolCallID: "cmd", Content: content}, chunk.Payload)
				result := fmt.Sprintf(`{"type":"commandExecution","id":"cmd","command":"run","cwd":"/test","commandActions":[],"status":%q,"exitCode":%d,"aggregatedOutput":"out"}`, scenario.status, scenario.exitCode)
				first.notifyItem(t, "1", "T3", "completed", result)
				event := test.nextEvent(t)
				require.Equal(t, call.ItemID, event.ItemID)
				require.Equal(t, "T3", checkpointEventMeta(t, event)["turnId"])
				payload := event.Payload.(agent.ToolResultPayload)
				require.Equal(t, "cmd", payload.ToolCallID)
				require.Equal(t, "exec_command", payload.ToolName)
				require.Equal(t, scenario.status, payload.Status)
				require.Equal(t, &scenario.exitCode, payload.ExitCode)
				require.Equal(t, content, payload.Content)
				first.notifyItem(t, "1", "T3", "completed", result)
				expectStale()
				first.notifyLifecycle(t, delta)
				expectStale()
				if scenario.name == "new turn" {
					require.NoError(t, first.replies.Close())
					next := &test.peers[1]
					next.resumePage(t, `{"data":[`+checkpointTurn("T4", checkpointMessage("seen"), checkpointMessage("missing"))+`]}`)
					test.expect(t, "T4", "missing", agent.EventAgentMessage)
					require.Equal(t, agent.StateIdle, test.nextEvent(t).Payload.(agent.StateUpdatePayload).State)
				}
			})
		})
	}
}

func TestCheckpointLateAfterTwoIdle(t *testing.T) {
	for _, method := range []string{"turn/completed", "item/completed"} {
		t.Run(method, func(t *testing.T) {
			withCheckpoint(t, func(t *testing.T, test *checkpointRun) {
				first, next := &test.peers[0], &test.peers[1]
				for _, id := range []string{"T1", "T2", "T3"} {
					first.notifyLifecycle(t, strings.ReplaceAll(startT3, "T3", id))
					first.notifyLifecycle(t, idleStatus)
					synctest.Wait()
					test.nextEvent(t)
					test.nextEvent(t)
				}
				if method == "turn/completed" {
					first.notifyLifecycle(t, strings.ReplaceAll(endT3, "T3", "T1"))
					synctest.Wait()
					test.nextEvent(t)
				} else {
					first.notifyItem(t, "1", "T1", "completed", checkpointMessage("late"))
					test.expect(t, "T1", "late", agent.EventAgentMessage)
				}
				require.NoError(t, first.replies.Close())
				next.resumePage(t, `{"data":[`+checkpointTurn("T3", checkpointMessage("missing"))+","+checkpointTurn("T2")+","+checkpointTurn("T1")+`]}`)
				next.notifyItem(t, "1", "T4", "completed", checkpointMessage("barrier"))
				test.expect(t, "T3", "missing", agent.EventAgentMessage)
			})
		})
	}
}

func TestReusedTurnRejectsCompletionBeforeStart(t *testing.T) {
	withCheckpoint(t, func(t *testing.T, test *checkpointRun) {
		for _, frame := range []string{
			strings.Replace(startT3, `"items":[]`, `"startedAt":10,"items":[]`, 1),
			strings.Replace(endT3, `"items":[]`, `"startedAt":10,"completedAt":11,"items":[]`, 1),
			activeStatus,
			strings.Replace(startT3, `"items":[]`, `"startedAt":30,"items":[]`, 1),
			strings.Replace(endT3, `"items":[]`, `"completedAt":11,"items":[]`, 1),
		} {
			test.peers[0].notifyLifecycle(t, frame)
			synctest.Wait()
		}
		require.Equal(t, agent.StateRunning, test.session.Status().State)
	})
}

func checkpointEventMeta(t *testing.T, event agent.Event) map[string]any {
	t.Helper()
	meta, ok := event.Meta["codex"].(map[string]any)
	require.True(t, ok)
	return meta
}

func TestCrossTurnCommandRecovery(t *testing.T) {
	const running = `{"type":"commandExecution","id":"cmd","source":"unifiedExecStartup","command":"run","cwd":"/test","commandActions":[],"status":"inProgress"}`
	const finished = `{"type":"commandExecution","id":"cmd","command":"run","cwd":"/test","commandActions":[],"status":"failed","exitCode":7,"aggregatedOutput":"out"}`
	const delta = `{"method":"item/commandExecution/outputDelta","params":{"threadId":"1","turnId":"T3","itemId":"cmd","delta":"out"}}`
	for _, scenario := range []string{"retained result", "buffered result", "live result"} {
		t.Run(scenario, func(t *testing.T) {
			withCheckpoint(t, func(t *testing.T, test *checkpointRun) {
				first, next, again := &test.peers[0], &test.peers[1], &test.peers[2]
				first.notifyLifecycle(t, startT3)
				require.Equal(t, "T3", checkpointEventMeta(t, test.nextEvent(t))["turnId"])
				first.notifyItem(t, "1", "T3", "started", running)
				call := test.nextEvent(t)
				first.notifyLifecycle(t, idleStatus)
				require.Equal(t, agent.StateIdle, test.nextEvent(t).Payload.(agent.StateUpdatePayload).State)
				first.notifyLifecycle(t, endT3)
				require.Equal(t, "T3", checkpointEventMeta(t, test.nextEvent(t))["turnId"])
				for _, turn := range []string{"T4", "T5"} {
					go func() {
						first.respond(<-first.inputs, fmt.Sprintf(`"result":{"turn":{"id":%q,"items":[],"status":"inProgress"}}`, turn))
					}()
					_, err := test.session.StartOrSteer(t.Context(), agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "next"}}}})
					require.NoError(t, err)
					first.notifyLifecycle(t, strings.ReplaceAll(startT3, "T3", turn))
					require.Equal(t, turn, checkpointEventMeta(t, test.nextEvent(t))["turnId"])
					first.notifyItem(t, "1", turn, "completed", checkpointMessage(turn))
					test.expect(t, turn, turn, agent.EventAgentMessage)
					first.notifyLifecycle(t, idleStatus)
					require.Equal(t, agent.StateIdle, test.nextEvent(t).Payload.(agent.StateUpdatePayload).State)
					first.notifyLifecycle(t, strings.ReplaceAll(endT3, "T3", turn))
					require.Equal(t, turn, checkpointEventMeta(t, test.nextEvent(t))["turnId"])
				}

				require.NoError(t, first.replies.Close())
				next.resumePage(t, `{"data":[`+checkpointTurn("T5", checkpointMessage("T5"))+`],"nextCursor":"older"}`)
				next.respond(next.page(t, "older"), `"result":{"data":[`+checkpointTurn("T4", checkpointMessage("skip4"))+`],"nextCursor":"oldest"}`)
				request := next.page(t, "oldest")
				item := running
				switch scenario {
				case "retained result":
					item = finished
					next.notifyItem(t, "1", "T3", "completed", finished)
					next.notifyLifecycle(t, delta)
				case "buffered result":
					next.notifyLifecycle(t, delta)
					next.notifyItem(t, "1", "T3", "completed", finished)
				}
				next.respond(request, `"result":{"data":[`+checkpointTurn("T3", checkpointMessage("skip3"), item)+`],"nextCursor":"unused"}`)
				synctest.Wait()
				require.Empty(t, next.pages)
				if scenario == "live result" {
					next.notifyLifecycle(t, delta)
					next.notifyItem(t, "1", "T3", "completed", finished)
				}
				if scenario != "retained result" {
					test.expect(t, "T3", "cmd", agent.EventAgentToolCallChunk)
				}
				result := test.nextEvent(t)
				require.Equal(t, call.ItemID, result.ItemID)
				require.Equal(t, "T3", checkpointEventMeta(t, result)["turnId"])
				payload := result.Payload.(agent.ToolResultPayload)
				require.Equal(t, "exec_command", payload.ToolName)
				require.Equal(t, "failed", payload.Status)
				require.Equal(t, new(int32(7)), payload.ExitCode)
				require.Equal(t, "out", payload.Content[0].Text.Text)

				next.notifyItem(t, "1", "T3", "started", running)
				require.Equal(t, "stale_native_turn", test.nextEvent(t).Payload.(agent.SessionErrorPayload).Reason)
				next.notifyItem(t, "1", "T3", "completed", finished)
				require.Equal(t, "stale_native_turn", test.nextEvent(t).Payload.(agent.SessionErrorPayload).Reason)
				require.NoError(t, next.replies.Close())
				again.resumePage(t, `{"data":[`+checkpointTurn("T5", checkpointMessage("T5"), checkpointMessage("missing"))+`],"nextCursor":"unused"}`)
				test.expect(t, "T5", "missing", agent.EventAgentMessage)
				require.Empty(t, again.pages)
			})
		})
	}
}

func TestCheckpointMerge(t *testing.T) {
	withCheckpointOptions(t, agent.OpenOptions{Cwd: "/test"}, func(t *testing.T, test *checkpointRun) {
		first, next := &test.peers[0], &test.peers[1]
		const mixed = `{"method":"item/completed","params":{"threadId":"1","turnId":"T3","completedAtMs":1234,"item":{"type":"userMessage","id":"question","content":[{"type":"image","url":"https://example.test/image"},{"type":"text","text":"question"}]}}}`
		first.notifyLifecycle(t, mixed)
		source := test.nextEvent(t)
		require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventUnsupported}, source.Payload)
		require.JSONEq(t, mixed, string(source.Native.Raw))
		question := test.nextEvent(t)
		require.Equal(t, agent.EventUserMessage, question.Type())
		require.Nil(t, question.Native)
		synctest.Wait()
		require.Equal(t, "T3", test.session.(*session).checkpoint.current)
		command := func(id, status string) string {
			return fmt.Sprintf(`{"type":"commandExecution","id":%q,"command":"echo","cwd":"/test","commandActions":[],"status":%q}`, id, status)
		}
		for _, id := range []string{"a", "b"} {
			first.notifyItem(t, "1", "T3", "started", command(id, "inProgress"))
			test.expect(t, "T3", id, agent.EventAgentToolCall)
		}
		first.notifyItem(t, "1", "T3", "completed", command("b", "completed"))
		test.expect(t, "T3", "b", agent.EventAgentToolResult)
		_, err := io.WriteString(first.replies, `{"method":"item/agentMessage/delta","params":{"threadId":"1","turnId":"T3","itemId":"answer","delta":"ans"}}`+"\n")
		require.NoError(t, err)
		test.expect(t, "T3", "answer", agent.EventAgentMessageChunk)
		const plan = `{"method":"turn/plan/updated","params":{"threadId":"1","turnId":"future","plan":[]}}`
		first.notifyLifecycle(t, plan)
		planEvent := test.nextEvent(t)
		require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventConsumed}, planEvent.Payload)
		require.JSONEq(t, plan, string(planEvent.Native.Raw))
		synctest.Wait()
		require.Equal(t, "T3", test.session.(*session).checkpoint.current)
		require.NoError(t, first.replies.Close())
		synctest.Wait()
		next.notifyLifecycle(t, idleStatus)
		next.notifyItem(t, "1", "T4", "completed", checkpointMessage("overlap"))
		next.resumePage(t, `{"data":[`+checkpointTurn("T5", checkpointMessage("new"))+`],"nextCursor":"older"}`)
		next.notifyItem(t, "1", "T5", "completed", checkpointMessage("new"))
		next.notifyItem(t, "1", "T5", "completed", checkpointMessage("live"))
		older := strings.TrimSuffix(checkpointTurn("T4", checkpointMessage("overlap")), "}") +
			`,"clientTurnId":"client-4","metadata":{"data":[],"nextCursor":"records"}}`
		next.respond(next.page(t, "older"), `"result":{"data":[`+older+`],"nextCursor":"last"}`)
		next.respond(next.page(t, "last"), `"result":{"data":[`+checkpointTurn("T3", command("a", "completed"), command("b", "completed"), checkpointMessage("answer"), command("c", "completed"))+`]}`)
		test.expect(t, "T3", "a", agent.EventAgentToolCall)
		test.expect(t, "T3", "a", agent.EventAgentToolResult)
		test.expect(t, "T3", "b", agent.EventAgentToolCall)
		test.expect(t, "T3", "answer", agent.EventAgentMessage)
		test.expect(t, "T3", "c", agent.EventAgentToolCall)
		test.expect(t, "T3", "c", agent.EventAgentToolResult)
		test.expect(t, "T4", "overlap", agent.EventAgentMessage)
		test.expect(t, "T5", "new", agent.EventAgentMessage)

		status := test.nextEvent(t)
		require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventConsumed}, status.Payload)
		require.JSONEq(t, idleStatus, string(status.Native.Raw))
		for _, coordinate := range [][2]string{{"T4", "overlap"}, {"T5", "new"}} {
			event := test.nextEvent(t)
			require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventConsumed}, event.Payload)
			require.Empty(t, event.ItemID)
			meta := event.Meta["codex"].(map[string]any)
			require.Equal(t, coordinate[0], meta["turnId"])
			require.Equal(t, coordinate[1], meta["itemId"])
			require.JSONEq(t, fmt.Sprintf(`{"method":"item/completed","params":{"threadId":"1","turnId":%q,"completedAtMs":1234,"item":%s}}`, coordinate[0], checkpointMessage(coordinate[1])), string(event.Native.Raw))
		}
		test.expect(t, "T5", "live", agent.EventAgentMessage)
	})
}

func TestCheckpointChangedItem(t *testing.T) {
	withCheckpoint(t, func(t *testing.T, test *checkpointRun) {
		first, next := &test.peers[0], &test.peers[1]
		first.notifyItem(t, "1", "T3", "completed", checkpointMessage("same"))
		original := test.nextEvent(t)
		require.NoError(t, first.replies.Close())
		const corrected = `{"type":"agentMessage","id":"same","text":"corrected"}`
		next.resumePage(t, `{"data":[`+checkpointTurn("T3", corrected)+`]}`)
		next.notifyItem(t, "1", "T3", "completed", corrected)
		next.notifyItem(t, "1", "T3", "completed", checkpointMessage("same"))
		next.notifyItem(t, "1", "T4", "completed", checkpointMessage("same"))
		update := test.nextEvent(t)
		require.Equal(t, original.ItemID, update.ItemID)
		require.NotEqual(t, original.EventID, update.EventID)
		require.Equal(t, "corrected", update.Payload.(agent.AgentMessage).Content[0].Text.Text)
		reverted := test.nextEvent(t)
		require.Equal(t, original.Payload, reverted.Payload)
		require.Equal(t, original.ItemID, reverted.ItemID)
		require.NotEqual(t, original.EventID, reverted.EventID)
		require.NotEqual(t, original.ItemID, test.nextEvent(t).ItemID)
	})
}

func TestCheckpointCommandResultCorrection(t *testing.T) {
	const running = `{"type":"commandExecution","id":"cmd","command":"run","cwd":"/test","commandActions":[],"status":"inProgress"}`
	const finished = `{"type":"commandExecution","id":"cmd","command":"run","cwd":"/test","commandActions":[],"status":"completed","exitCode":0,"durationMs":4,"aggregatedOutput":"original"}`
	for _, page := range []string{"first page", "older page"} {
		for _, native := range []bool{false, true} {
			for _, scenario := range []struct {
				name, startSource, historySource, liveSource, toolName string
				startSeen, outside, historyOutput                      bool
			}{
				{name: "changed", startSeen: true},
				{name: "same", startSeen: true, historyOutput: true},
				{name: "outside", startSeen: true, outside: true},
				{name: "start unseen"},
				{name: "same terminal without sources", startSeen: true, historyOutput: true, startSource: "unifiedExecStartup", toolName: "exec_command"},
				{name: "changed terminal without sources", startSeen: true, startSource: "unifiedExecInteraction", toolName: "write_stdin"},
				{name: "same with source on start and snapshot", startSeen: true, historyOutput: true, startSource: "unifiedExecInteraction", historySource: "unifiedExecInteraction", toolName: "write_stdin"},
				{name: "same with source on start and buffered completion", startSeen: true, historyOutput: true, startSource: "unifiedExecStartup", liveSource: "unifiedExecStartup", toolName: "exec_command"},
				{name: "default start with sourced completions", startSeen: true, historyOutput: true, historySource: "unifiedExecStartup", liveSource: "unifiedExecStartup"},
				{name: "outside with known start source", startSeen: true, outside: true, startSource: "unifiedExecStartup", toolName: "exec_command"},
				{name: "startup first seen in unchanged snapshot", historyOutput: true, historySource: "unifiedExecStartup", toolName: "exec_command"},
				{name: "startup first seen in corrected snapshot", historySource: "unifiedExecStartup", toolName: "exec_command"},
				{name: "interaction first seen in unchanged snapshot", historyOutput: true, historySource: "unifiedExecInteraction", toolName: "write_stdin"},
				{name: "interaction first seen in corrected snapshot", historySource: "unifiedExecInteraction", toolName: "write_stdin"},
				{name: "conflicting buffered source after first seen snapshot", historyOutput: true, historySource: "unifiedExecInteraction", liveSource: "unifiedExecStartup", toolName: "write_stdin"},
				{name: "default first seen in snapshot with sourced completion", historyOutput: true, liveSource: "unifiedExecStartup"},
			} {
				t.Run(fmt.Sprintf("%s/native=%t/%s", page, native, scenario.name), func(t *testing.T) {
					withCheckpointOptions(t, agent.OpenOptions{Cwd: "/test", DisableNativeEvents: !native}, func(t *testing.T, run *checkpointRun) {
						first, next := &run.peers[0], &run.peers[1]
						toolName := scenario.toolName
						if toolName == "" {
							toolName = "commandExecution"
						}
						var call agent.Event
						if scenario.startSeen {
							first.notifyItem(t, "1", "T3", "started", checkpointCommandSource(running, scenario.startSource))
							call = run.nextEvent(t)
							require.Equal(t, agent.EventAgentToolCall, call.Type())
							require.Equal(t, toolName, call.Payload.(agent.ToolCallPayload).ToolName)
						} else {
							first.notifyItem(t, "1", "T3", "completed", checkpointMessage("seen"))
							run.expect(t, "T3", "seen", agent.EventAgentMessage)
						}
						if scenario.outside {
							first.notifyItem(t, "1", "T4", "completed", checkpointMessage("seen4"))
							run.expect(t, "T4", "seen4", agent.EventAgentMessage)
						}
						require.NoError(t, first.replies.Close())

						history := checkpointCommandSource(finished, scenario.historySource)
						live := checkpointCommandSource(finished, scenario.liveSource)
						if !scenario.historyOutput {
							history = strings.Replace(history, `,"aggregatedOutput":"original"`, "", 1)
						}
						buffer := func() {
							next.notifyItem(t, "1", "T3", "completed", live)
							next.notifyItem(t, "1", "T4", "completed", checkpointMessage("barrier"))
							synctest.Wait()
						}
						method := "thread/resume"
						if page == "first page" {
							synctest.Wait()
							require.Len(t, next.resumes, 1)
							buffer()
							next.resumePage(t, `{"data":[`+checkpointTurn("T4")+","+checkpointTurn("T3", history)+`]}`)
						} else {
							method = "thread/turns/list"
							next.resumePage(t, `{"data":[`+checkpointTurn("T4")+`],"nextCursor":"older"}`)
							request := next.page(t, "older")
							buffer()
							next.respond(request, `"result":{"data":[`+checkpointTurn("T3", history)+`]}`)
						}

						if !scenario.outside {
							recoveredCall := run.nextEvent(t)
							require.Equal(t, agent.EventAgentToolCall, recoveredCall.Type())
							require.Nil(t, recoveredCall.Native)
							if scenario.startSeen {
								require.Equal(t, call.ItemID, recoveredCall.ItemID)
							}
							payload := recoveredCall.Payload.(agent.ToolCallPayload)
							assert.Equal(t, toolName, payload.ToolName)
							require.Equal(t, "cmd", payload.ToolCallID)
							require.Equal(t, agent.ToolKindExecute, payload.Kind)
							require.Equal(t, agent.ToolProviderAgent, payload.Provider)
							require.Equal(t, "completed", payload.Status)
							call = recoveredCall
						}
						retained := run.nextEvent(t)
						require.Equal(t, agent.EventAgentToolResult, retained.Type())
						require.Equal(t, call.ItemID, retained.ItemID)
						require.Nil(t, retained.Native)
						require.Nil(t, retained.Replay)
						require.Equal(t, method, checkpointEventMeta(t, retained)["method"])
						require.Equal(t, "T3", checkpointEventMeta(t, retained)["turnId"])
						payload := retained.Payload.(agent.ToolResultPayload)
						callPayload := call.Payload.(agent.ToolCallPayload)
						require.Equal(t, "cmd", payload.ToolCallID)
						require.Equal(t, callPayload.ToolCallID, payload.ToolCallID)
						require.Equal(t, callPayload.Kind, payload.Kind)
						require.Equal(t, callPayload.Provider, payload.Provider)
						require.Equal(t, "completed", payload.Status)
						require.Equal(t, toolName, payload.ToolName)
						if scenario.historyOutput {
							require.NotNil(t, payload.RawOutput)
							require.Equal(t, "original", *payload.RawOutput)
						} else {
							require.Nil(t, payload.RawOutput)
							require.Empty(t, payload.Content)
						}

						raw := fmt.Sprintf(`{"method":"item/completed","params":{"threadId":"1","turnId":"T3","completedAtMs":1234,"item":%s}}`, live)
						if !scenario.outside && !scenario.historyOutput {
							corrected := run.nextEvent(t)
							require.Equal(t, agent.EventAgentToolResult, corrected.Type(), "buffered completion must correct the retained result before the barrier")
							require.Equal(t, retained.ItemID, corrected.ItemID)
							require.NotEqual(t, retained.EventID, corrected.EventID)
							require.Nil(t, corrected.Replay)
							require.Equal(t, "item/completed", checkpointEventMeta(t, corrected)["method"])
							result := corrected.Payload.(agent.ToolResultPayload)
							require.Equal(t, payload.ToolCallID, result.ToolCallID)
							require.Equal(t, payload.Status, result.Status)
							require.Equal(t, toolName, result.ToolName)
							require.Equal(t, new(int32(0)), result.ExitCode)
							require.Equal(t, new(float64(4)), result.DurationMs)
							require.NotNil(t, result.RawOutput)
							require.Equal(t, "original", *result.RawOutput)
							require.Equal(t, []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "original"}}}, result.Content)
							if native {
								require.NotNil(t, corrected.Native)
								require.JSONEq(t, raw, string(corrected.Native.Raw))
							} else {
								require.Nil(t, corrected.Native)
							}
						} else if native {
							consumed := run.nextEvent(t)
							require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventConsumed}, consumed.Payload)
							require.NotNil(t, consumed.Native)
							require.JSONEq(t, raw, string(consumed.Native.Raw))
						}
						run.expect(t, "T4", "barrier", agent.EventAgentMessage)
						synctest.Wait()
						require.Empty(t, next.resumes)
						require.Empty(t, next.pages)
						require.Empty(t, first.inputs)
						require.Empty(t, next.inputs)
					})
				})
			}
		}
	}
}

func checkpointCommandSource(item, source string) string {
	if source == "" {
		return item
	}
	return fmt.Sprintf(`%s,"source":%q}`, strings.TrimSuffix(item, "}"), source)
}

func TestCheckpointCommandResultCorrectionInterleaved(t *testing.T) {
	withCheckpoint(t, func(t *testing.T, run *checkpointRun) {
		first, next := &run.peers[0], &run.peers[1]
		command := func(id, status, output string) string {
			return fmt.Sprintf(`{"type":"commandExecution","id":%q,"command":"run","cwd":"/test","commandActions":[],"status":%q,"aggregatedOutput":%q}`, id, status, output)
		}
		first.notifyItem(t, "1", "T3", "started", checkpointCommandSource(command("x", "inProgress", ""), "unifiedExecStartup"))
		x := run.nextEvent(t)
		first.notifyItem(t, "1", "T3", "started", checkpointCommandSource(command("y", "inProgress", ""), "unifiedExecInteraction"))
		y := run.nextEvent(t)
		require.NoError(t, first.replies.Close())
		synctest.Wait()
		require.Len(t, next.resumes, 1)
		for _, entry := range [][3]string{{"T3", "x", "B"}, {"T3", "x", "B"}, {"T3", "y", "B"}, {"T4", "x", "B"}, {"T3", "x", "A"}} {
			next.notifyItem(t, "1", entry[0], "completed", command(entry[1], "completed", entry[2]))
		}
		next.notifyLifecycle(t, `{"method":"thread/started","params":{"thread":{"id":"child-a","parentThreadId":"1"}}}`)
		next.notifyItem(t, "child-a", "T3", "completed", command("history", "completed", "A"))
		next.notifyItem(t, "1", "T3", "completed", command("history", "completed", "B"))
		next.notifyItem(t, "1", "T4", "completed", command("history", "completed", "A"))
		next.notifyItem(t, "1", "T4", "completed", checkpointMessage("barrier"))
		synctest.Wait()
		xHistory, yHistory := command("x", "completed", "A"), command("y", "completed", "A")
		history := command("history", "completed", "A")
		next.resumePage(t, `{"data":[`+checkpointTurn("T4", xHistory, history)+","+checkpointTurn("T3", xHistory, yHistory, checkpointCommandSource(history, "unifiedExecStartup"))+`]}`)

		var calls [][2]string
		var results [][3]string
		ids := make(map[string]bool)
		for {
			event := run.nextEvent(t)
			if event.Type() == agent.EventAgentMessage {
				require.Equal(t, "barrier", checkpointEventMeta(t, event)["itemId"])
				break
			}
			payload, ok := event.Payload.(agent.ToolResultPayload)
			if !ok {
				require.Equal(t, agent.EventAgentToolCall, event.Type())
				call := event.Payload.(agent.ToolCallPayload)
				calls = append(calls, [2]string{event.ItemID, call.ToolName})
				continue
			}
			require.False(t, ids[event.EventID])
			ids[event.EventID] = true
			require.NotNil(t, payload.RawOutput)
			results = append(results, [3]string{event.ItemID, payload.ToolName, (*payload.RawOutput).(string)})
		}
		require.Equal(t, [][3]string{
			{x.ItemID, "exec_command", "A"},
			{y.ItemID, "write_stdin", "A"},
			{":T3:history", "exec_command", "A"},
			{":T4:x", "commandExecution", "A"},
			{":T4:history", "commandExecution", "A"},
			{x.ItemID, "exec_command", "B"},
			{y.ItemID, "write_stdin", "B"},
			{":T4:x", "commandExecution", "B"},
			{x.ItemID, "exec_command", "A"},
			{"child-a:T3:history", "commandExecution", "A"},
			{":T3:history", "exec_command", "B"},
		}, results)
		require.Equal(t, [][2]string{
			{x.ItemID, "exec_command"},
			{y.ItemID, "write_stdin"},
			{":T3:history", "exec_command"},
			{":T4:x", "commandExecution"},
			{":T4:history", "commandExecution"},
		}, calls)
		synctest.Wait()
		next.notifyItem(t, "1", "T3", "completed", command("x", "completed", "C"))
		require.Equal(t, "stale_native_turn", run.nextEvent(t).Payload.(agent.SessionErrorPayload).Reason)
		require.Empty(t, first.inputs)
		require.Empty(t, next.inputs)
	})
}

func TestCheckpointCommandPayloadIsolation(test *testing.T) {
	const finished = `{"type":"commandExecution","id":"cmd","command":"run","cwd":"/test","commandActions":[],"status":"completed","exitCode":0,"durationMs":4,"aggregatedOutput":"original"}`
	withCheckpoint(test, func(test *testing.T, run *checkpointRun) {
		first, next := &run.peers[0], &run.peers[1]
		first.notifyItem(test, "1", "T3", "completed", checkpointMessage("seen"))
		run.expect(test, "T3", "seen", agent.EventAgentMessage)
		require.NoError(test, first.replies.Close())
		next.resumePage(test, `{"data":[`+checkpointTurn("T3", checkpointMessage("seen"), finished)+`]}`)

		call, ok := run.nextEvent(test).Payload.(agent.ToolCallPayload)
		require.True(test, ok)
		require.Equal(test, "cmd", call.ToolCallID)
		callInput, ok := call.RawInput.(map[string]any)
		require.True(test, ok)
		require.Len(test, call.Content, 1)
		require.NotNil(test, call.Content[0].Text)
		require.NotNil(test, call.ExitCode)
		require.NotNil(test, call.DurationMs)
		callInput["command"] = "edited call"
		call.Content[0].Text.Text = "edited call"
		*call.ExitCode = 7
		*call.DurationMs = 80

		result, ok := run.nextEvent(test).Payload.(agent.ToolResultPayload)
		require.True(test, ok)
		require.Equal(test, call.ToolCallID, result.ToolCallID)
		require.NotNil(test, result.RawInput)
		resultInput, ok := (*result.RawInput).(map[string]any)
		require.True(test, ok)
		require.NotNil(test, result.RawOutput)
		require.Len(test, result.Content, 1)
		require.NotNil(test, result.Content[0].Text)
		require.NotNil(test, result.ExitCode)
		require.NotNil(test, result.DurationMs)
		assert.Equal(test, "run", resultInput["command"])
		assert.Equal(test, "original", *result.RawOutput)
		assert.Equal(test, *result.RawOutput, result.Content[0].Text.Text)
		assert.Equal(test, int32(0), *result.ExitCode)
		assert.InDelta(test, 4, *result.DurationMs, 0)

		resultInput["command"] = "edited result"
		result.Content[0].Text.Text = "edited result"
		*result.ExitCode = 9
		*result.DurationMs = 90
		assert.Equal(test, "edited call", callInput["command"])
		assert.Equal(test, "edited call", call.Content[0].Text.Text)
		assert.Equal(test, int32(7), *call.ExitCode)
		assert.InDelta(test, 80, *call.DurationMs, 0)
	})
}

func TestCheckpointMissingTurn(t *testing.T) {
	for _, anchor := range []string{"T2", "T1"} {
		t.Run(anchor, func(t *testing.T) {
			withCheckpoint(t, func(t *testing.T, test *checkpointRun) {
				first, next := &test.peers[0], &test.peers[1]
				for _, turn := range []string{"T2", "T3"} {
					first.notifyItem(t, "1", turn, "completed", checkpointMessage("same"))
					test.expect(t, turn, "same", agent.EventAgentMessage)
				}
				require.NoError(t, first.replies.Close())
				next.resumePage(t, `{"data":[`+checkpointTurn("T5", checkpointMessage("five"))+`,`+checkpointTurn("T4", checkpointMessage("four"))+`,`+checkpointTurn(anchor, checkpointMessage("excluded"))+`],"nextCursor":null}`)
				next.notifyItem(t, "1", "T5", "completed", checkpointMessage("live"))
				if anchor == "T2" {
					test.expect(t, "T4", "four", agent.EventAgentMessage)
					test.expect(t, "T5", "five", agent.EventAgentMessage)
				}
				test.expect(t, "T5", "live", agent.EventAgentMessage)
			})
		})
	}
}

func TestCheckpointResumeBoundary(t *testing.T) {
	for _, scenario := range []string{"legacy", "absent", "summary", "no-checkpoint"} {
		t.Run(scenario, func(t *testing.T) {
			withCheckpoint(t, func(t *testing.T, test *checkpointRun) {
				first, next := &test.peers[0], &test.peers[1]
				if scenario != "no-checkpoint" {
					first.notifyItem(t, "1", "T3", "completed", checkpointMessage("old"))
					test.expect(t, "T3", "old", agent.EventAgentMessage)
				}
				require.NoError(t, first.replies.Close())
				synctest.Wait()
				require.Len(t, next.resumes, 1)
				response := recoveryResult("1")
				switch scenario {
				case "summary":
					next.resumePage(t, `{"data":[{"id":"T3","items":[],"itemsView":"summary","status":"completed"}]}`)
					require.Equal(t, agent.ErrorUnavailable, agent.CodeOf(test.session.Wait(t.Context())))
					return
				case "legacy":
					turns := checkpointTurn("T3", checkpointMessage("old"), checkpointMessage("missed")) + "," + checkpointTurn("T4", checkpointMessage("later"))
					response = strings.Replace(response, `"turns":[]`, `"turns":[`+turns+`]`, 1)
				case "no-checkpoint":
					response = strings.Replace(response, `"thread":`, `"initialTurnsPage":{"data":[`+checkpointTurn("T4", checkpointMessage("skip"))+`],"nextCursor":"unused"},"thread":`, 1)
				}
				next.respond(<-next.resumes, `"result":`+response)
				next.notifyItem(t, "1", "T4", "completed", checkpointMessage("live"))
				if scenario == "legacy" {
					test.expect(t, "T3", "missed", agent.EventAgentMessage)
					test.expect(t, "T4", "later", agent.EventAgentMessage)
				}
				test.expect(t, "T4", "live", agent.EventAgentMessage)
				require.Empty(t, next.pages)
			})
		})
	}
}

func TestCheckpointPagingFailure(t *testing.T) {
	for _, scenario := range []string{"missing", "cycle", "retry", "deadline"} {
		t.Run(scenario, func(t *testing.T) {
			withCheckpoint(t, func(t *testing.T, test *checkpointRun) {
				first, next := &test.peers[0], &test.peers[1]
				first.notifyItem(t, "1", "T3", "completed", checkpointMessage("old"))
				test.expect(t, "T3", "old", agent.EventAgentMessage)
				start := time.Now()
				require.NoError(t, first.replies.Close())
				next.resumePage(t, `{"data":[],"nextCursor":"older"}`)
				request := next.page(t, "older")
				switch scenario {
				case "deadline":
					require.ErrorIs(t, test.session.Wait(t.Context()), context.DeadlineExceeded)
					require.Equal(t, 30*time.Second, time.Since(start))
				case "retry":
					next.respond(request, `"error":{"code":-32001,"message":"busy"}`)
					synctest.Wait()
					test.core.recoveries.checkSlots(t, 0, false)
					time.Sleep(time.Second)
					next.resumePage(t, `{"data":[`+checkpointTurn("T3", checkpointMessage("missed"))+`]}`)
					test.expect(t, "T3", "missed", agent.EventAgentMessage)
				default:
					body := `"result":{"data":[]`
					if scenario == "cycle" {
						body += `,"nextCursor":"older"`
					}
					next.respond(request, body+`}`)
					err := test.session.Wait(t.Context())
					require.Equal(t, agent.ErrorUnavailable, agent.CodeOf(err))
					require.ErrorContains(t, errors.Unwrap(err), "history")
				}
			})
		})
	}
}

func TestRecoveryBuffer(t *testing.T) {
	for _, scenario := range []string{"count", "bytes", "close", "disconnect"} {
		t.Run(scenario, func(t *testing.T) {
			withCheckpoint(t, func(t *testing.T, test *checkpointRun) {
				ctx := t.Context()
				first, next := &test.peers[0], &test.peers[1]
				next.prefix = "other-"
				first.notifyItem(t, "1", "T3", "completed", checkpointMessage("old"))
				synctest.Wait()
				require.NoError(t, first.replies.Close())
				next.resumePage(t, `{"data":[],"nextCursor":"older"}`)
				request := next.page(t, "older")
				count, size := 1030, 1
				if scenario == "bytes" || scenario == "close" {
					count, size = 68, 256<<10
				}
				text := strings.Repeat("x", size)
				var stats runtime.MemStats
				var peak uint64
				sample := func() {
					runtime.ReadMemStats(&stats)
					peak = max(peak, stats.HeapAlloc)
				}
				sample()
				base := stats.HeapAlloc
				for index := range count {
					item := fmt.Sprintf(`{"type":"agentMessage","id":"m%d","text":%q}`, index, text)
					next.notifyItem(t, "1", "T3", "completed", item)
					if index%16 == 0 {
						sample()
					}
				}
				synctest.Wait()
				sample()
				other, err := test.core.Open(ctx, agent.OpenOptions{Cwd: "/test", Tools: agent.ToolOptions{DisableSubagents: true}})
				require.NoError(t, err)
				stream, err := other.Events()
				require.NoError(t, err)
				next.notifyItem(t, other.ID(), "T3", "completed", checkpointMessage("m0"))
				event, err := stream.Next(ctx)
				require.NoError(t, err)
				require.Equal(t, other.ID(), event.SessionID)
				require.Equal(t, "m0", event.Meta["codex"].(map[string]any)["itemId"].(string))
				require.NoError(t, other.Close(ctx))
				drained := 0
				switch scenario {
				case "close":
					require.NoError(t, test.session.Close(ctx))
					test.expect(t, "T3", "old", agent.EventAgentMessage)
				case "disconnect":
					require.NoError(t, next.replies.Close())
					fresh := &test.peers[2]
					fresh.resumePage(t, `{"data":[`+checkpointTurn("T3", checkpointMessage("fresh"))+`]}`)
					test.expect(t, "T3", "old", agent.EventAgentMessage)
					test.expect(t, "T3", "fresh", agent.EventAgentMessage)
				default:
					next.respond(request, `"result":{"data":[`+checkpointTurn("T3", checkpointMessage("history"))+`]}`)
					synctest.Wait()
					sample()
					test.expect(t, "T3", "old", agent.EventAgentMessage)
					test.expect(t, "T3", "history", agent.EventAgentMessage)
					for index := range count {
						test.expect(t, "T3", fmt.Sprintf("m%d", index), agent.EventAgentMessage)
						drained++
					}
				}
				require.NoError(t, test.session.Close(ctx))
				require.NoError(t, test.session.Wait(ctx))
				_, err = test.stream.Next(ctx)
				require.ErrorIs(t, err, io.EOF)
				synctest.Wait()
				runtime.GC()
				runtime.ReadMemStats(&stats)
				t.Logf("events=%d textBytes=%d drained=%d process HeapAlloc bytes base=%d sampledPeak=%d afterCloseGC=%d", count, count*size, drained, base, peak, stats.HeapAlloc)
			})
		})
	}
}
