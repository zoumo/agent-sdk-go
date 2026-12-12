package agentcodex

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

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
