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

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

func TestHandoffBufferedTurns(t *testing.T) {
	for _, snapshot := range []string{"idle", "completed", "active"} {
		t.Run(snapshot, func(t *testing.T) {
			withCheckpoint(t, func(t *testing.T, test *checkpointRun) {
				first, next := &test.peers[0], &test.peers[1]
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
					require.Equal(t, new(agent.StateIdle), idle.Payload.(agent.StateUpdatePayload).State)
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
					require.Equal(t, "T5", receipt.Target)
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
				defer func() {
					_ = test.session.Close(t.Context())
					for {
						if _, err := test.stream.Next(t.Context()); err != nil {
							return
						}
					}
				}()
				next.holdPage = make(chan struct{})
				release := sync.OnceFunc(func() { close(next.holdPage) })
				defer release()
				opened := test.session.(*session)
				calls := make(chan struct{}, 2)
				opened.dynamicTools = map[string]dynamicToolHandler{"lookup": func(context.Context, json.RawMessage) (string, error) {
					calls <- struct{}{}
					return "ok", nil
				}}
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
				switch scenario {
				case "writes":
					require.Equal(t, agent.EventSessionStateUpdate, test.nextEvent(t).Type())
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
			})
		})
	}
}

const (
	startT3    = `{"method":"turn/started","params":{"threadId":"1","turn":{"id":"T3","items":[],"status":"inProgress"}}}`
	endT3      = `{"method":"turn/completed","params":{"threadId":"1","turn":{"id":"T3","items":[],"status":"completed"}}}`
	idleStatus = `{"method":"thread/status/changed","params":{"threadId":"1","status":{"type":"idle"}}}`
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
		first.notifyLifecycle(t, startT3)
		require.Equal(t, agent.EventSessionStateUpdate, test.nextEvent(t).Type())
		first.notifyItem(t, "1", "T2", "completed", checkpointMessage("late"))
		require.Equal(t, "stale_native_turn", test.nextEvent(t).Payload.(agent.SessionErrorPayload).Reason)
		require.NoError(t, first.replies.Close())
		next.resumePage(t, `{"data":[`+checkpointTurn("T3", checkpointMessage("missing"))+`,`+checkpointTurn("T2")+`]}`)
		test.expect(t, "T3", "missing", agent.EventAgentMessage)
		require.Equal(t, new(agent.StateIdle), test.nextEvent(t).Payload.(agent.StateUpdatePayload).State)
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
				require.Equal(t, new(agent.StateIdle), state.State)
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
				defer func() {
					_ = test.session.Close(t.Context())
					for {
						if _, err := test.stream.Next(t.Context()); err != nil {
							return
						}
					}
				}()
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
					require.Equal(t, "T3", receipt.Target)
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
				require.Equal(t, agent.InterruptNoActiveWork, receipt.Result)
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
