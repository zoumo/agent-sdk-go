package agentcodex

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/codex"
	"github.com/zoumo/agent-sdk-go/client/codex/types"
	"github.com/zoumo/agent-sdk-go/internal/codexbridge"
)

type recoveryRequest struct {
	ID     json.RawMessage
	Method string
	Params struct {
		ThreadID, Cursor, SortDirection, ItemsView, Cwd, ProcessID string
		InitialTurnsPage                                           struct{ SortDirection, ItemsView string }
	}
}

type recoveryPeer struct {
	readMetadata  bool
	startStatus   string
	userAgent     string
	terminals     chan recoveryRequest
	holdInterrupt bool
	holdPage      chan struct{}
	unanswered    chan recoveryRequest
	holdAnswer    chan struct{}
	answers       chan recoveryRequest
	prefix        string
	inputs        chan recoveryRequest
	resumes       chan recoveryRequest
	pages         chan recoveryRequest
	replies       *io.PipeWriter
}

func recoveryResult(id string) string {
	return fmt.Sprintf(`{"thread":{"id":%q,"sessionId":"tree","cliVersion":"synthetic","createdAt":1,"updatedAt":1,"cwd":"/test","ephemeral":false,"modelProvider":"synthetic","preview":"","projectId":null,"source":"appServer","status":{"type":"idle"},"turns":[]},"approvalPolicy":"never","approvalsReviewer":"user","cwd":"/test","model":"synthetic","modelProvider":"synthetic","sandbox":{"type":"dangerFullAccess"}}`, id)
}

func (peer *recoveryPeer) respond(request recoveryRequest, body string) {
	_, _ = fmt.Fprintf(peer.replies, "{\"id\":%s,%s}\n", request.ID, body)
}

func (peer *recoveryPeer) dial(ctx context.Context) (*codex.Client, error) {
	output, replies := io.Pipe()
	requests, input := io.Pipe()
	peer.replies = replies
	peer.inputs = make(chan recoveryRequest, 4)
	peer.answers = make(chan recoveryRequest, 4)
	peer.resumes = make(chan recoveryRequest, 16)
	peer.pages = make(chan recoveryRequest, 16)
	go func() {
		defer requests.Close()
		defer replies.Close()
		decoder := json.NewDecoder(requests)
		count := 0
		for {
			var request recoveryRequest
			if decoder.Decode(&request) != nil {
				return
			}
			switch request.Method {
			case "initialize":
				userAgent := peer.userAgent
				if userAgent == "" {
					userAgent = "test"
				}
				peer.respond(request, fmt.Sprintf(`"result":{"userAgent":%q,"codexHome":"/test","platformFamily":"unix","platformOs":"linux"}`, userAgent))
			case "thread/backgroundTerminals/list", "thread/backgroundTerminals/terminate":
				if peer.terminals != nil {
					peer.terminals <- request
				} else {
					peer.respond(request, `"error":{"code":-32601,"message":"method not found"}`)
				}
			case "thread/start":
				count++
				result := recoveryResult(peer.prefix + strconv.Itoa(count))
				if peer.startStatus != "" {
					result = strings.Replace(result, `{"type":"idle"}`, peer.startStatus, 1)
				}
				peer.respond(request, `"result":`+result)
			case "thread/read":
				if peer.readMetadata {
					peer.respond(request, `"result":`+recoveryResult(request.Params.ThreadID))
				} else {
					peer.respond(request, `"error":{"code":-32601,"message":"method not found"}`)
				}
			case "thread/resume":
				peer.resumes <- request
			case "thread/turns/list":
				peer.pages <- request
				if peer.holdPage != nil {
					<-peer.holdPage
				}
			case "turn/start":
				peer.inputs <- request
				if peer.holdAnswer != nil {
					peer.respond(request, `"result":{"turn":{"id":"active","items":[],"status":"inProgress"}}`)
					<-peer.holdAnswer
				}
			case "":
				peer.answers <- request
			case "thread/unsubscribe":
				if peer.unanswered != nil {
					peer.unanswered <- request
					continue
				}
				peer.respond(request, `"result":{"status":"unsubscribed"}`)
			case "turn/interrupt":
				peer.inputs <- request
				if !peer.holdInterrupt {
					peer.respond(request, `"result":{}`)
				}
			case "thread/name/set":
				peer.respond(request, `"result":{}`)
			}
		}
	}()
	open := codexbridge.NewClient.(func(context.Context, codex.StdioOptions, codexbridge.Transport) (*codex.Client, error))
	return open(ctx, codex.StdioOptions{}, codexbridge.Transport{Reader: output, Writer: input})
}

func TestCodexCoverageStdio(t *testing.T) {
	for _, scenario := range []string{"buffered and live", "active thread"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				peer := recoveryPeer{readMetadata: true}
				core := New(Config{})
				core.dial = peer.dial
				_, err := core.Start(ctx)
				require.NoError(t, err)
				defer core.Stop(ctx)
				var opened agent.RecoverableSession
				go func() {
					opened, err = core.ResumeWithCoverage(ctx, agent.RecoveryOptions{ResumeOptions: agent.ResumeOptions{
						SessionID: "1", OpenOptions: agent.OpenOptions{Cwd: "/test", DisableNativeEvents: true, Tools: agent.ToolOptions{DisableSubagents: true}},
					}})
				}()
				synctest.Wait()
				require.Len(t, peer.resumes, 1)
				if scenario == "active thread" {
					peer.resumeActive(t, `{"data":[{"id":"T1","status":"inProgress","itemsView":"full","items":[]}],"nextCursor":null}`)
					require.ErrorContains(t, err, "history requires a settled thread")
					require.Nil(t, opened)
					return
				}

				const item = `{"type":"userMessage","id":"u1","content":[{"type":"text","text":"question"}]}`
				const attempt = "00000000-0000-4000-8000-000000000073"
				linked := strings.Replace(item, `"content":`, `"clientId":"`+attempt+`","content":`, 1)
				peer.notifyItem(t, "1", "T1", "completed", item)
				peer.notifyItem(t, "1", "T1", "completed", linked)
				peer.resumePage(t, `{"data":[`+checkpointTurn("T1", item)+`],"nextCursor":null}`)
				require.NoError(t, err)
				defer opened.Close(ctx)
				require.Equal(t, agent.HistoryCoverageComplete, opened.Coverage().Status)
				stream, err := opened.Events()
				require.NoError(t, err)
				peer.notifyItem(t, "1", "T1", "completed", linked)
				peer.notifyItem(t, "1", "T1", "completed", item)
				peer.notifyItem(t, "1", "T1", "completed", strings.Replace(item, "u1", "end", 1))
				var links []string
				for {
					ev, err := stream.Next(ctx)
					require.NoError(t, err)
					row, err := agent.ProjectUser(agent.UserObservation{Event: &ev}, nil)
					require.NoError(t, err)
					require.NotNil(t, row)
					require.False(t, row.CountsAsMainlineHuman())
					if row.NativeItemID == "end" {
						break
					}
					require.Equal(t, "u1", row.NativeItemID)
					links = append(links, row.Link)
				}
				require.Equal(t, []string{"", attempt}, links)
			})
		})
	}
}

func TestRootSnapshotWithoutTurn(t *testing.T) {
	for _, entry := range []string{"start", "resume", "reconnect"} {
		for _, test := range []struct {
			name, status string
			want         agent.SessionState
		}{
			{"idle", `{"type":"idle"}`, agent.StateIdle},
			{"active", `{"type":"active","activeFlags":[]}`, agent.StateRunning},
			{"approval", `{"type":"active","activeFlags":["waitingOnApproval"]}`, agent.StateRequiresAction},
			{"input", `{"type":"active","activeFlags":["waitingOnUserInput"]}`, agent.StateRequiresAction},
			{"notLoaded", `{"type":"notLoaded"}`, agent.StateUnknown},
			{"unknown", `{"type":"future"}`, agent.StateUnknown},
		} {
			t.Run(entry+"/"+test.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					ctx := t.Context()
					var first, peer recoveryPeer
					core := New(Config{Connect: Endpoint("unix:///tmp/test.sock")})
					core.dial = func(ctx context.Context) (*codex.Client, error) {
						if entry == "reconnect" && first.replies == nil {
							return first.dial(ctx)
						}
						return peer.dial(ctx)
					}
					peer.startStatus = test.status
					_, err := core.Start(ctx)
					require.NoError(t, err)
					defer core.Stop(ctx)
					opts := agent.OpenOptions{Cwd: "/test", Tools: agent.ToolOptions{DisableSubagents: true}}
					var opened agent.Session
					if entry == "resume" {
						go func() { opened, err = core.Resume(ctx, agent.ResumeOptions{SessionID: "1", OpenOptions: opts}) }()
					} else {
						opened, err = core.Open(ctx, opts)
						require.NoError(t, err)
						if entry == "reconnect" {
							require.NoError(t, first.replies.Close())
							synctest.Wait()
							require.Equal(t, agent.StateUnknown, opened.Status().State)
						}
					}
					if entry != "start" {
						synctest.Wait()
						require.Len(t, peer.resumes, 1)
						peer.respond(<-peer.resumes, `"result":`+strings.Replace(recoveryResult("1"), `{"type":"idle"}`, test.status, 1))
						synctest.Wait()
					}
					require.NoError(t, err)
					defer opened.Close(ctx)
					require.Equal(t, test.want, opened.Status().State)
					if entry == "reconnect" && test.want == agent.StateUnknown {
						time.Sleep(time.Second)
						synctest.Wait()
						require.Len(t, peer.resumes, 1)
						return
					}
					stream, err := opened.Events()
					require.NoError(t, err)
					run := checkpointRun{stream: stream}
					if entry == "reconnect" && test.want != agent.StateIdle {
						update := run.nextEvent(t).Payload.(agent.StateUpdatePayload)
						require.Equal(t, agent.StateIdle, update.PreviousState)
						require.Equal(t, test.want, update.State)
					}
					peer.notifyLifecycle(t, strings.Replace(idleStatus, "idle", "notLoaded", 1))
					update := run.nextEvent(t).Payload.(agent.StateUpdatePayload)
					require.Equal(t, test.want, update.PreviousState)
					require.Equal(t, agent.StateUnknown, update.State)
					require.Equal(t, update.State, opened.Status().State)
				})
			})
		}
	}
}

func TestInterruptDispatchBeforeRecovery(t *testing.T) {
	withCheckpoint(t, func(t *testing.T, test *checkpointRun) {
		peer := &test.peers[0]
		peer.holdInterrupt = true
		peer.notifyLifecycle(t, startT3)
		require.Equal(t, agent.EventSessionStateUpdate, test.nextEvent(t).Type())
		type outcome struct {
			receipt agent.InterruptReceipt
			err     error
		}
		results := make(chan outcome, 1)
		for _, rejected := range []bool{true, false} {
			go func() {
				receipt, err := test.session.Interrupt(t.Context(), agent.InterruptOptions{OncePerTarget: !rejected})
				results <- outcome{receipt, err}
			}()
			synctest.Wait()
			require.Len(t, peer.inputs, 1)
			request := <-peer.inputs
			require.Equal(t, "turn/interrupt", request.Method)
			want := agent.InterruptReceipt{Acceptance: agent.Acceptance{Sent: new(true)}}
			code := agent.ErrorOutcomeUnknown
			if rejected {
				peer.respond(request, `"error":{"code":-32602,"message":"refused"}`)
				want.Acceptance.NativeAccepted = new(false)
				code = agent.ErrorNativeRejected
			} else {
				require.NoError(t, peer.replies.Close())
			}
			got := <-results
			require.Equal(t, code, agent.CodeOf(got.err))
			require.Equal(t, want, got.receipt)
		}
		synctest.Wait()
		next := &test.peers[1]
		require.Empty(t, next.inputs)
		pending, err := test.session.Interrupt(t.Context(), agent.InterruptOptions{OncePerTarget: true})
		require.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(err))
		require.Equal(t, new(true), pending.Acceptance.Sent)
		next.resumeActive(t, `{"data":[{"id":"T3","status":"inProgress","items":[]}]}`)
		repeated, err := test.session.Interrupt(t.Context(), agent.InterruptOptions{OncePerTarget: true})
		require.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(err))
		require.Equal(t, new(true), repeated.Acceptance.Sent)
		require.Empty(t, next.inputs)
	})
}

func TestSessionRecoveryAnswerInFlight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		core := New(Config{Connect: Endpoint("unix:///tmp/test.sock")})
		first := recoveryPeer{holdAnswer: make(chan struct{})}
		defer close(first.holdAnswer)
		var next recoveryPeer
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
		stream, err := opened.Events()
		require.NoError(t, err)
		_, err = opened.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "run"}}}})
		require.NoError(t, err)
		const approval = `{"id":"same","method":"item/commandExecution/requestApproval","params":{"threadId":"1","turnId":"active","itemId":"cmd","startedAtMs":1700000200000,"command":"echo hello","cwd":"/test","availableDecisions":["accept","decline"]}}` + "\n"
		pending := func() agent.InteractionRef {
			t.Helper()
			synctest.Wait()
			events, err := opened.(agent.PendingInteractionReader).PendingInteractions()
			require.NoError(t, err)
			require.Len(t, events, 1)
			return events[0].Payload.(agent.InteractionRequestedPayload).Interaction
		}
		_, err = io.WriteString(first.replies, approval)
		require.NoError(t, err)
		old := pending()
		answer := agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "allow-once"}
		result := make(chan error, 1)
		go func() {
			_, err := opened.Answer(ctx, old, answer)
			result <- err
		}()
		synctest.Wait()
		require.Empty(t, result)
		require.NoError(t, first.replies.Close())
		require.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(<-result))
		synctest.Wait()
		require.Len(t, next.resumes, 1)
		resumed := strings.Replace(recoveryResult("1"), `"type":"idle"`, `"type":"active","activeFlags":[]`, 1)
		resumed = strings.Replace(resumed, `"turns":[]`, `"turns":[{"id":"active","items":[],"status":"inProgress"}]`, 1)
		next.respond(<-next.resumes, `"result":`+resumed)
		_, err = io.WriteString(next.replies, approval)
		require.NoError(t, err)
		fresh := pending()
		require.NotEqual(t, old, fresh)
		require.Empty(t, next.answers)
		for {
			event, err := stream.Next(ctx)
			require.NoError(t, err)
			if closed, ok := event.Payload.(agent.InteractionClosedPayload); ok {
				require.Equal(t, old, closed.Interaction)
				require.Equal(t, agent.ErrorReasonAnswerOutcomeUnknown, closed.Reason)
				break
			}
		}
		_, err = opened.Answer(ctx, fresh, answer)
		require.NoError(t, err)
		synctest.Wait()
		require.Len(t, next.answers, 1)
		require.NoError(t, opened.Close(ctx))
		for {
			event, err := stream.Next(ctx)
			if err != nil {
				require.ErrorIs(t, err, io.EOF)
				break
			}
			if closed, ok := event.Payload.(agent.InteractionClosedPayload); ok {
				require.Equal(t, fresh, closed.Interaction)
				require.Equal(t, agent.InteractionAnswered, closed.Outcome)
			}
		}
	})
}

func TestSessionRecoveryPermanentFailure(t *testing.T) {
	for name, body := range map[string]string{
		"archived path": `"result":` + strings.Replace(recoveryResult("1"), `"turns":[]`, `"path":"/test/archived_sessions/1.jsonl","turns":[]`, 1),
		"archived":      `"error":{"code":-32001,"message":"thread archived"}`,
		"cwd":           `"result":` + strings.Replace(recoveryResult("1"), "/test", "/other", 1),
		"changed":       `"result":` + strings.ReplaceAll(recoveryResult("1"), "/test", "/other"),
		"permissions":   `"result":` + strings.Replace(recoveryResult("1"), "never", "on-request", 1),
		"session":       `"result":` + strings.Replace(recoveryResult("1"), "tree", "other", 1),
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				core := New(Config{Connect: Endpoint("ws://127.0.0.1")})
				var first, next recoveryPeer
				core.dial = func(ctx context.Context) (*codex.Client, error) {
					if first.replies == nil {
						return first.dial(ctx)
					}
					return next.dial(ctx)
				}
				_, err := core.Start(ctx)
				require.NoError(t, err)
				defer core.Stop(ctx)
				open := agent.OpenOptions{Cwd: "/test", Tools: agent.ToolOptions{DisableSubagents: true}}
				opened, err := core.Open(ctx, open)
				require.NoError(t, err)
				defer opened.Close(ctx)
				stream, err := opened.Events()
				require.NoError(t, err)
				inputResult := make(chan error, 1)
				go func() {
					_, err := opened.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "once"}}}})
					inputResult <- err
				}()
				synctest.Wait()
				require.Len(t, first.inputs, 1)
				start := time.Now()
				require.NoError(t, first.replies.Close())
				require.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(<-inputResult))
				synctest.Wait()
				require.Len(t, next.resumes, 1)
				resume := <-next.resumes
				next.respond(resume, body)
				terminal := opened.Wait(ctx)
				require.Error(t, terminal)
				require.Zero(t, time.Since(start))
				_, err = stream.Next(ctx)
				require.Same(t, terminal, err)
				next.respond(resume, `"result":`+recoveryResult("1"))
				synctest.Wait()
				require.Same(t, terminal, opened.Wait(ctx))
				require.Empty(t, next.inputs)
				require.Empty(t, next.resumes)
				fresh, err := core.Open(ctx, open)
				require.NoError(t, err)
				require.NoError(t, fresh.Close(ctx))
			})
		})
	}
}

func TestSessionRecoveryClosingUnsubscribe(t *testing.T) {
	const closing = `"error":{"code":-32001,"message":"thread is closing"}`
	for scenario, failure := range map[string]string{
		"recovers":            closing,
		"deadline":            closing,
		"close in backoff":    closing,
		"other code":          `"error":{"code":-32603,"message":"thread is closing"}`,
		"permanent rejection": `"error":{"code":-32001,"message":"permission denied while closing"}`,
		"unknown outcome":     "",
	} {
		t.Run(scenario, func(t *testing.T) {
			withCheckpoint(t, func(t *testing.T, test *checkpointRun) {
				ctx := t.Context()
				first, next := &test.peers[0], &test.peers[1]
				next.unanswered = make(chan recoveryRequest, 2)
				start := time.Now()
				require.NoError(t, first.replies.Close())
				synctest.Wait()
				require.Len(t, next.resumes, 1)
				next.respond(<-next.resumes, closing)
				synctest.Wait()
				require.Len(t, next.unanswered, 1)
				cleanup := <-next.unanswered
				require.Equal(t, test.session.ID(), cleanup.Params.ThreadID)
				if failure == "" {
					time.Sleep(codex.DefaultLimits().ShutdownTimeout)
					synctest.Wait()
					next.respond(cleanup, closing)
				} else {
					next.respond(cleanup, failure)
				}
				synctest.Wait()
				client, err := test.core.NativeClient()
				require.NoError(t, err)
				options := codex.SessionOptions{Client: client, Resume: &types.ThreadResumeParams{ThreadID: test.session.ID()}}
				other, cancel := context.WithTimeout(ctx, time.Second)
				defer cancel()
				for _, caller := range []context.Context{ctx, context.WithValue(other, codexbridge.RecoveryKey{}, true)} {
					_, err = codex.Open(caller, options)
					require.ErrorIs(t, err, codex.ErrOwnershipConflict)
				}
				require.Empty(t, next.resumes)
				if scenario == "close in backoff" {
					require.NoError(t, test.session.Close(ctx))
					time.Sleep(time.Second)
					synctest.Wait()
					require.Empty(t, next.resumes)
					_, err = codex.Open(ctx, options)
					require.ErrorIs(t, err, codex.ErrOwnershipConflict)
					return
				}
				time.Sleep(time.Second)
				synctest.Wait()
				if failure != closing {
					require.Error(t, test.session.Wait(ctx))
					require.Empty(t, next.resumes)
					return
				}
				require.Len(t, next.resumes, 1)
				retry := <-next.resumes
				require.Equal(t, test.session.ID(), retry.Params.ThreadID)
				if scenario == "deadline" {
					require.ErrorIs(t, test.session.Wait(ctx), context.DeadlineExceeded)
					require.Equal(t, 30*time.Second, time.Since(start))
					return
				}
				next.unanswered = nil
				next.respond(retry, `"result":`+recoveryResult(test.session.ID()))
				synctest.Wait()
				require.NoError(t, test.session.(agent.TitleSetter).SetTitle(ctx, "recovered"))
				require.NoError(t, test.session.Close(ctx))
			})
		})
	}
}

func TestSessionRecoveryIndependentDeadlines(t *testing.T) {
	for name, options := range map[string]*ConnectOptions{"unix": Endpoint("unix:///tmp/test.sock"), "websocket": Endpoint("ws://127.0.0.1")} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				core := New(Config{Connect: options})
				var first, next recoveryPeer
				next.prefix = "new-"
				core.dial = func(ctx context.Context) (*codex.Client, error) {
					if first.replies == nil {
						return first.dial(ctx)
					}
					time.Sleep(119 * time.Second)
					return next.dial(ctx)
				}
				_, err := core.Start(ctx)
				require.NoError(t, err)
				defer core.Stop(ctx)
				sessions := map[string]agent.Session{}
				defer func() {
					for _, opened := range sessions {
						_ = opened.Close(ctx)
					}
				}()
				open := agent.OpenOptions{Cwd: "/test", Tools: agent.ToolOptions{DisableSubagents: true}}
				for range 4 {
					opened, err := core.Open(ctx, open)
					require.NoError(t, err)
					sessions[opened.ID()] = opened
				}
				_, err = io.WriteString(first.replies, `{"method":"thread/status/changed","params":{"threadId":"3","status":{"type":"active","activeFlags":[]}}}`+"\n")
				require.NoError(t, err)
				synctest.Wait()
				start := time.Now()
				require.NoError(t, first.replies.Close())
				time.Sleep(119 * time.Second)
				synctest.Wait()
				require.Len(t, next.resumes, 2)
				attemptA, attemptC := <-next.resumes, <-next.resumes
				if attemptA.Params.ThreadID == "3" {
					attemptA, attemptC = attemptC, attemptA
				}
				require.Equal(t, "3", attemptC.Params.ThreadID)
				opened, err := core.Open(ctx, open)
				require.NoError(t, err)
				require.NoError(t, opened.Close(ctx))
				time.Sleep(5 * time.Second)
				next.respond(attemptA, `"error":{"code":-32602,"message":"thread is closing"}`)
				synctest.Wait()
				require.Len(t, next.resumes, 1)
				attemptB := <-next.resumes
				require.NotEqual(t, attemptA.Params.ThreadID, attemptB.Params.ThreadID)
				next.respond(attemptC, `"result":`+recoveryResult("wrong"))
				require.ErrorIs(t, sessions["3"].Wait(ctx), codex.ErrProtocol)
				terminal := sessions[attemptA.Params.ThreadID].Wait(ctx)
				require.ErrorIs(t, terminal, context.DeadlineExceeded)
				require.Equal(t, 149*time.Second, time.Since(start))
				time.Sleep(4 * time.Second)
				next.respond(attemptB, `"result":`+recoveryResult(attemptB.Params.ThreadID))
				synctest.Wait()
				require.NoError(t, sessions[attemptB.Params.ThreadID].(agent.TitleSetter).SetTitle(ctx, "B"))
				require.Len(t, next.resumes, 1)
				attemptD := <-next.resumes
				next.respond(attemptD, `"result":`+recoveryResult(attemptD.Params.ThreadID))
				synctest.Wait()
				require.NoError(t, sessions[attemptD.Params.ThreadID].(agent.TitleSetter).SetTitle(ctx, "D"))
				require.Equal(t, 153*time.Second, time.Since(start))
				require.Same(t, terminal, sessions[attemptA.Params.ThreadID].Wait(ctx))
			})
		})
	}
}

func TestSessionRecoveryRepeatDisconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		core := New(Config{Connect: Endpoint("unix:///tmp/test.sock")})
		var peers [3]recoveryPeer
		count := 0
		core.dial = func(ctx context.Context) (*codex.Client, error) {
			count++
			if count == 3 {
				time.Sleep(15 * time.Second)
			}
			return peers[count-1].dial(ctx)
		}
		_, err := core.Start(ctx)
		require.NoError(t, err)
		defer core.Stop(ctx)
		open := agent.OpenOptions{Cwd: "/test", Tools: agent.ToolOptions{DisableSubagents: true}}
		opened, err := core.Open(ctx, open)
		require.NoError(t, err)
		defer opened.Close(ctx)
		start := time.Now()
		require.NoError(t, peers[0].replies.Close())
		synctest.Wait()
		require.Len(t, peers[1].resumes, 1)
		time.Sleep(20 * time.Second)
		require.NoError(t, peers[1].replies.Close())
		require.ErrorIs(t, opened.Wait(ctx), context.DeadlineExceeded)
		require.Equal(t, 30*time.Second, time.Since(start))
		time.Sleep(5 * time.Second)
		synctest.Wait()
		assert.Empty(t, peers[2].resumes)
		fresh, err := core.Open(ctx, open)
		require.NoError(t, err)
		require.NoError(t, fresh.Close(ctx))
	})
}
