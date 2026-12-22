package agentclaude_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentclaude "github.com/zoumo/agent-sdk-go/agent/claude"
)

func TestClaudeBackgroundStatusAndTargetedStop(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	cwd := t.TempDir()
	session, peer := openTitlePeer(t, ctx, agentclaude.Config{DisableContextSampling: true}, cwd, "claim")
	closeSessionOnCleanup(t, session)
	canceler, ok := session.(agent.BackgroundCanceler)
	require.True(t, ok)
	stream, err := session.Events()
	require.NoError(t, err)
	sendSystem := func(subtype, fields string) {
		t.Helper()
		peer.send(`{"type":"system","subtype":%q,"session_id":%q,%s}`, subtype, session.ID(), fields)
	}
	nextState := func(state agent.SessionState, count int) (agent.Event, agent.StateUpdatePayload) {
		t.Helper()
		for {
			event, err := stream.Next(ctx)
			require.NoError(t, err)
			if payload, ok := event.Payload.(agent.StateUpdatePayload); ok {
				require.Equal(t, state, payload.State)
				require.Len(t, payload.Background, count)
				return event, payload
			}
		}
	}

	sendSystem("init", `"claude_code_version":"2.1.341","cwd":`+jsonString(t, cwd))
	sendSystem("session_state_changed", `"state":"running"`)
	nextState(agent.StateRunning, 0)
	peer.send(`{"type":"assistant","session_id":%q,"message":{"id":"response","content":[{"type":"tool_use","id":"bash","name":"Bash","input":{},"apiBlockIndex":0}]}}`, session.ID())
	const taskList = `"tasks":[{"task_id":"a","run_id":"r1","task_type":"local_bash","description":"sleep"}]`
	sendSystem("background_tasks_changed", taskList)
	firstEvent, first := nextState(agent.StateRunning, 1)
	require.Nil(t, first.Background[0].Cancel)
	require.NotNil(t, firstEvent.Native)
	require.Equal(t, "claude", firstEvent.Native.AgentType)
	require.JSONEq(t, string(firstEvent.Native.Raw), `{"type":"system","subtype":"background_tasks_changed","session_id":`+jsonString(t, session.ID())+`,`+taskList+`}`)
	const taskStart = `"task_id":"a","run_id":"r1","task_type":"local_bash","tool_use_id":"bash","is_backgrounded":true`
	sendSystem("task_started", taskStart)
	identifiedEvent, identified := nextState(agent.StateRunning, 1)
	require.NotNil(t, identified.Background[0].Cancel)
	require.Equal(t, agent.StateRunning, identified.PreviousState)
	sendSystem("task_started", taskStart)
	duplicate, err := stream.Next(ctx)
	require.NoError(t, err)
	require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventConsumed}, duplicate.Payload)
	require.Equal(t, identifiedEvent.Native, duplicate.Native)

	peer.send(`{"type":"user","session_id":%q,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"bash","content":"started"}]}}`, session.ID())
	sendSystem("task_started", `"task_id":"child","run_id":"child-run","task_type":"local_agent","is_backgrounded":false`)
	sendSystem("session_state_changed", `"state":"idle"`)
	_, idle := nextState(agent.StateIdle, 1)
	require.Equal(t, idle.SessionStatus, session.Status())
	require.Equal(t, "a", idle.Background[0].TerminalID)

	tokenJSON, err := json.Marshal(idle.Background[0].Cancel)
	require.NoError(t, err)
	var token agent.BackgroundCancel
	require.NoError(t, json.Unmarshal(tokenJSON, &token))
	stop := func() (<-chan error, dynamicPeerFrame) {
		t.Helper()
		result := make(chan error, 1)
		go func() { result <- canceler.CancelBackground(ctx, &token) }()
		frame := peer.expectControl("stop_task")
		require.JSONEq(t, `{"subtype":"stop_task","task_id":"a"}`, string(frame.Request))
		return result, frame
	}

	result, command := stop()
	peer.send(`{"type":"control_response","response":{"subtype":"error","request_id":%q,"error":"fixture rejected stop"}}`, command.RequestID)
	require.Equal(t, agent.ErrorNativeRejected, agent.CodeOf(<-result))
	require.Equal(t, idle.SessionStatus, session.Status())

	input := make(chan error, 1)
	go func() {
		_, err := session.StartOrSteer(ctx, claudeTextInput("work during background"))
		input <- err
	}()
	peer.expectFrame("user")
	require.NoError(t, <-input)
	sendSystem("session_state_changed", `"state":"running"`)
	nextState(agent.StateRunning, 1)
	sendSystem("session_state_changed", `"state":"idle"`)
	nextState(agent.StateIdle, 1)

	result, command = stop()
	peer.reply(command.RequestID, "{}")
	require.NoError(t, <-result)
	require.Equal(t, idle.SessionStatus, session.Status())

	result, command = stop()
	sendSystem("task_updated", `"task_id":"a","run_id":"r1","patch":{"status":"completed"}`)
	_, empty := nextState(agent.StateIdle, 0)
	require.Equal(t, agent.StateIdle, empty.State)
	require.Equal(t, agent.StateIdle, empty.PreviousState)
	require.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(canceler.CancelBackground(ctx, &token)))

	sendSystem("background_tasks_changed", `"tasks":[{"task_id":"a","run_id":"r2","task_type":"local_bash"}]`)
	_, replacement := nextState(agent.StateIdle, 1)
	require.Equal(t, "a", replacement.Background[0].TerminalID)
	require.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(canceler.CancelBackground(ctx, &token)))
	peer.send(`{"type":"control_response","response":{"subtype":"error","request_id":%q,"error":"task no longer active"}}`, command.RequestID)
	require.Equal(t, agent.ErrorNativeRejected, agent.CodeOf(<-result))
	sendSystem("task_notification", `"task_id":"a","run_id":"r1","status":"completed"`)
	sendSystem("background_tasks_changed", `"tasks":null`)
	sendSystem("background_tasks_changed", `"tasks":[{"task_id":"a","run_id":"r2","task_type":"local_bash"}]`)
	sendSystem("session_state_changed", `"state":"running"`)
	nextState(agent.StateRunning, 1)
	sendSystem("background_tasks_changed", `"tasks":[]`)
	nextState(agent.StateRunning, 0)
	require.Empty(t, session.Status().Background)

	sendSystem("task_updated", `"task_id":"child","run_id":"child-run","patch":{"is_backgrounded":true}`)
	_, child := nextState(agent.StateRunning, 1)
	require.Equal(t, "child", child.Background[0].SessionID)
	sendSystem("task_updated", `"task_id":"child","run_id":"child-run","patch":{"is_backgrounded":false}`)
	nextState(agent.StateRunning, 0)

	sendSystem("background_tasks_changed", `"tasks":[{"task_id":"workflow","run_id":"w","task_type":"local_workflow"},{"task_id":"monitor","run_id":"m","task_type":"local_bash"}]`)
	_, monitor := nextState(agent.StateRunning, 1)
	require.Equal(t, "monitor", monitor.Background[0].TerminalID)
	require.Nil(t, monitor.Background[0].Cancel)
	sendSystem("task_started", `"task_id":"workflow","run_id":"w","task_type":"local_workflow","tool_use_id":"workflow-tool"`)
	_, both := nextState(agent.StateRunning, 2)
	require.Equal(t, "workflow-tool", both.Background[1].ToolCallID)
	require.Nil(t, both.Background[1].Cancel)
	require.NoError(t, session.Close(ctx))
	requireTitlePeerEOF(t, peer)
}
