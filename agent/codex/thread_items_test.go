package agentcodex

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/historyreader"
	ct "github.com/zoumo/agent-sdk-go/client/codex/types"
)

type threadItemSample struct {
	id, item, toolName, toolResult, toolStatus string
	historyCompleteness                        string
	reasoningText, reasoningSource             string
}

func TestThreadItemEntryPoints(t *testing.T) {
	checkThreadItemEntryPoints(t, []threadItemSample{
		{id: "user", item: `{"type":"userMessage","id":"user","content":[{"type":"text","text":"question"}]}`},
		{id: "reply", item: `{"type":"agentMessage","id":"reply","text":"answer","phase":"final_answer"}`},
		{id: "think", item: `{"type":"reasoning","id":"think","summary":["thought"],"content":["full thought"]}`, reasoningText: "thought", reasoningSource: "summary"},
		{id: "think-content", item: `{"type":"reasoning","id":"think-content","content":["full thought"]}`, reasoningText: "full thought", reasoningSource: "content"},
		{id: "think-empty-summary", item: `{"type":"reasoning","id":"think-empty-summary","summary":[],"content":["full thought"]}`, reasoningText: "full thought", reasoningSource: "content"},
		{id: "think-blank-part", item: `{"type":"reasoning","id":"think-blank-part","summary":[""],"content":["full thought"]}`, reasoningSource: "summary"},
		{id: "cmd", item: `{"type":"commandExecution","id":"cmd","command":"run","cwd":"/test","commandActions":[],"status":"completed","aggregatedOutput":"out","exitCode":0,"durationMs":4}`, toolName: "commandExecution", toolResult: `"out"`},
		{id: "mcp", item: `{"type":"mcpToolCall","id":"mcp","tool":"read","server":"files","arguments":{"n":9007199254740993},"status":"completed","result":{"content":[],"future":9007199254740993},"durationMs":5}`, toolName: "read", toolResult: `{"content":[],"future":9007199254740993}`},
		{id: "mcp-completed-error", item: `{"type":"mcpToolCall","id":"mcp-completed-error","tool":"read","server":"files","arguments":{},"status":"completed","error":{"message":"saved error"}}`, toolName: "read", toolResult: `{"message":"saved error"}`},
		{id: "mcp-both", item: `{"type":"mcpToolCall","id":"mcp-both","tool":"read","server":"files","arguments":{},"status":"failed","result":{"content":[],"partial":true},"error":{"message":"saved error"},"truncated":true}`, toolName: "read", toolResult: `{"message":"saved error"}`, toolStatus: "failed", historyCompleteness: "truncated"},
		{id: "mcp-error", item: `{"type":"mcpToolCall","id":"mcp-error","tool":"read","server":"files","arguments":{},"status":"failed","result":null,"error":{"message":"saved error"}}`, toolName: "read", toolResult: `{"message":"saved error"}`, toolStatus: "failed"},
		{id: "mcp-result", item: `{"type":"mcpToolCall","id":"mcp-result","tool":"read","server":"files","arguments":{},"status":"failed","result":{"content":[]},"error":null}`, toolName: "read", toolResult: `{"content":[]}`, toolStatus: "failed"},
		{id: "dynamic", item: `{"type":"dynamicToolCall","id":"dynamic","tool":"find","arguments":null,"status":"completed","contentItems":[]}`, toolName: "find", toolResult: `[]`},
		{id: "exec", item: `{"type":"commandExecution","id":"exec","source":"unifiedExecStartup","command":"run","cwd":"/test","commandActions":[],"status":"completed","aggregatedOutput":""}`, toolName: "exec_command", toolResult: `""`},
		{id: "extension", item: `{"type":"dynamicToolCall","id":"extension","namespace":"ext_","tool":"find","arguments":[true,null],"status":"completed","contentItems":[{"type":"inputText","text":"result"}]}`, toolName: "ext_find", toolResult: `[{"text":"result","type":"inputText"}]`},
		{id: "namespace-only", item: `{"type":"dynamicToolCall","id":"namespace-only","namespace":"ext_","tool":"","arguments":{},"status":"completed","contentItems":[]}`, toolName: "ext_", toolResult: `[]`},
	})
}

func TestThreadItemEmptyToolNames(t *testing.T) {
	for _, sample := range []threadItemSample{
		{id: "unnamed", item: `{"type":"mcpToolCall","id":"unnamed","tool":"","server":"files","arguments":{},"status":"completed","result":{"content":[]}}`, toolName: "mcpToolCall", toolResult: `{"content":[]}`},
		{id: "unnamed", item: `{"type":"dynamicToolCall","id":"unnamed","tool":"","arguments":{"n":9007199254740993},"status":"completed","contentItems":[]}`, toolName: "dynamicToolCall", toolResult: `[]`},
	} {
		t.Run(sample.toolName, func(t *testing.T) {
			checkThreadItemEntryPoints(t, []threadItemSample{sample})
		})
	}
}

func checkThreadItemEntryPoints(t *testing.T, samples []threadItemSample) {
	t.Helper()
	for index := range samples {
		if samples[index].toolStatus == "" {
			samples[index].toolStatus = "completed"
		}
		if samples[index].historyCompleteness == "" {
			samples[index].historyCompleteness = "unknown"
		}
	}

	var live, compensated, history []agent.Event
	withCheckpointOptions(t, agent.OpenOptions{Cwd: "/test"}, func(t *testing.T, run *checkpointRun) {
		peer := &run.peers[0]
		for _, sample := range samples {
			if sample.toolName != "" {
				started := strings.Replace(sample.item, `"status":"`+sample.toolStatus+`"`, `"status":"inProgress"`, 1)
				frame := fmt.Sprintf(`{"method":"item/started","params":{"threadId":"1","turnId":"T3","startedAtMs":1000,"item":%s}}`, started)
				peer.notifyLifecycle(t, frame)
				call := run.nextEvent(t)
				require.Equal(t, agent.EventAgentToolCall, call.Type(), "%s: %+v", sample.id, call.Payload)
				require.NotNil(t, call.Native)
				assert.JSONEq(t, frame, string(call.Native.Raw))
				live = append(live, call)
			}
			var chunks []agent.Event
			switch sample.id {
			case "think":
				for _, delta := range []struct{ method, text string }{
					{"summaryTextDelta", "summary delta"},
					{"textDelta", "content delta"},
				} {
					peer.notifyLifecycle(t, fmt.Sprintf(`{"method":"item/reasoning/%s","params":{"threadId":"1","turnId":"T3","itemId":"think","delta":%q}}`, delta.method, delta.text))
					chunk := run.nextEvent(t)
					require.Equal(t, agent.ThinkingChunk{MessageID: "think", Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: delta.text}}}}, chunk.Payload)
					chunks = append(chunks, chunk)
				}
			case "reply":
				for _, delta := range []string{"ans", "ans"} {
					peer.notifyLifecycle(t, fmt.Sprintf(`{"method":"item/agentMessage/delta","params":{"threadId":"1","turnId":"T3","itemId":"reply","delta":%q}}`, delta))
					chunk := run.nextEvent(t)
					require.Equal(t, agent.MessageChunk{MessageID: "reply", Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: delta}}}}, chunk.Payload)
					chunks = append(chunks, chunk)
				}
			case "cmd":
				for _, delta := range []string{"o", "ut"} {
					peer.notifyLifecycle(t, fmt.Sprintf(`{"method":"item/commandExecution/outputDelta","params":{"threadId":"1","turnId":"T3","itemId":"cmd","delta":%q}}`, delta))
					chunk := run.nextEvent(t)
					require.Equal(t, agent.ToolChunkPayload{ToolCallID: "cmd", Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: delta}}}}, chunk.Payload)
					chunks = append(chunks, chunk)
				}
			}
			peer.notifyItem(t, "1", "T3", "completed", sample.item)
			complete := run.nextEvent(t)
			if sample.toolName != "" {
				require.Equal(t, agent.EventAgentToolResult, complete.Type(), "%s: %+v", sample.id, complete.Payload)
				require.NotNil(t, complete.Native)
				assert.JSONEq(t, `{"method":"item/completed","params":{"threadId":"1","turnId":"T3","completedAtMs":1234,"item":`+sample.item+`}}`, string(complete.Native.Raw))
			}
			for _, chunk := range chunks {
				assert.NotEmpty(t, chunk.ItemID)
				assert.NotEqual(t, complete.ItemID, chunk.ItemID)
				assert.NotEqual(t, complete.EventID, chunk.EventID)
			}
			if len(chunks) == 2 {
				assert.NotEqual(t, chunks[0].ItemID, chunks[1].ItemID)
				assert.NotEqual(t, chunks[0].EventID, chunks[1].EventID)
			}
			live = append(live, complete)
		}
	})
	withCheckpoint(t, func(t *testing.T, run *checkpointRun) {
		first, next := &run.peers[0], &run.peers[1]
		first.notifyItem(t, "1", "T3", "completed", checkpointMessage("anchor"))
		run.expect(t, "T3", "anchor", agent.EventAgentMessage)
		require.NoError(t, first.replies.Close())
		var items []string
		for _, sample := range samples {
			items = append(items, strings.TrimSuffix(sample.item, "}")+`,"startedAtMs":1000,"completedAtMs":1234}`)
		}
		next.resumePage(t, `{"data":[`+checkpointTurn("T3", items...)+`]}`)
		for range live {
			compensated = append(compensated, run.nextEvent(t))
		}
	})

	replay := historyreader.Events("1", func(ctx context.Context, consume historyreader.Consume) (agent.ReplayCompletedPayload, error) {
		scan := newHistoryScan(&replayAttachment{}, consume)
		for _, sample := range samples {
			var entry ct.ThreadItemEntry
			wire := `{"turnId":"T3","startedAtMs":1000,"completedAtMs":1234,"item":` + sample.item + `}`
			if sample.id == "extension" {
				wire = `{"turnId":"T3","item":` + strings.TrimSuffix(sample.item, "}") + `,"startedAtMs":1000,"completedAtMs":1234}}`
			}
			require.NoError(t, json.Unmarshal([]byte(wire), &entry))
			require.NoError(t, scan.deliver(ctx, entry, nil))
		}
		return agent.ReplayCompletedPayload{Verification: "test"}, nil
	})
	_, err := replay(t.Context(), func(event agent.Event) error {
		history = append(history, event)
		return nil
	})
	require.NoError(t, err)
	require.Len(t, compensated, len(live))
	require.Len(t, history, len(live))

	seen := map[string]bool{}
	index := 0
	for _, sample := range samples {
		var call agent.Event
		if sample.toolName != "" {
			call = live[index]
			payload := call.Payload.(agent.ToolCallPayload)
			require.Equal(t, sample.id, payload.ToolCallID)
			require.Equal(t, sample.toolName, payload.ToolName)
			require.Equal(t, "in_progress", payload.Status)
			assert.Equal(t, time.UnixMilli(1000).UTC(), call.Time)
			assert.Equal(t, call.Time, compensated[index].Time)
			assert.Equal(t, time.UnixMilli(1234).UTC(), history[index].Time)
			for _, event := range []agent.Event{compensated[index], history[index]} {
				other := event.Payload.(agent.ToolCallPayload)
				assert.Equal(t, payload.ToolCallID, other.ToolCallID)
				assert.Equal(t, payload.ToolName, other.ToolName)
				assert.Equal(t, payload.Provider, other.Provider)
				assert.Equal(t, payload.Kind, other.Kind)
				assert.Equal(t, sample.toolStatus, other.Status)
				assert.Equal(t, call.ItemID, event.ItemID)
				requireJSONValueEqual(t, payload.RawInput, other.RawInput)
			}
			index++
		}
		event := live[index]
		assert.Equal(t, event.Payload, compensated[index].Payload)
		if sample.toolName == "" {
			if sample.reasoningSource != "" {
				assert.Equal(t, agent.AgentThinking{MessageID: sample.id, Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: sample.reasoningText}}}}, event.Payload)
				assert.Equal(t, sample.reasoningSource, history[index].Meta["reasoningRepresentation"])
			}
			assert.Equal(t, event.Payload, history[index].Payload)
		} else {
			result := event.Payload.(agent.ToolResultPayload)
			retained := history[index].Payload.(agent.ToolResultPayload)
			assert.Equal(t, call.ItemID, event.ItemID)
			assert.Equal(t, sample.id, result.ToolCallID)
			assert.Equal(t, sample.toolName, result.ToolName)
			assert.Equal(t, result.ToolCallID, retained.ToolCallID)
			assert.Equal(t, result.ToolName, retained.ToolName)
			assert.Equal(t, result.Provider, retained.Provider)
			assert.Equal(t, result.Kind, retained.Kind)
			assert.Equal(t, sample.toolStatus, result.Status)
			assert.Equal(t, result.Status, retained.Status)
			require.NotNil(t, retained.Output)
			assert.Equal(t, "provided", retained.Output.Availability)
			assert.Equal(t, sample.historyCompleteness, retained.Output.Completeness)
			historyCall := history[index-1].Payload.(agent.ToolCallPayload)
			assert.Equal(t, retained.Output, historyCall.Output)
			requireJSONValueEqual(t, retained.RawOutput, historyCall.RawOutput)
			assert.Equal(t, result.Content, retained.Content)
			assert.Equal(t, result.ExitCode, retained.ExitCode)
			assert.Equal(t, result.DurationMs, retained.DurationMs)
			raw, err := json.Marshal(result.RawOutput)
			require.NoError(t, err)
			assert.Equal(t, sample.toolResult, string(raw))
			requireJSONValueEqual(t, result.RawOutput, retained.RawOutput)
		}
		assert.Equal(t, event.ItemID, compensated[index].ItemID)
		assert.Equal(t, event.ItemID, history[index].ItemID)
		assert.Equal(t, time.UnixMilli(1234).UTC(), event.Time)
		assert.Equal(t, event.Time, compensated[index].Time)
		assert.Equal(t, event.Time, history[index].Time)
		assert.Nil(t, compensated[index].Replay)
		assert.Equal(t, "thread/resume", compensated[index].Meta["codex"].(map[string]any)["method"])
		require.NotNil(t, history[index].Replay)
		assert.Equal(t, sample.id, history[index].Replay.NativeRecordID)
		switch sample.id {
		case "unnamed":
			for _, retained := range history[index-1 : index+1] {
				require.NotNil(t, retained.Replay)
				assert.JSONEq(t, `{"turnId":"T3","startedAtMs":1000,"completedAtMs":1234,"item":`+sample.item+`}`, string(retained.Replay.Native))
			}
		case "think":
			assert.Contains(t, string(history[index].Replay.Native), `"summary":["thought"]`)
			assert.Contains(t, string(history[index].Replay.Native), `"content":["full thought"]`)
		case "mcp-completed-error":
			assert.Contains(t, string(history[index].Replay.Native), `"status":"completed"`)
			assert.Contains(t, string(history[index].Replay.Native), `"error":{"message":"saved error"}`)
		case "mcp-both":
			assert.Contains(t, string(history[index].Replay.Native), `"partial":true`)
			assert.Contains(t, string(history[index].Replay.Native), `"message":"saved error"`)
		}
		index++
	}
	for _, events := range [][]agent.Event{live, compensated, history} {
		for _, event := range events {
			require.NotEmpty(t, event.EventID)
			assert.False(t, seen[event.EventID], "reused delivery ID: %s", event.EventID)
			seen[event.EventID] = true
		}
	}
}

func TestThreadItemRecoveryResultRevisions(t *testing.T) {
	const command = `{"type":"commandExecution","id":"cmd","command":"run","cwd":"/test","commandActions":[],"status":"completed"`
	withCheckpoint(t, func(t *testing.T, run *checkpointRun) {
		first, next := &run.peers[0], &run.peers[1]
		first.notifyItem(t, "1", "T3", "completed", command+`}`)
		missing := run.nextEvent(t)
		require.Nil(t, missing.Payload.(agent.ToolResultPayload).RawOutput)

		require.NoError(t, first.replies.Close())
		explicitNull := command + `,"aggregatedOutput":null}`
		next.resumePage(t, `{"data":[`+checkpointTurn("T3", explicitNull)+`]}`)
		call := run.nextEvent(t)
		require.Equal(t, agent.EventAgentToolCall, call.Type())
		retained := run.nextEvent(t)
		retainedResult := retained.Payload.(agent.ToolResultPayload)
		require.NotNil(t, retainedResult.RawOutput)
		assert.Nil(t, *retainedResult.RawOutput)
		assert.Equal(t, "unavailable", retainedResult.Output.Availability)

		next.notifyItem(t, "1", "T3", "completed", explicitNull)
		next.notifyItem(t, "1", "T3", "completed", command+`,"aggregatedOutput":""}`)
		updated := run.nextEvent(t)
		result := updated.Payload.(agent.ToolResultPayload)
		require.NotNil(t, result.RawOutput)
		require.IsType(t, "", *result.RawOutput)
		assert.Empty(t, *result.RawOutput)
		assert.Equal(t, "provided", result.Output.Availability)
		assert.Equal(t, []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: ""}}}, result.Content)
		for _, event := range []agent.Event{call, retained, updated} {
			assert.Equal(t, missing.ItemID, event.ItemID)
			assert.NotEqual(t, missing.EventID, event.EventID)
		}
		assert.NotEqual(t, call.EventID, retained.EventID)
		assert.NotEqual(t, retained.EventID, updated.EventID)
		assert.Equal(t, call.Payload.(agent.ToolCallPayload).ToolCallID, result.ToolCallID)
	})
}

func TestThreadItemRecoveryReasoningRevisions(t *testing.T) {
	const original = `{"type":"reasoning","id":"think","summary":["original"],"content":["full thought"]}`
	const corrected = `{"type":"reasoning","id":"think","summary":["corrected"],"content":["full thought"]}`
	const empty = `{"type":"reasoning","id":"empty","summary":[],"content":[]}`
	withCheckpoint(t, func(t *testing.T, run *checkpointRun) {
		first, next := &run.peers[0], &run.peers[1]
		first.notifyItem(t, "1", "T3", "completed", empty)
		first.notifyItem(t, "1", "T3", "completed", original)
		initial := run.nextEvent(t)
		require.Equal(t, agent.AgentThinking{MessageID: "think", Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "original"}}}}, initial.Payload)

		require.NoError(t, first.replies.Close())
		next.resumePage(t, `{"data":[`+checkpointTurn("T3", empty, corrected)+`]}`)
		revised := run.nextEvent(t)
		require.Equal(t, agent.AgentThinking{MessageID: "think", Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "corrected"}}}}, revised.Payload)
		assert.Equal(t, initial.ItemID, revised.ItemID)
		assert.NotEqual(t, initial.EventID, revised.EventID)

		next.notifyItem(t, "1", "T3", "completed", corrected)
		next.notifyItem(t, "1", "T3", "completed", checkpointMessage("marker"))
		run.expect(t, "T3", "marker", agent.EventAgentMessage)
	})
}

func TestThreadItemRunningSnapshot(t *testing.T) {
	withCheckpoint(t, func(t *testing.T, run *checkpointRun) {
		first, next := &run.peers[0], &run.peers[1]
		first.notifyLifecycle(t, activeStatus)
		require.Equal(t, agent.StateRunning, run.nextEvent(t).Payload.(agent.StateUpdatePayload).State)
		first.notifyLifecycle(t, startT3)
		require.Equal(t, agent.EventSessionStateUpdate, run.nextEvent(t).Type())
		require.NoError(t, first.replies.Close())
		const command = `{"type":"commandExecution","id":"cmd","command":"run","cwd":"/test","commandActions":[],"status":"inProgress","aggregatedOutput":"partial"}`
		const mcp = `{"type":"mcpToolCall","id":"mcp","tool":"","server":"files","arguments":{},"status":"inProgress","error":{"message":"saved error"}}`
		const dynamic = `{"type":"dynamicToolCall","id":"dynamic","tool":"","arguments":{},"status":"inProgress","contentItems":[]}`
		const reply = `{"type":"agentMessage","id":"reply","text":"draft","completedAtMs":null}`
		const thought = `{"type":"reasoning","id":"think","summary":["draft"]}`
		next.resumeActive(t, `{"data":[{"id":"T3","status":"inProgress","items":[`+command+","+mcp+","+dynamic+","+reply+","+thought+`]}]}`)
		call := run.nextEvent(t).Payload.(agent.ToolCallPayload)
		assert.Equal(t, "in_progress", call.Status)
		tools := []struct {
			id, name, item, status string
		}{
			{"mcp", "mcpToolCall", mcp, "failed"},
			{"dynamic", "dynamicToolCall", dynamic, "completed"},
		}
		var calls []agent.Event
		for _, tool := range tools {
			event := run.nextEvent(t)
			require.Equal(t, agent.EventAgentToolCall, event.Type())
			call := event.Payload.(agent.ToolCallPayload)
			assert.Equal(t, tool.id, call.ToolCallID)
			assert.Equal(t, tool.name, call.ToolName)
			assert.Equal(t, "in_progress", call.Status)
			calls = append(calls, event)
		}

		next.notifyItem(t, "1", "T3", "completed", checkpointMessage("marker"))
		run.expect(t, "T3", "marker", agent.EventAgentMessage)
		next.notifyItem(t, "1", "T3", "completed", strings.Replace(command, "inProgress", "completed", 1))
		run.expect(t, "T3", "cmd", agent.EventAgentToolResult)
		for index, tool := range tools {
			next.notifyItem(t, "1", "T3", "completed", strings.Replace(tool.item, "inProgress", tool.status, 1))
			event := run.nextEvent(t)
			require.Equal(t, agent.EventAgentToolResult, event.Type())
			result := event.Payload.(agent.ToolResultPayload)
			assert.Equal(t, calls[index].ItemID, event.ItemID)
			assert.Equal(t, tool.id, result.ToolCallID)
			assert.Equal(t, tool.name, result.ToolName)
			assert.Equal(t, tool.status, result.Status)
		}
		next.notifyItem(t, "1", "T3", "completed", reply)
		run.expect(t, "T3", "reply", agent.EventAgentMessage)
		next.notifyItem(t, "1", "T3", "completed", thought)
		run.expect(t, "T3", "think", agent.EventAgentThinking)
	})
}

func requireJSONValueEqual(t *testing.T, left, right any) {
	t.Helper()
	expected, err := json.Marshal(left)
	require.NoError(t, err)
	actual, err := json.Marshal(right)
	require.NoError(t, err)
	assert.Equal(t, string(expected), string(actual))
}
