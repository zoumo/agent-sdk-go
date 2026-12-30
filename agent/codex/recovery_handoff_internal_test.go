package agentcodex

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

func TestLateCompletionKeepsCurrentCheckpoint(t *testing.T) {
	withCheckpoint(t, func(t *testing.T, test *checkpointRun) {
		peer := &test.peers[0]
		for _, frame := range []string{startT3, idleStatus, activeStatus, strings.ReplaceAll(startT3, "T3", "T4"), endT3} {
			peer.notifyLifecycle(t, frame)
			synctest.Wait()
		}
		require.Equal(t, agent.StateRunning, test.session.Status().State)
		require.Equal(t, "T4", test.session.(*session).checkpoint.current)
	})
}

func TestReusedNativeTurnRejectsOlderCompletion(t *testing.T) {
	withCheckpoint(t, func(t *testing.T, test *checkpointRun) {
		peer := &test.peers[0]
		frame := func(raw string, started int) {
			peer.notifyLifecycle(t, strings.Replace(raw, `"items":[]`, fmt.Sprintf(`"startedAt":%d,"items":[]`, started), 1))
			synctest.Wait()
		}
		for _, started := range []int{10, 20} {
			frame(startT3, started)
			frame(endT3, started)
		}
		peer.notifyLifecycle(t, activeStatus)
		frame(startT3, 30)
		frame(endT3, 10)
		require.Equal(t, agent.StateRunning, test.session.Status().State)
		frame(endT3, 30)
		require.Equal(t, agent.StateRunning, test.session.Status().State)
		peer.notifyLifecycle(t, idleStatus)
		require.Equal(t, agent.StateIdle, test.session.Status().State)
	})
}

func TestRetiredApprovalAfterReattachment(t *testing.T) {
	withCheckpoint(t, func(t *testing.T, test *checkpointRun) {
		first, next := &test.peers[0], &test.peers[1]
		for _, id := range []string{"T1", "T2", "T3"} {
			first.notifyLifecycle(t, strings.ReplaceAll(startT3, "T3", id))
			first.notifyLifecycle(t, strings.ReplaceAll(endT3, "T3", id))
			synctest.Wait()
		}
		require.NoError(t, first.replies.Close())
		next.resumePage(t, `{"data":[`+checkpointTurn("T3")+","+checkpointTurn("T2")+`]}`)
		next.notifyLifecycle(t, `{"id":"old","method":"item/commandExecution/requestApproval","params":{"threadId":"1","turnId":"T1","itemId":"cmd","startedAtMs":1700000200000,"command":"echo hello","cwd":"/test","availableDecisions":["accept","decline"]}}`)
		synctest.Wait()
		pending, err := test.session.(agent.PendingInteractionReader).PendingInteractions()
		require.NoError(t, err)
		require.Empty(t, pending)
		require.Equal(t, agent.StateIdle, test.session.Status().State)
	})
}

func TestHandoffBufferedTurns(t *testing.T) {
	for _, snapshot := range []string{"idle", "completed", "active"} {
		t.Run(snapshot, func(t *testing.T) {
			withCheckpoint(t, func(t *testing.T, test *checkpointRun) {
				first, next := &test.peers[0], &test.peers[1]
				first.notifyLifecycle(t, activeStatus)
				require.Equal(t, agent.StateRunning, test.nextEvent(t).Payload.(agent.StateUpdatePayload).State)
				first.notifyLifecycle(t, startT3)
				require.Equal(t, agent.EventSessionStateUpdate, test.nextEvent(t).Type())
				require.NoError(t, first.replies.Close())
				synctest.Wait()
				next.notifyLifecycle(t, endT3)
				for _, turn := range []string{"T4", "T3", "T4"} {
					next.notifyItem(t, "1", turn, "completed", checkpointMessage(turn))
				}
				if snapshot == "completed" {
					next.notifyLifecycle(t, strings.ReplaceAll(endT3, "T3", "T4"))
				}
				history := checkpointTurn("T4") + `,` + checkpointTurn("T3")
				if snapshot == "active" {
					next.resumeActive(t, `{"data":[{"id":"T5","status":"inProgress","items":[]},`+history+`]}`)
				} else {
					next.resumePage(t, `{"data":[`+history+`]}`)
				}
				test.expect(t, "T4", "T4", agent.EventAgentMessage)
				test.expect(t, "T3", "T3", agent.EventAgentMessage)
				if snapshot != "active" {
					require.Equal(t, "T4", test.session.(*session).checkpoint.current)
					idle := test.nextEvent(t)
					require.Equal(t, "T4", idle.Meta["codex"].(map[string]any)["turnId"])
					require.Equal(t, agent.StateIdle, idle.Payload.(agent.StateUpdatePayload).State)
					if snapshot == "completed" {
						require.Equal(t, "completed", idle.Payload.(agent.StateUpdatePayload).StopReason)
					}
				} else {
					require.Equal(t, "T5", test.session.(*session).checkpoint.current)
				}
				next.notifyLifecycle(t, `{"method":"thread/name/updated","params":{"threadId":"1","threadName":"marker"}}`)
				require.Equal(t, agent.EventSessionInfoUpdate, test.nextEvent(t).Type())
				receipt, err := test.session.Interrupt(t.Context(), agent.InterruptOptions{})
				require.NoError(t, err)
				if snapshot == "active" {
					require.Equal(t, agent.InterruptAcknowledged, receipt.Result)
				} else {
					require.Equal(t, agent.InterruptNoActiveWork, receipt.Result)
				}
			})
		})
	}
}

func TestHandoffBlockedReply(t *testing.T) {
	for _, scenario := range []string{"writes", "deadline", "disconnect", "disconnect-after-handoff", "close"} {
		t.Run(scenario, func(t *testing.T) {
			withCheckpoint(t, func(t *testing.T, test *checkpointRun) {
				first, next := &test.peers[0], &test.peers[1]
				next.holdPage = make(chan struct{})
				release := sync.OnceFunc(func() { close(next.holdPage) })
				defer release()
				opened := test.session.(*session)
				calls := make(chan struct{}, 2)
				opened.dynamicTools = map[string]dynamicToolHandler{"lookup": func(context.Context, json.RawMessage) (string, error) {
					calls <- struct{}{}
					return "ok", nil
				}}
				first.notifyLifecycle(t, activeStatus)
				require.Equal(t, agent.StateRunning, test.nextEvent(t).Payload.(agent.StateUpdatePayload).State)
				first.notifyLifecycle(t, startT3)
				require.Equal(t, agent.EventSessionStateUpdate, test.nextEvent(t).Type())
				start := time.Now()
				require.NoError(t, first.replies.Close())
				next.resumeActive(t, `{"data":[{"id":"T4","status":"inProgress","items":[]}],"nextCursor":"older"}`)
				page := next.page(t, "older")
				time.Sleep(29 * time.Second)
				const approval = `{"id":"ask","method":"item/commandExecution/requestApproval","params":{"threadId":"1","turnId":"T4","itemId":"cmd","startedAtMs":1700000200000,"command":"echo hello","cwd":"/test","availableDecisions":["accept","decline"]}}`
				if scenario == "writes" {
					next.notifyLifecycle(t, approval)
					next.notifyLifecycle(t, `{"id":"tool","method":"item/tool/call","params":{"threadId":"1","turnId":"T4","callId":"lookup-1","namespace":"sdk_dynamic","tool":"lookup","arguments":{}}}`)
				}
				next.notifyLifecycle(t, strings.NewReplacer(`"ask"`, `"stale"`, `"T4"`, `"T2"`).Replace(approval))
				next.respond(page, `"result":{"data":[`+checkpointTurn("T3")+`]}`)
				synctest.Wait()
				require.True(t, opened.reconciling)
				test.core.recoveries.checkSlots(t, 1, false)
				switch scenario {
				case "writes":
					ref := test.nextEvent(t).Payload.(agent.InteractionRequestedPayload).Interaction
					pending, err := opened.PendingInteractions()
					require.NoError(t, err)
					require.Empty(t, pending)
					require.Len(t, calls, 1)
					ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
					defer cancel()
					require.Equal(t, agent.ErrorUnavailable, agent.CodeOf(opened.SetTitle(ctx, "blocked")))
					config, err := opened.SetConfig(ctx, agent.ConfigChange{ID: agent.ConfigModel, Value: "test"})
					require.Equal(t, agent.ErrorUnavailable, agent.CodeOf(err))
					require.Equal(t, new(false), config.Acceptance.Sent)
					for _, action := range []func(context.Context) (agent.ActionReceipt, error){opened.Archive, opened.Unarchive} {
						receipt, err := action(ctx)
						require.Equal(t, agent.ErrorUnavailable, agent.CodeOf(err))
						require.Equal(t, new(false), receipt.Acceptance.Sent)
					}
					answer := agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "allow-once"}
					receipt, err := opened.Answer(ctx, ref, answer)
					require.Equal(t, agent.ErrorUnavailable, agent.CodeOf(err))
					require.Equal(t, new(false), receipt.Acceptance.Sent)
					release()
					synctest.Wait()
					pending, err = opened.PendingInteractions()
					require.NoError(t, err)
					require.Len(t, pending, 1)
					require.Equal(t, ref, pending[0].Payload.(agent.InteractionRequestedPayload).Interaction)
					_, err = opened.Answer(ctx, ref, answer)
					require.NoError(t, err)
					synctest.Wait()
					require.Len(t, next.answers, 3)
					var ids []string
					for range 3 {
						ids = append(ids, string((<-next.answers).ID))
					}
					require.ElementsMatch(t, []string{`"stale"`, `"tool"`, `"ask"`}, ids)
				case "close":
					closed := make(chan error, 1)
					go func() { closed <- opened.Close(t.Context()) }()
					synctest.Wait()
					release()
					require.NoError(t, <-closed)
					require.NoError(t, opened.Wait(t.Context()))
				case "disconnect", "disconnect-after-handoff":
					if scenario == "disconnect-after-handoff" {
						release()
						synctest.Wait()
						require.False(t, opened.reconciling)
						require.Len(t, next.answers, 1)
						start = time.Now()
					}
					client := opened.client
					require.NoError(t, next.replies.Close())
					synctest.Wait()
					require.Error(t, client.Err())
					if scenario == "disconnect" {
						release()
						synctest.Wait()
					}
					require.Len(t, test.peers[2].resumes, 1)
					fallthrough
				case "deadline":
					ctx, cancel := context.WithDeadline(t.Context(), start.Add(31*time.Second))
					defer cancel()
					require.ErrorIs(t, opened.Wait(ctx), context.DeadlineExceeded)
					require.NoError(t, ctx.Err())
					require.Equal(t, 30*time.Second, time.Since(start))
				}
				synctest.Wait()
				test.core.recoveries.checkSlots(t, 0, false)
			})
		})
	}
}

func TestCheckpointFailedHandoff(t *testing.T) {
	const running = `{"type":"commandExecution","id":"cmd","command":"run","cwd":"/test","commandActions":[],"status":"inProgress"}`
	const finished = `{"type":"commandExecution","id":"cmd","command":"run","cwd":"/test","commandActions":[],"status":"completed","aggregatedOutput":"result"}`
	for _, scenario := range []struct {
		name, historySource, toolName                    string
		startSeen, repeated, bufferedRetry, runningFirst bool
	}{
		{name: "pruned", toolName: "exec_command", startSeen: true, bufferedRetry: true},
		{name: "repeated", toolName: "exec_command", startSeen: true, repeated: true, bufferedRetry: true},
		{name: "startup first seen in history", historySource: "unifiedExecStartup", toolName: "exec_command"},
		{name: "interaction first seen in history with buffered retry", historySource: "unifiedExecInteraction", toolName: "write_stdin", repeated: true, bufferedRetry: true},
		{name: "in-progress history completes on retry", historySource: "unifiedExecInteraction", toolName: "write_stdin", bufferedRetry: true, runningFirst: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			withCheckpoint(t, func(t *testing.T, test *checkpointRun) {
				first, next, last := &test.peers[0], &test.peers[1], &test.peers[2]
				next.holdPage = make(chan struct{})
				release := sync.OnceFunc(func() { close(next.holdPage) })
				defer release()
				first.notifyItem(t, "1", "T3", "completed", checkpointMessage("original"))
				test.expect(t, "T3", "original", agent.EventAgentMessage)
				itemID := ":T3:cmd"
				if scenario.startSeen {
					first.notifyItem(t, "1", "T3", "started", checkpointCommandSource(running, "unifiedExecStartup"))
					call := test.nextEvent(t)
					require.Equal(t, scenario.toolName, call.Payload.(agent.ToolCallPayload).ToolName)
					itemID = call.ItemID
				}
				require.NoError(t, first.replies.Close())
				next.resumeActive(t, `{"data":[{"id":"T5","status":"inProgress","items":[]},`+checkpointTurn("T4", checkpointMessage("four"))+`],"nextCursor":"older"}`)
				page := next.page(t, "older")
				next.notifyItem(t, "1", "T5", "completed", checkpointMessage("live"))
				next.notifyLifecycle(t, `{"id":"stale","method":"item/commandExecution/requestApproval","params":{"threadId":"1","turnId":"T2","itemId":"cmd","startedAtMs":1700000200000,"command":"echo hello","cwd":"/test","availableDecisions":["accept","decline"]}}`)
				command := finished
				if scenario.runningFirst {
					command = running
				}
				anchor := checkpointTurn("T3", checkpointMessage("original"), checkpointCommandSource(command, scenario.historySource), checkpointMessage("three"))
				next.respond(page, `"result":{"data":[`+anchor+`]}`)
				synctest.Wait()
				recoveredCall := test.nextEvent(t)
				require.Equal(t, agent.EventAgentToolCall, recoveredCall.Type())
				require.Equal(t, "1", recoveredCall.SessionID)
				require.Equal(t, itemID, recoveredCall.ItemID)
				require.Equal(t, "cmd", checkpointEventMeta(t, recoveredCall)["itemId"])
				require.Equal(t, "T3", checkpointEventMeta(t, recoveredCall)["turnId"])
				require.Equal(t, "thread/turns/list", checkpointEventMeta(t, recoveredCall)["method"])
				require.Nil(t, recoveredCall.Replay)
				assert.Equal(t, scenario.toolName, recoveredCall.Payload.(agent.ToolCallPayload).ToolName)
				if scenario.runningFirst {
					require.Equal(t, "in_progress", recoveredCall.Payload.(agent.ToolCallPayload).Status)
				} else {
					result := test.nextEvent(t)
					require.Equal(t, itemID, result.ItemID)
					require.Equal(t, scenario.toolName, result.Payload.(agent.ToolResultPayload).ToolName)
				}
				test.expect(t, "T3", "three", agent.EventAgentMessage)
				test.expect(t, "T4", "four", agent.EventAgentMessage)
				test.expect(t, "T5", "live", agent.EventAgentMessage)
				require.True(t, test.session.(*session).reconciling)
				test.core.recoveries.checkSlots(t, 1, true)
				require.NoError(t, next.replies.Close())
				synctest.Wait()
				release()
				history := []string{checkpointTurn("T6", checkpointMessage("six"))}
				if scenario.repeated {
					history = append(history, checkpointTurn("T5", checkpointMessage("live"), checkpointMessage("missing")), checkpointTurn("T4", checkpointMessage("four")))
				}
				require.Len(t, last.resumes, 1)
				if scenario.bufferedRetry {
					last.notifyItem(t, "1", "T3", "completed", finished)
				}
				retryAnchor := checkpointTurn("T3", checkpointMessage("original"), finished, checkpointMessage("three"))
				last.resumePage(t, `{"data":[`+strings.Join(append(history, retryAnchor), ",")+`],"nextCursor":null}`)
				last.notifyLifecycle(t, `{"method":"thread/name/updated","params":{"threadId":"1","threadName":"marker"}}`)
				var items []string
				var commands []agent.Event
				for {
					event := test.nextEvent(t)
					if event.Type() == agent.EventSessionInfoUpdate {
						break
					}
					if scenario.runningFirst {
						if event.Type() == agent.EventAgentToolCall || event.Type() == agent.EventAgentToolResult {
							commands = append(commands, event)
						}
					} else {
						require.NotEqual(t, agent.EventAgentToolCall, event.Type(), "retry must not redeliver the accepted call")
						require.NotEqual(t, agent.EventAgentToolResult, event.Type(), "retry must not redeliver the accepted terminal")
					}
					if event.Type() == agent.EventAgentMessage {
						items = append(items, event.Meta["codex"].(map[string]any)["turnId"].(string)+"/"+event.Meta["codex"].(map[string]any)["itemId"].(string))
					}
				}
				if scenario.runningFirst {
					require.Len(t, commands, 2)
					completedCall, result := commands[0], commands[1]
					require.Equal(t, agent.EventAgentToolCall, completedCall.Type())
					require.Equal(t, agent.EventAgentToolResult, result.Type())
					require.Equal(t, itemID, completedCall.ItemID)
					require.Equal(t, itemID, result.ItemID)
					require.NotEqual(t, recoveredCall.EventID, completedCall.EventID)
					require.Equal(t, scenario.toolName, completedCall.Payload.(agent.ToolCallPayload).ToolName)
					require.Equal(t, "completed", completedCall.Payload.(agent.ToolCallPayload).Status)
					payload := result.Payload.(agent.ToolResultPayload)
					require.Equal(t, scenario.toolName, payload.ToolName)
					require.Equal(t, "completed", payload.Status)
					require.Equal(t, new(any("result")), payload.RawOutput)
				}
				if scenario.repeated {
					require.Equal(t, []string{"T5/missing", "T6/six"}, items)
				} else {
					require.Equal(t, []string{"T6/six"}, items)
				}
				test.core.recoveries.checkSlots(t, 0, false)
				require.Nil(t, test.session.(*session).overlap.commandIdentities)
				require.False(t, test.session.(*session).pendingCommand(toolIdentityKey{threadID: "1", turnID: "T3", itemID: "cmd"}))
			})
		})
	}
}

func TestCheckpointRetryDoesNotReopenSettledCommand(t *testing.T) {
	const running = `{"type":"commandExecution","id":"cmd","source":"unifiedExecStartup","command":"run","cwd":"/test","commandActions":[],"status":"inProgress"}`
	const finished = `{"type":"commandExecution","id":"cmd","command":"run","cwd":"/test","commandActions":[],"status":"completed","aggregatedOutput":"result"}`
	const marker = `{"method":"thread/name/updated","params":{"threadId":"1","threadName":"marker"}}`
	noSource := strings.Replace(running, `"source":"unifiedExecStartup",`, "", 1)
	corrected := strings.Replace(finished, `"result"`, `"corrected"`, 1)
	for _, scenario := range []struct {
		name, retry string
	}{
		{name: "same", retry: running},
		{name: "missing", retry: noSource},
		{name: "terminal", retry: finished},
		{name: "pending", retry: noSource},
		{name: "changed", retry: strings.Replace(noSource, `"/test"`, `"/updated"`, 1)},
		{name: "corrected", retry: noSource},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			pending := scenario.name == "pending"
			changed := scenario.name == "changed"
			correction := scenario.name == "corrected"
			withCheckpointOptions(t, agent.OpenOptions{Cwd: "/test", DisableNativeEvents: !correction}, func(t *testing.T, test *checkpointRun) {
				first, failed, retry, next := &test.peers[0], &test.peers[1], &test.peers[2], &test.peers[3]
				failed.holdPage = make(chan struct{})
				unblock := sync.OnceFunc(func() { close(failed.holdPage) })
				defer unblock()
				first.notifyItem(t, "1", "T3", "completed", checkpointMessage("anchor"))
				test.expect(t, "T3", "anchor", agent.EventAgentMessage)
				require.NoError(t, first.replies.Close())
				fourth := checkpointTurn("T4")
				if changed {
					fourth = checkpointTurn("T4", checkpointCommandSource(noSource, "unifiedExecInteraction"))
				}
				failed.resumeActive(t, `{"data":[{"id":"T5","status":"inProgress","items":[]},`+fourth+`],"nextCursor":"older"}`)
				page := failed.page(t, "older")
				if !pending {
					failed.notifyItem(t, "1", "T3", "completed", finished)
				}
				failed.notifyItem(t, "1", "T5", "completed", checkpointMessage("buffered"))
				failed.notifyLifecycle(t, `{"id":"stale","method":"item/commandExecution/requestApproval","params":{"threadId":"1","turnId":"T2","itemId":"cmd","startedAtMs":1700000200000,"command":"run","cwd":"/test","availableDecisions":["accept","decline"]}}`)
				failed.respond(page, `"result":{"data":[`+checkpointTurn("T3", checkpointMessage("anchor"), running)+`]}`)

				call := test.nextEvent(t)
				require.Equal(t, ":T3:cmd", call.ItemID)
				require.Equal(t, agent.ToolCallPayload{
					ToolCallID: "cmd", Kind: agent.ToolKindExecute, ToolName: "exec_command", Provider: agent.ToolProviderAgent,
					Title: "run", RawInput: map[string]any{"command": "run", "cwd": "/test"}, Status: "in_progress",
				}, call.Payload)
				checkResult := func(result agent.Event, output string) {
					t.Helper()
					require.Equal(t, call.ItemID, result.ItemID)
					require.NotEqual(t, call.EventID, result.EventID)
					require.Equal(t, agent.ToolResultPayload{
						ToolCallID: "cmd", Kind: agent.ToolKindExecute, ToolName: "exec_command", Provider: agent.ToolProviderAgent,
						Title: "run", RawInput: new(any(map[string]any{"command": "run", "cwd": "/test"})), RawOutput: new(any(output)),
						Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: output}}}, Output: providedToolOutput(), Status: "completed",
					}, result.Payload)
				}
				var original agent.Event
				if !pending {
					if changed {
						other := test.nextEvent(t)
						require.Equal(t, ":T4:cmd", other.ItemID)
						require.Equal(t, "write_stdin", other.Payload.(agent.ToolCallPayload).ToolName)
					}
					original = test.nextEvent(t)
					checkResult(original, "result")
				}
				test.expect(t, "T5", "buffered", agent.EventAgentMessage)
				synctest.Wait()
				require.True(t, test.session.(*session).reconciling)
				require.NoError(t, failed.replies.Close())
				synctest.Wait()
				unblock()

				latest := checkpointTurn("T6", checkpointMessage("latest"))
				if correction {
					require.Len(t, retry.resumes, 1)
					retry.notifyItem(t, "1", "T3", "completed", finished)
					retry.notifyItem(t, "1", "T3", "completed", corrected)
				}
				retry.resumePage(t, `{"data":[`+latest+","+checkpointTurn("T3", checkpointMessage("anchor"), scenario.retry)+`],"nextCursor":null}`)
				retry.notifyLifecycle(t, marker)
				diagnostic := test.nextEvent(t)
				require.Equal(t, agent.EventSessionError, diagnostic.Type())
				require.Equal(t, "stale_native_request", diagnostic.Payload.(agent.SessionErrorPayload).Reason)
				if scenario.name == "terminal" || changed {
					update := test.nextEvent(t)
					require.Equal(t, agent.EventAgentToolCall, update.Type())
					require.Equal(t, call.ItemID, update.ItemID)
					require.NotEqual(t, call.EventID, update.EventID)
					payload := update.Payload.(agent.ToolCallPayload)
					require.Equal(t, "exec_command", payload.ToolName)
					if changed {
						require.Equal(t, "in_progress", payload.Status)
						require.Equal(t, map[string]any{"command": "run", "cwd": "/updated"}, payload.RawInput)
					} else {
						require.Equal(t, "completed", payload.Status)
					}
				}
				test.expect(t, "T6", "latest", agent.EventAgentMessage)
				if correction {
					consumed := test.nextEvent(t)
					require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventConsumed}, consumed.Payload)
					require.NotNil(t, consumed.Native)
					require.Contains(t, string(consumed.Native.Raw), finished)
					update := test.nextEvent(t)
					checkResult(update, "corrected")
					require.NotEqual(t, original.EventID, update.EventID)
				}
				require.Equal(t, agent.EventSessionInfoUpdate, test.nextEvent(t).Type())
				require.NoError(t, retry.replies.Close())

				historyResult := finished
				if correction {
					historyResult = corrected
				}
				history := []string{latest}
				if changed {
					history = append(history, checkpointTurn("T4", finished))
				}
				history = append(history, checkpointTurn("T3", historyResult))
				next.resumePage(t, `{"data":[`+strings.Join(history, ",")+`],"nextCursor":null}`)
				next.notifyLifecycle(t, strings.Replace(marker, "marker", "final", 1))
				if pending {
					checkResult(test.nextEvent(t), "result")
				}
				if changed {
					other := test.nextEvent(t)
					require.Equal(t, ":T4:cmd", other.ItemID)
					require.Equal(t, "write_stdin", other.Payload.(agent.ToolResultPayload).ToolName)
				}
				require.Equal(t, agent.EventSessionInfoUpdate, test.nextEvent(t).Type(), "an accepted terminal must not be recovered again as a pending old command")
				for _, peer := range &test.peers {
					require.Empty(t, peer.inputs)
				}
			})
		})
	}
}

func TestFailedHandoffPreservesPublishedState(t *testing.T) {
	type transition struct {
		previous agent.SessionState
		current  agent.SessionState
	}
	const staleApproval = `{"id":"stale","method":"item/commandExecution/requestApproval","params":{"threadId":"1","turnId":"T2","itemId":"cmd","startedAtMs":1700000200000,"command":"echo hello","cwd":"/test","availableDecisions":["accept","decline"]}}`
	const invalidApproval = `{"id":"stale","method":"item/commandExecution/requestApproval","params":{"threadId":"1","turnId":"T2","itemId":"","startedAtMs":1700000200000,"command":"echo hello","cwd":"/test","availableDecisions":["accept","decline"]}}`
	waitingStatus := strings.Replace(activeStatus, `[]`, `["waitingOnApproval"]`, 1)
	startT5 := strings.ReplaceAll(startT3, "T3", "T5")
	for _, tc := range []struct {
		name       string
		bareActive bool
		buffered   string
		lastActive bool
		wantStatus agent.SessionState
		wantStates []transition
	}{
		{
			name:       "uncommitted-pruned",
			wantStatus: agent.StateIdle,
		},
		{
			name:       "uncommitted-repeated",
			lastActive: true,
			wantStatus: agent.StateRunning,
			wantStates: []transition{{agent.StateIdle, agent.StateRunning}},
		},
		{
			name:       "uncommitted-bare-active",
			bareActive: true,
			lastActive: true,
			wantStatus: agent.StateRunning,
			wantStates: []transition{{agent.StateIdle, agent.StateRunning}},
		},
		{
			name:       "buffered-status-published",
			buffered:   activeStatus,
			wantStatus: agent.StateIdle,
			wantStates: []transition{
				{agent.StateIdle, agent.StateRunning},
				{agent.StateRunning, agent.StateIdle},
			},
		},
		{
			name:       "buffered-waiting-status-published",
			buffered:   waitingStatus,
			lastActive: true,
			wantStatus: agent.StateRunning,
			wantStates: []transition{
				{agent.StateIdle, agent.StateRequiresAction},
				{agent.StateRequiresAction, agent.StateRunning},
			},
		},
		{
			name:       "buffered-turn-started-to-idle",
			buffered:   startT5,
			wantStatus: agent.StateIdle,
			wantStates: []transition{
				{agent.StateIdle, agent.StateRunning},
				{agent.StateRunning, agent.StateIdle},
			},
		},
		{
			name:       "buffered-turn-started-repeated",
			buffered:   startT5,
			lastActive: true,
			wantStatus: agent.StateRunning,
			wantStates: []transition{{agent.StateIdle, agent.StateRunning}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withCheckpoint(t, func(t *testing.T, test *checkpointRun) {
				first, next, last := &test.peers[0], &test.peers[1], &test.peers[2]
				next.holdPage = make(chan struct{})
				release := sync.OnceFunc(func() { close(next.holdPage) })
				defer release()

				first.notifyLifecycle(t, idleStatus)
				require.Equal(t, agent.StateIdle, test.nextEvent(t).Payload.(agent.StateUpdatePayload).State)
				first.notifyItem(t, "1", "T3", "completed", checkpointMessage("original"))
				test.expect(t, "T3", "original", agent.EventAgentMessage)
				require.NoError(t, first.replies.Close())

				nextPage := `{"data":[{"id":"T5","status":"inProgress","items":[]},` + checkpointTurn("T4", checkpointMessage("four")) + `],"nextCursor":"older"}`
				if tc.bareActive {
					nextPage = `{"data":[` + checkpointTurn("T4", checkpointMessage("four")) + `],"nextCursor":"older"}`
				}
				next.resumeActive(t, nextPage)
				page := next.page(t, "older")
				if !tc.bareActive {
					next.notifyItem(t, "1", "T5", "completed", checkpointMessage("live"))
				}
				if tc.buffered != "" {
					next.notifyLifecycle(t, tc.buffered)
					next.notifyLifecycle(t, `{"method":"thread/name/updated","params":{"threadId":"1","threadName":"barrier"}}`)
				}
				if tc.bareActive {
					next.notifyLifecycle(t, invalidApproval)
				} else {
					next.notifyLifecycle(t, staleApproval)
				}
				anchor := checkpointTurn("T3", checkpointMessage("original"), checkpointMessage("three"))
				next.respond(page, `"result":{"data":[`+anchor+`]}`)
				synctest.Wait()

				test.expect(t, "T3", "three", agent.EventAgentMessage)
				test.expect(t, "T4", "four", agent.EventAgentMessage)
				var states []transition
				if !tc.bareActive {
					for {
						event := test.nextEvent(t)
						if event.Type() == agent.EventAgentMessage {
							break
						}
						if update, ok := event.Payload.(agent.StateUpdatePayload); ok {
							states = append(states, transition{update.PreviousState, update.State})
						}
					}
				}
				if tc.buffered != "" {
					for {
						event := test.nextEvent(t)
						if event.Type() == agent.EventSessionInfoUpdate {
							break
						}
						if update, ok := event.Payload.(agent.StateUpdatePayload); ok {
							states = append(states, transition{update.PreviousState, update.State})
						}
					}
				}
				require.Equal(t, agent.StateUnknown, test.session.Status().State)
				require.True(t, test.session.(*session).reconciling)
				test.core.recoveries.checkSlots(t, 1, true)

				require.NoError(t, next.replies.Close())
				synctest.Wait()
				release()

				var lastPage string
				switch {
				case tc.bareActive:
					lastPage = `{"data":[` + checkpointTurn("T4", checkpointMessage("four")) + `,` + anchor + `],"nextCursor":null}`
				case tc.lastActive:
					lastPage = `{"data":[` + strings.Replace(checkpointTurn("T5", checkpointMessage("live")), "completed", "inProgress", 1) + `,` + checkpointTurn("T4", checkpointMessage("four")) + `,` + anchor + `],"nextCursor":null}`
				default:
					lastPage = `{"data":[` + checkpointTurn("T6", checkpointMessage("six")) + `,` + anchor + `],"nextCursor":null}`
				}
				if tc.lastActive {
					last.resumeActive(t, lastPage)
				} else {
					last.resumePage(t, lastPage)
				}
				require.Equal(t, tc.wantStatus, test.session.Status().State)
				last.notifyLifecycle(t, `{"method":"thread/name/updated","params":{"threadId":"1","threadName":"marker"}}`)
				for {
					event := test.nextEvent(t)
					if update, ok := event.Payload.(agent.StateUpdatePayload); ok {
						states = append(states, transition{update.PreviousState, update.State})
					}
					if event.Type() == agent.EventSessionInfoUpdate {
						break
					}
				}
				require.Equal(t, tc.wantStates, states)
				test.core.recoveries.checkSlots(t, 0, false)
			})
		})
	}
}

func TestSessionRecoveryRunningHandoff(t *testing.T) {
	for _, scenario := range []struct {
		name   string
		before []string
		paging []string
		after  []string
	}{
		{name: "snapshot"},
		{name: "before-resume", before: []string{startT3}},
		{name: "during-page", paging: []string{startT3}},
		{name: "active-during-page", paging: []string{activeStatus}},
		{name: "active-and-start-during-page", paging: []string{activeStatus, startT3}},
		{name: "after-handoff", paging: []string{}, after: []string{startT3}},
		{name: "active-after-handoff", after: []string{startT3, activeStatus}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			withCheckpoint(t, func(t *testing.T, test *checkpointRun) {
				first, next := &test.peers[0], &test.peers[1]
				if scenario.paging != nil {
					first.notifyItem(t, "1", "T2", "completed", checkpointMessage("anchor"))
					test.expect(t, "T2", "anchor", agent.EventAgentMessage)
				}
				first.notifyLifecycle(t, idleStatus)
				require.Equal(t, agent.StateIdle, test.nextEvent(t).Payload.(agent.StateUpdatePayload).State)
				require.NoError(t, first.replies.Close())
				synctest.Wait()
				for _, frame := range scenario.before {
					next.notifyLifecycle(t, frame)
				}
				next.resumeActive(t, `{"data":[{"id":"T3","status":"inProgress","items":[]}],"nextCursor":"older"}`)
				if scenario.paging != nil {
					request := next.page(t, "older")
					for _, frame := range scenario.paging {
						next.notifyLifecycle(t, frame)
					}
					next.respond(request, `"result":{"data":[`+checkpointTurn("T2")+`]}`)
					synctest.Wait()
				}
				for _, frame := range scenario.after {
					next.notifyLifecycle(t, frame)
				}
				next.notifyLifecycle(t, endT3)
				next.notifyLifecycle(t, `{"method":"thread/name/updated","params":{"threadId":"1","threadName":"marker"}}`)
				var updates []agent.Event
				for event := test.nextEvent(t); event.Type() != agent.EventSessionInfoUpdate; event = test.nextEvent(t) {
					updates = append(updates, event)
				}
				methods := []string{"thread/resume"}
				if len(scenario.paging) > 0 {
					methods = nil
				}
				for _, frame := range append(scenario.paging, scenario.after...) {
					if frame == activeStatus {
						methods = append(methods, "thread/status/changed")
					} else {
						methods = append(methods, "turn/started")
					}
				}
				methods = append(methods, "turn/completed")
				require.Len(t, updates, len(methods))
				previous := agent.StateIdle
				for index, method := range methods {
					meta := checkpointEventMeta(t, updates[index])
					require.Equal(t, method, meta["method"])
					if method != "thread/status/changed" {
						require.Equal(t, "T3", meta["turnId"])
					}
					state := updates[index].Payload.(agent.StateUpdatePayload)
					require.Equal(t, previous, state.PreviousState)
					require.Equal(t, agent.StateRunning, state.State)
					previous = state.State
				}
				state := updates[len(updates)-1].Payload.(agent.StateUpdatePayload)
				require.Equal(t, "completed", state.StopReason)
			})
		})
	}
}

func TestSessionRecoveryRunningTransitions(t *testing.T) {
	withCheckpoint(t, func(t *testing.T, test *checkpointRun) {
		first, middle, next := &test.peers[0], &test.peers[1], &test.peers[2]
		first.notifyLifecycle(t, idleStatus)
		require.Equal(t, agent.StateIdle, test.nextEvent(t).Payload.(agent.StateUpdatePayload).State)
		require.NoError(t, first.replies.Close())
		const activePage = `{"data":[{"id":"T3","status":"inProgress","items":[]}]}`
		middle.resumeActive(t, activePage)
		require.NoError(t, middle.replies.Close())
		next.resumeActive(t, activePage)
		next.notifyLifecycle(t, activeStatus)
		next.notifyLifecycle(t, startT3)
		next.notifyLifecycle(t, strings.Replace(activeStatus, `[]`, `["waitingOnApproval"]`, 1))
		next.notifyLifecycle(t, activeStatus)
		next.notifyLifecycle(t, endT3)
		go func() {
			next.respond(<-next.inputs, `"result":{"turn":{"id":"T4","items":[],"status":"inProgress"}}`)
		}()
		_, err := test.session.StartOrSteer(t.Context(), agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "next"}}}})
		require.NoError(t, err)
		next.notifyLifecycle(t, activeStatus)
		next.notifyLifecycle(t, strings.Replace(startT3, "T3", "T4", 1))
		for _, want := range []agent.SessionState{agent.StateRunning, agent.StateRunning, agent.StateRunning, agent.StateRequiresAction, agent.StateRunning, agent.StateRunning, agent.StateRunning} {
			require.Equal(t, want, test.nextEvent(t).Payload.(agent.StateUpdatePayload).State)
		}
		started := test.nextEvent(t)
		require.Equal(t, "T4", started.Meta["codex"].(map[string]any)["turnId"])
		require.Equal(t, agent.StateRunning, started.Payload.(agent.StateUpdatePayload).State)
	})
}

const (
	startT3      = `{"method":"turn/started","params":{"threadId":"1","turn":{"id":"T3","items":[],"status":"inProgress"}}}`
	endT3        = `{"method":"turn/completed","params":{"threadId":"1","turn":{"id":"T3","items":[],"status":"completed"}}}`
	idleStatus   = `{"method":"thread/status/changed","params":{"threadId":"1","status":{"type":"idle"}}}`
	activeStatus = `{"method":"thread/status/changed","params":{"threadId":"1","status":{"type":"active","activeFlags":[]}}}`
)

func (peer *recoveryPeer) notifyLifecycle(t *testing.T, frame string) {
	t.Helper()
	_, err := io.WriteString(peer.replies, frame+"\n")
	require.NoError(t, err)
	synctest.Wait()
}

func (peer *recoveryPeer) resumeActive(t *testing.T, page string) {
	t.Helper()
	synctest.Wait()
	require.Len(t, peer.resumes, 1)
	response := strings.Replace(recoveryResult("1"), `{"type":"idle"}`, `{"type":"active","activeFlags":[]}`, 1)
	peer.respond(<-peer.resumes, `"result":`+strings.Replace(response, `"thread":`, `"initialTurnsPage":`+page+`,"thread":`, 1))
	synctest.Wait()
}

func (test *checkpointRun) nextEvent(t *testing.T) agent.Event {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	event, err := test.stream.Next(ctx)
	require.NoError(t, err)
	return event
}

func TestCheckpointStaleDiagnostic(t *testing.T) {
	withCheckpoint(t, func(t *testing.T, test *checkpointRun) {
		first, next := &test.peers[0], &test.peers[1]
		first.notifyLifecycle(t, activeStatus)
		require.Equal(t, agent.StateRunning, test.nextEvent(t).Payload.(agent.StateUpdatePayload).State)
		first.notifyLifecycle(t, startT3)
		require.Equal(t, agent.EventSessionStateUpdate, test.nextEvent(t).Type())
		first.notifyItem(t, "1", "T2", "completed", checkpointMessage("late"))
		require.Equal(t, "stale_native_turn", test.nextEvent(t).Payload.(agent.SessionErrorPayload).Reason)
		require.NoError(t, first.replies.Close())
		next.resumePage(t, `{"data":[`+checkpointTurn("T3", checkpointMessage("missing"))+`,`+checkpointTurn("T2")+`]}`)
		test.expect(t, "T3", "missing", agent.EventAgentMessage)
		require.Equal(t, agent.StateIdle, test.nextEvent(t).Payload.(agent.StateUpdatePayload).State)
	})
}

func TestCheckpointIncompleteTools(t *testing.T) {
	for name, item := range map[string]string{
		"search": `{"type":"webSearch","id":"tool","query":"q"}`,
		"view":   `{"type":"imageView","id":"tool","path":"/test/image"}`,
		"sleep":  `{"type":"sleep","id":"tool","durationMs":100}`,
	} {
		t.Run(name, func(t *testing.T) {
			withCheckpoint(t, func(t *testing.T, test *checkpointRun) {
				first, next := &test.peers[0], &test.peers[1]
				first.notifyLifecycle(t, activeStatus)
				require.Equal(t, agent.StateRunning, test.nextEvent(t).Payload.(agent.StateUpdatePayload).State)
				first.notifyLifecycle(t, startT3)
				require.Equal(t, agent.EventSessionStateUpdate, test.nextEvent(t).Type())
				require.NoError(t, first.replies.Close())
				next.resumeActive(t, fmt.Sprintf(`{"data":[{"id":"T3","status":"inProgress","items":[%s]}]}`, item))
				test.expect(t, "T3", "tool", agent.EventAgentToolCall)
				next.notifyItem(t, "1", "T3", "completed", checkpointMessage("marker"))
				test.expect(t, "T3", "marker", agent.EventAgentMessage)
				next.notifyItem(t, "1", "T3", "completed", item)
				test.expect(t, "T3", "tool", agent.EventAgentToolResult)
			})
		})
	}
}

func TestSessionRecoveryIdleHandoff(t *testing.T) {
	for name, frame := range map[string]string{"snapshot": "", "completed": endT3, "idle": idleStatus} {
		t.Run(name, func(t *testing.T) {
			withCheckpoint(t, func(t *testing.T, test *checkpointRun) {
				first, next := &test.peers[0], &test.peers[1]
				first.notifyLifecycle(t, activeStatus)
				require.Equal(t, agent.StateRunning, test.nextEvent(t).Payload.(agent.StateUpdatePayload).State)
				first.notifyLifecycle(t, startT3)
				require.Equal(t, agent.EventSessionStateUpdate, test.nextEvent(t).Type())
				require.NoError(t, first.replies.Close())
				synctest.Wait()
				if frame != "" {
					next.notifyLifecycle(t, frame)
				} else {
					next.notifyItem(t, "1", "T3", "completed", checkpointMessage("last"))
				}
				next.resumePage(t, `{"data":[`+checkpointTurn("T3")+`]}`)
				if frame == "" {
					test.expect(t, "T3", "last", agent.EventAgentMessage)
				}
				event := test.nextEvent(t)
				require.Equal(t, agent.EventSessionStateUpdate, event.Type())
				state := event.Payload.(agent.StateUpdatePayload)
				require.Equal(t, agent.StateRunning, state.PreviousState)
				require.Equal(t, agent.StateIdle, state.State)
				if frame == endT3 {
					require.Equal(t, "completed", state.StopReason)
				}
				next.notifyLifecycle(t, `{"method":"thread/name/updated","params":{"threadId":"1","threadName":"marker"}}`)
				require.Equal(t, agent.EventSessionInfoUpdate, test.nextEvent(t).Type())
			})
		})
	}
}

func TestSessionRecoveryWorkHandoff(t *testing.T) {
	for name, frame := range map[string]string{"early-idle": "", "completed": endT3, "idle": idleStatus} {
		t.Run(name, func(t *testing.T) {
			withCheckpoint(t, func(t *testing.T, test *checkpointRun) {
				first, next := &test.peers[0], &test.peers[1]
				first.notifyItem(t, "1", "T2", "completed", checkpointMessage("anchor"))
				test.expect(t, "T2", "anchor", agent.EventAgentMessage)
				require.NoError(t, first.replies.Close())
				synctest.Wait()
				if frame == "" {
					next.notifyLifecycle(t, idleStatus)
				}
				next.resumeActive(t, `{"data":[{"id":"T3","status":"inProgress","items":[]}],"nextCursor":"older"}`)
				request := next.page(t, "older")
				if frame != "" {
					for index := range 32 {
						next.notifyItem(t, "1", "T3", "completed", checkpointMessage(strconv.Itoa(index)))
					}
					next.notifyLifecycle(t, frame)
					input := agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "no steer"}}}}
					reply, err := test.session.StartOrSteer(t.Context(), input)
					require.Equal(t, agent.ErrorUnavailable, agent.CodeOf(err))
					require.Equal(t, new(false), reply.Acceptance.Sent)
				}
				next.respond(request, `"result":{"data":[`+checkpointTurn("T2")+`]}`)
				if frame == "" {
					synctest.Wait()
					receipt, err := test.session.Interrupt(t.Context(), agent.InterruptOptions{})
					require.NoError(t, err)
					require.Equal(t, agent.InterruptReceipt{
						Result:     agent.InterruptAcknowledged,
						Acceptance: agent.Acceptance{Sent: new(true), NativeAccepted: new(true)},
					}, receipt)
					require.Len(t, next.inputs, 1)
					require.Equal(t, "turn/interrupt", (<-next.inputs).Method)
					return
				}
				test.expect(t, "T3", "0", agent.EventAgentMessage)
				receipt, err := test.session.Interrupt(t.Context(), agent.InterruptOptions{})
				if err != nil {
					require.Equal(t, agent.ErrorUnavailable, agent.CodeOf(err))
				} else {
					require.Equal(t, agent.InterruptNoActiveWork, receipt.Result)
				}
				synctest.Wait()
				receipt, err = test.session.Interrupt(t.Context(), agent.InterruptOptions{})
				require.NoError(t, err)
				require.Equal(t, agent.InterruptReceipt{Result: agent.InterruptNoActiveWork, Acceptance: agent.Acceptance{Sent: new(false)}}, receipt)
				want := agent.StateIdle
				if frame == endT3 {
					want = agent.StateRunning
				}
				require.Equal(t, want, test.session.Status().State)
				require.Empty(t, next.inputs)
			})
		})
	}
}

func TestSessionRecoveryUnansweredCleanup(t *testing.T) {
	for _, stage := range []string{"resume", "page"} {
		t.Run(stage, func(t *testing.T) {
			withCheckpoint(t, func(t *testing.T, test *checkpointRun) {
				first, next := &test.peers[0], &test.peers[1]
				next.unanswered = make(chan recoveryRequest, 2)
				first.notifyItem(t, "1", "T3", "completed", checkpointMessage("anchor"))
				test.expect(t, "T3", "anchor", agent.EventAgentMessage)
				start := time.Now()
				require.NoError(t, first.replies.Close())
				if stage == "page" {
					next.resumePage(t, `{"data":[],"nextCursor":"older"}`)
					next.page(t, "older")
				}
				require.ErrorIs(t, test.session.Wait(t.Context()), context.DeadlineExceeded)
				require.Equal(t, 30*time.Second, time.Since(start))
				time.Sleep(3 * time.Second)
				synctest.Wait()
				require.Len(t, next.unanswered, 1)
				require.Equal(t, "1", (<-next.unanswered).Params.ThreadID)
				require.ErrorIs(t, test.session.Wait(t.Context()), context.DeadlineExceeded)
			})
		})
	}
}
