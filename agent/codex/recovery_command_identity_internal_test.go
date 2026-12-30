package agentcodex

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventstream"
	"github.com/zoumo/agent-sdk-go/client/codex"
	ct "github.com/zoumo/agent-sdk-go/client/codex/types"
	"github.com/zoumo/agent-sdk-go/internal/queue"
)

func TestCheckpointBufferedCommandIdentity(t *testing.T) {
	const running = `{"type":"commandExecution","id":"cmd","command":"run","cwd":"/test","commandActions":[],"status":"inProgress"}`
	const finished = `{"type":"commandExecution","id":"cmd","command":"run","cwd":"/test","commandActions":[],"status":"completed","aggregatedOutput":"original"}`
	const marker = `{"method":"thread/name/updated","params":{"threadId":"1","threadName":"marker"}}`
	const startup = "unifiedExecStartup"
	const interaction = "unifiedExecInteraction"
	queued := strings.Replace(running, `"cmd"`, `"queued"`, 1)
	queuedSnapshot := strings.Replace(finished, `"cmd"`, `"queued"`, 1)
	for _, scenario := range []struct {
		name, source, toolName                 string
		preserve, pending, corrected, repeated bool
		unlisted, isolated                     bool
	}{
		{name: "startup", source: startup, toolName: "exec_command"},
		{name: "interaction correction", source: interaction, toolName: "write_stdin", corrected: true},
		{name: "retained source", source: startup, toolName: "exec_command", preserve: true},
		{name: "unsettled", source: interaction, toolName: "write_stdin", pending: true},
		{name: "repeated start", source: startup, toolName: "exec_command", repeated: true},
		{name: "first default", toolName: "commandExecution", repeated: true},
		{name: "new realtime turn", source: interaction, toolName: "write_stdin", unlisted: true},
		{name: "isolated result", source: startup, toolName: "commandExecution", isolated: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			native := scenario.repeated || scenario.corrected
			withCheckpointOptions(t, agent.OpenOptions{Cwd: "/test", DisableNativeEvents: !native}, func(t *testing.T, test *checkpointRun) {
				first, failed, retry := &test.peers[0], &test.peers[1], &test.peers[2]
				opened := test.session.(*session)
				failed.holdPage = make(chan struct{})
				unblock := sync.OnceFunc(func() { close(failed.holdPage) })
				defer unblock()
				first.notifyItem(t, "1", "T3", "completed", checkpointMessage("anchor"))
				test.expect(t, "T3", "anchor", agent.EventAgentMessage)
				require.NoError(t, first.replies.Close())

				page := `{"data":[` + checkpointTurn("T4") + `],"nextCursor":"older"}`
				rejectedTurn := "T4"
				if scenario.unlisted {
					failed.resumePage(t, page)
				} else {
					failed.resumeActive(t, strings.Replace(page, `"data":[`, `"data":[{"id":"T5","status":"inProgress","items":[]},`, 1))
					rejectedTurn = "T2"
				}
				request := failed.page(t, "older")
				if !scenario.isolated {
					failed.notifyItem(t, "1", "T5", "started", checkpointCommandSource(running, scenario.source))
				}
				var repeat, update string
				if scenario.repeated {
					repeat = running
					if scenario.source == "" {
						repeat = checkpointCommandSource(running, startup)
					}
					update = strings.Replace(repeat, `"/test"`, `"/updated"`, 1)
					failed.notifyItem(t, "1", "T5", "started", repeat)
					failed.notifyItem(t, "1", "T5", "started", update)
				}
				if !scenario.pending {
					completion := finished
					if scenario.isolated {
						completion = checkpointCommandSource(completion, scenario.source)
					}
					failed.notifyItem(t, "1", "T5", "completed", completion)
				}
				failed.notifyItem(t, "1", "T5", "completed", checkpointMessage("buffered"))
				failed.notifyLifecycle(t, fmt.Sprintf(`{"id":"stale","method":"item/commandExecution/requestApproval","params":{"threadId":"1","turnId":%q,"itemId":"cmd","startedAtMs":1700000200000,"command":"run","cwd":"/test","availableDecisions":["accept","decline"]}}`, rejectedTurn))
				if scenario.unlisted {
					failed.notifyItem(t, "1", "T5", "started", checkpointCommandSource(queued, startup))
				}
				anchor := checkpointTurn("T3", checkpointMessage("anchor"))
				failed.respond(request, `"result":{"data":[`+anchor+`]}`)

				callPayload := agent.ToolCallPayload{
					ToolCallID: "cmd", Kind: agent.ToolKindExecute, ToolName: scenario.toolName, Provider: agent.ToolProviderAgent,
					Title: "run", RawInput: map[string]any{"command": "run", "cwd": "/test"}, Status: "in_progress",
				}
				checkResult := func(event agent.Event, name, output string) {
					t.Helper()
					require.Equal(t, ":T5:cmd", event.ItemID)
					require.Equal(t, agent.ToolResultPayload{
						ToolCallID: "cmd", Kind: agent.ToolKindExecute, ToolName: name, Provider: agent.ToolProviderAgent,
						Title: "run", RawInput: new(any(map[string]any{"command": "run", "cwd": "/test"})), RawOutput: new(any(output)),
						Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: output}}}, Output: providedToolOutput(), Status: "completed",
					}, event.Payload)
				}
				var initialCall, initialResult agent.Event
				if !scenario.isolated {
					initialCall = test.nextEvent(t)
					require.Equal(t, ":T5:cmd", initialCall.ItemID)
					require.Equal(t, callPayload, initialCall.Payload)
				}
				if scenario.repeated {
					consumed := test.nextEvent(t)
					require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventConsumed}, consumed.Payload)
					require.NotNil(t, consumed.Native)
					require.JSONEq(t, fmt.Sprintf(`{"method":"item/started","params":{"threadId":"1","turnId":"T5","startedAtMs":1234,"item":%s}}`, repeat), string(consumed.Native.Raw))
					changedCall := test.nextEvent(t)
					require.Equal(t, initialCall.ItemID, changedCall.ItemID)
					require.NotEqual(t, initialCall.EventID, changedCall.EventID)
					expected := callPayload
					expected.RawInput = map[string]any{"command": "run", "cwd": "/updated"}
					require.Equal(t, expected, changedCall.Payload)
					require.NotNil(t, changedCall.Native)
					require.JSONEq(t, fmt.Sprintf(`{"method":"item/started","params":{"threadId":"1","turnId":"T5","startedAtMs":1234,"item":%s}}`, update), string(changedCall.Native.Raw))
				}
				if !scenario.pending {
					initialResult = test.nextEvent(t)
					resultName := scenario.toolName
					if scenario.isolated {
						resultName = "exec_command"
					}
					checkResult(initialResult, resultName, "original")
				}
				test.expect(t, "T5", "buffered", agent.EventAgentMessage)
				synctest.Wait()
				require.True(t, opened.reconciling)
				require.Equal(t, !scenario.unlisted, opened.overlap.turns["T5"])
				if scenario.isolated {
					require.Empty(t, opened.overlap.commandIdentities)
				}
				require.NoError(t, failed.replies.Close())
				synctest.Wait()
				unblock()

				snapshot := finished
				if scenario.preserve || scenario.repeated {
					snapshot = checkpointCommandSource(snapshot, scenario.source)
				}
				output := "original"
				if scenario.corrected {
					output = "corrected"
					snapshot = strings.Replace(snapshot, `"original"`, `"corrected"`, 1)
				}
				latest := checkpointTurn("T6", checkpointMessage("latest"))
				recovered := checkpointTurn("T5", snapshot, checkpointMessage("buffered"))
				if scenario.unlisted {
					latest = checkpointTurn("T6", finished, checkpointMessage("latest"))
					recovered = checkpointTurn("T5", snapshot, checkpointMessage("buffered"), queuedSnapshot)
				}
				history := []string{latest, recovered, anchor}
				retry.resumePage(t, `{"data":[`+strings.Join(history, ",")+`],"nextCursor":null}`)
				retry.notifyLifecycle(t, marker)
				diagnostic := test.nextEvent(t)
				require.Equal(t, agent.EventSessionError, diagnostic.Type())
				require.Equal(t, "stale_native_request", diagnostic.Payload.(agent.SessionErrorPayload).Reason)
				completedCall := test.nextEvent(t)
				require.Equal(t, ":T5:cmd", completedCall.ItemID)
				require.NotEqual(t, initialCall.EventID, completedCall.EventID)
				callPayload.Status = "completed"
				callPayload.Content = []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: output}}}
				require.Equal(t, callPayload, completedCall.Payload)
				if scenario.corrected || scenario.pending || scenario.isolated {
					result := test.nextEvent(t)
					checkResult(result, scenario.toolName, output)
					require.NotEqual(t, initialResult.EventID, result.EventID)
				}
				if scenario.unlisted {
					for _, item := range []string{":T5:queued", ":T6:cmd"} {
						call := test.nextEvent(t)
						result := test.nextEvent(t)
						require.Equal(t, item, call.ItemID)
						require.Equal(t, item, result.ItemID)
						require.Equal(t, "commandExecution", call.Payload.(agent.ToolCallPayload).ToolName)
						require.Equal(t, "commandExecution", result.Payload.(agent.ToolResultPayload).ToolName)
					}
				}
				test.expect(t, "T6", "latest", agent.EventAgentMessage)
				require.Equal(t, agent.EventSessionInfoUpdate, test.nextEvent(t).Type())
				synctest.Wait()
				require.Nil(t, opened.overlap.commandIdentities)
				require.Nil(t, opened.overlap.settledCommands)
				for _, peer := range test.peers[:3] {
					require.Empty(t, peer.inputs)
				}
			})
		})
	}
}

func TestCheckpointUnlistedCommandResultIdentity(t *testing.T) {
	const running = `{"type":"commandExecution","id":"cmd","command":"run","cwd":"/test","commandActions":[],"status":"inProgress"}`
	const finished = `{"type":"commandExecution","id":"cmd","command":"run","cwd":"/test","commandActions":[],"status":"completed","aggregatedOutput":"original"}`
	const staleApproval = `{"id":"stale","method":"item/commandExecution/requestApproval","params":{"threadId":"1","turnId":"T2","itemId":"cmd","startedAtMs":1700000200000,"command":"run","cwd":"/test","availableDecisions":["accept","decline"]}}`
	const marker = `{"method":"thread/name/updated","params":{"threadId":"1","threadName":"marker"}}`
	const startup = "unifiedExecStartup"
	const interaction = "unifiedExecInteraction"
	for _, scenario := range []struct {
		name, source, toolName, output string
		retry, listed, retain, pending bool
	}{
		{name: "same candidate duplicate", source: startup, toolName: "exec_command", output: "original"},
		{name: "same candidate correction", source: interaction, toolName: "write_stdin", output: "updated"},
		{name: "retry duplicate", source: interaction, toolName: "write_stdin", output: "original", retry: true},
		{name: "retry correction", source: startup, toolName: "exec_command", output: "corrected", retry: true},
		{name: "retry retained source", source: startup, toolName: "exec_command", output: "original", retry: true, retain: true},
		{name: "retry pending", source: interaction, toolName: "write_stdin", output: "original", retry: true, pending: true},
		{name: "listed correction", source: interaction, toolName: "write_stdin", output: "updated", listed: true},
		{name: "default correction", toolName: "commandExecution", output: "updated"},
	} {
		for _, native := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/native=%t", scenario.name, native), func(t *testing.T) {
				withCheckpointOptions(t, agent.OpenOptions{Cwd: "/test", DisableNativeEvents: !native}, func(t *testing.T, test *checkpointRun) {
					first, candidate, retry := &test.peers[0], &test.peers[1], &test.peers[2]
					opened := test.session.(*session)
					first.notifyItem(t, "1", "T3", "completed", checkpointMessage("anchor"))
					test.expect(t, "T3", "anchor", agent.EventAgentMessage)
					require.NoError(t, first.replies.Close())

					newer := checkpointTurn("T4")
					if scenario.retry {
						candidate.holdPage = make(chan struct{})
					}
					page := `{"data":[` + newer + `],"nextCursor":"older"}`
					if scenario.retry || scenario.listed {
						candidate.resumeActive(t, strings.Replace(page, `"data":[`, `"data":[{"id":"T5","status":"inProgress","items":[]},`, 1))
					} else {
						candidate.resumePage(t, page)
					}
					request := candidate.page(t, "older")
					candidate.notifyItem(t, "1", "T5", "started", checkpointCommandSource(running, scenario.source))
					if !scenario.pending {
						candidate.notifyItem(t, "1", "T5", "completed", finished)
					}
					completion := strings.Replace(finished, `"original"`, fmt.Sprintf("%q", scenario.output), 1)
					if scenario.retain {
						completion = checkpointCommandSource(completion, scenario.source)
					}
					var call, original agent.Event
					readFirst := func() {
						t.Helper()
						call = test.nextEvent(t)
						require.Equal(t, ":T5:cmd", call.ItemID)
						require.Equal(t, agent.ToolCallPayload{
							ToolCallID: "cmd", Kind: agent.ToolKindExecute, ToolName: scenario.toolName, Provider: agent.ToolProviderAgent,
							Title: "run", RawInput: map[string]any{"command": "run", "cwd": "/test"}, Status: "in_progress",
						}, call.Payload)
						if !scenario.pending {
							original = test.nextEvent(t)
							checkUnlistedCommandResult(t, original, scenario.toolName, "original")
							require.NotEqual(t, call.EventID, original.EventID)
						}
					}
					if scenario.retry {
						release := sync.OnceFunc(func() { close(candidate.holdPage) })
						defer release()
						candidate.notifyItem(t, "1", "T5", "completed", checkpointMessage("first"))
						candidate.notifyLifecycle(t, staleApproval)
						anchor := checkpointTurn("T3", checkpointMessage("anchor"))
						candidate.respond(request, `"result":{"data":[`+anchor+`]}`)
						readFirst()
						test.expect(t, "T5", "first", agent.EventAgentMessage)
						synctest.Wait()
						require.True(t, opened.reconciling)
						require.True(t, opened.overlap.turns["T5"])
						require.NoError(t, candidate.replies.Close())
						synctest.Wait()
						release()
						require.Len(t, retry.resumes, 1)
						retry.notifyItem(t, "1", "T5", "completed", completion)
						retry.notifyItem(t, "1", "T5", "completed", checkpointMessage("barrier"))
						synctest.Wait()
						retry.resumePage(t, `{"data":[`+newer+","+anchor+`],"nextCursor":null}`)
						retry.notifyLifecycle(t, marker)
						diagnostic := test.nextEvent(t)
						require.Equal(t, "stale_native_request", diagnostic.Payload.(agent.SessionErrorPayload).Reason)
					} else {
						candidate.notifyItem(t, "1", "T5", "completed", completion)
						candidate.notifyItem(t, "1", "T5", "completed", checkpointMessage("barrier"))
						candidate.respond(request, `"result":{"data":[`+checkpointTurn("T3", checkpointMessage("anchor"))+`]}`)
						candidate.notifyLifecycle(t, marker)
						readFirst()
					}
					if scenario.pending || scenario.output != "original" {
						result := test.nextEvent(t)
						checkUnlistedCommandResult(t, result, scenario.toolName, scenario.output)
						require.NotEqual(t, call.EventID, result.EventID)
						require.NotEqual(t, original.EventID, result.EventID)
					} else if native {
						consumed := test.nextEvent(t)
						require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventConsumed}, consumed.Payload)
						require.NotNil(t, consumed.Native)
						require.JSONEq(t, fmt.Sprintf(`{"method":"item/completed","params":{"threadId":"1","turnId":"T5","completedAtMs":1234,"item":%s}}`, completion), string(consumed.Native.Raw))
					}
					test.expect(t, "T5", "barrier", agent.EventAgentMessage)
					require.Equal(t, agent.EventSessionInfoUpdate, test.nextEvent(t).Type())
					synctest.Wait()
					require.Nil(t, opened.overlap.commandIdentities)
					for _, peer := range test.peers[:3] {
						require.Empty(t, peer.inputs)
					}
				})
			})
		}
	}
}

func checkUnlistedCommandResult(t *testing.T, event agent.Event, name, output string) {
	t.Helper()
	require.Equal(t, ":T5:cmd", event.ItemID)
	require.Equal(t, agent.ToolResultPayload{
		ToolCallID: "cmd", Kind: agent.ToolKindExecute, ToolName: name, Provider: agent.ToolProviderAgent,
		Title: "run", RawInput: new(any(map[string]any{"command": "run", "cwd": "/test"})), RawOutput: new(any(output)),
		Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: output}}}, Output: providedToolOutput(), Status: "completed",
	}, event.Payload)
}

func TestCheckpointRejectedCommandDoesNotRecordIdentity(t *testing.T) {
	for _, failure := range []string{"closed stream", "replay rejection"} {
		t.Run(failure, func(t *testing.T) {
			stream := eventstream.New(eventstream.Hooks{})
			t.Cleanup(stream.Discard)
			if failure == "closed stream" {
				stream.Discard()
			} else {
				stream.EnableReplay(agent.HistorySource{}, nil)
				require.NoError(t, stream.Publish([]agent.Event{{Payload: agent.ToolCallPayload{RawInput: func() {}}}}))
				require.Error(t, stream.ReplayDeliveryErr())
			}
			opened := &session{id: "1", recovery: &recoveryPlan{}, stream: stream, overlap: recoveryOverlap{
				commandIdentities: make(map[toolIdentityKey]toolIdentity),
			}}
			source := ct.EventIdentity{ThreadID: "1", TurnID: "T3", ItemID: "cmd"}
			call := agent.Event{ItemID: ":T3:cmd", Payload: agent.ToolCallPayload{
				ToolCallID: "cmd", Kind: agent.ToolKindExecute, ToolName: "exec_command", Provider: agent.ToolProviderAgent, Status: "in_progress",
			}}
			for name, publish := range map[string]func([]agent.Event) error{
				"observed": func(events []agent.Event) error {
					return opened.publishObserved(codex.Received{Source: source}, events, false)
				},
				"batch": func(events []agent.Event) error { return opened.publishObservedBatch(source, events) },
			} {
				t.Run(name, func(t *testing.T) {
					err := publish([]agent.Event{call})
					if failure == "closed stream" {
						require.ErrorIs(t, err, queue.ErrClosed)
					} else {
						require.NoError(t, err)
					}
					require.Empty(t, opened.overlap.commandIdentities)
					require.Empty(t, opened.toolIdentities)
				})
			}
		})
	}
}
