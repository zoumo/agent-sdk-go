package antigravity

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	native "github.com/zoumo/agent-sdk-go/client/antigravity"
)

type failAfterPromptFrame struct {
	net.Conn
	fail      <-chan struct{}
	remaining int
}

func (w *failAfterPromptFrame) Write(data []byte) (int, error) {
	written, err := w.Conn.Write(data)
	if err == nil && bytes.HasSuffix(data, []byte{'\n'}) {
		w.remaining--
		if w.remaining == 0 {
			<-w.fail
			return written, io.ErrClosedPipe
		}
	}
	return written, err
}

func TestObservedPromptCompletionAfterLocalWriteFailure(t *testing.T) {
	for _, scenario := range []struct {
		name    string
		failOn  int
		matched bool
	}{
		{name: "matched single prompt", failOn: 1, matched: true},
		{name: "matched overlapping prompts", failOn: 2, matched: true},
		{name: "unmatched steer", failOn: 2},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				testObservedPromptCompletionAfterLocalWriteFailure(t, scenario.failOn, scenario.matched)
			})
		})
	}
}

func testObservedPromptCompletionAfterLocalWriteFailure(t *testing.T, failOn int, matched bool) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	local, peer := net.Pipe()
	defer peer.Close()
	require.NoError(t, peer.SetDeadline(time.Now().Add(10*time.Second)))
	fail := make(chan struct{})
	client, err := native.Attach(&failAfterPromptFrame{Conn: local, fail: fail, remaining: failOn}, local, native.ConnectionOptions{})
	require.NoError(t, err)
	session := newSession(New(Config{}), client, "synthetic-session", agent.Capabilities{})
	defer func() {
		session.stream.ObservationEnded(nil)
		<-session.Done()
	}()
	failWrite := sync.OnceFunc(func() { close(fail) })
	defer failWrite()
	stream, err := session.Events()
	require.NoError(t, err)

	type submission struct {
		receipt agent.InputReceipt
		err     error
	}
	reader := bufio.NewReader(peer)
	submit := func(text string) (<-chan submission, json.RawMessage) {
		submitted := make(chan submission, 1)
		go func() {
			receipt, err := session.StartOrSteer(ctx, agent.Input{
				Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: text}}},
			})
			submitted <- submission{receipt, err}
		}()
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		requestFrame, err := reader.ReadBytes('\n')
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(requestFrame, &request))
		require.Equal(t, "session/prompt", request.Method)
		return submitted, request.ID
	}
	reply := func(id json.RawMessage) native.Event {
		require.NoError(t, json.NewEncoder(peer).Encode(map[string]any{
			"jsonrpc": "2.0", "id": id,
			"result": map[string]any{"stopReason": "end_turn", "usage": map[string]any{"totalTokens": 100}},
		}))
		completion, err := client.Receive(ctx)
		require.NoError(t, err)
		require.NotNil(t, completion.Prompt)
		require.NoError(t, completion.Prompt.Err)
		require.NotEmpty(t, completion.Prompt.Response.Raw)
		return completion
	}

	var firstID json.RawMessage
	var firstReceipt agent.InputReceipt
	if failOn == 2 {
		accepted, id := submit("first")
		first := <-accepted
		require.NoError(t, first.err)
		assert.Equal(t, new(true), first.receipt.Acceptance.Sent)
		firstReceipt, firstID = first.receipt, id
	}
	submitted, failedID := submit("failing prompt")
	var completions []native.Event
	if firstID != nil {
		first := reply(firstID)
		require.Equal(t, firstReceipt.Submission, first.Prompt.ID)
		completions = append(completions, first)
	}
	if matched {
		completions = append(completions, reply(failedID))
	}

	failWrite()
	result := <-submitted
	require.ErrorIs(t, result.err, native.ErrDisconnected)
	assert.Equal(t, agent.InputNotApplied, result.receipt.Result)
	assert.Equal(t, new(false), result.receipt.Acceptance.Sent)
	assert.Empty(t, result.receipt.Submission)

	for _, completion := range completions {
		require.NoError(t, session.project(completion))
	}
	event, err := stream.Next(ctx)
	require.NoError(t, err)
	if len(completions) == 2 {
		require.Equal(t, agent.EventSessionUnsupportedNativeEvent, event.Type())
		assert.Equal(t, completions[0].Raw, event.Payload.(agent.UnsupportedNativeEventPayload).Raw)
	} else {
		require.Equal(t, agent.EventSessionUsageUpdate, event.Type())
		turn := event.Payload.(agent.UsageUpdatePayload).Turn
		require.NotNil(t, turn)
		assert.Equal(t, completions[0].Prompt.ID, turn.TurnID)
		assert.Equal(t, int64(100), turn.TotalTokens)
	}
	state, err := stream.Next(ctx)
	require.NoError(t, err)
	require.Equal(t, agent.EventSessionStateUpdate, state.Type())
	idle := state.Payload.(agent.StateUpdatePayload)
	assert.Equal(t, new(agent.StateIdle), idle.State)
	assert.Equal(t, "end_turn", idle.StopReason)
}
