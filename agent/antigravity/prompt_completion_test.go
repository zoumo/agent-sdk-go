package antigravity

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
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

type promptWriteFailureCase struct {
	name    string
	failOn  int
	matched bool
	err     error
}

func TestObservedPromptCompletionAfterLocalWriteFailure(t *testing.T) {
	for _, scenario := range []promptWriteFailureCase{
		{name: "matched single prompt", failOn: 1, matched: true, err: native.ErrDisconnected},
		{name: "matched overlapping prompts", failOn: 2, matched: true, err: native.ErrDisconnected},
		{name: "unmatched steer", failOn: 2, err: native.ErrDisconnected},
		{name: "unmatched steer with concurrent protocol failure", failOn: 2, err: native.ErrProtocol},
		{name: "steer rejected by local frame limit", failOn: 2, err: native.ErrFrameTooLarge},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				testObservedPromptCompletionAfterLocalWriteFailure(t, scenario)
			})
		})
	}
}

func testObservedPromptCompletionAfterLocalWriteFailure(t *testing.T, scenario promptWriteFailureCase) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	local, peer := net.Pipe()
	defer peer.Close()
	require.NoError(t, peer.SetDeadline(time.Now().Add(10*time.Second)))
	fail := make(chan struct{})
	const frameLimit = 512
	client, err := native.Attach(&failAfterPromptFrame{Conn: local, fail: fail, remaining: scenario.failOn}, local,
		native.ConnectionOptions{Limits: native.Limits{MaxFrameBytes: frameLimit}})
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
	submit := func(text string) <-chan submission {
		submitted := make(chan submission, 1)
		go func() {
			receipt, err := session.StartOrSteer(ctx, agent.Input{
				Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: text}}},
			})
			submitted <- submission{receipt, err}
		}()
		return submitted
	}
	readPromptID := func() json.RawMessage {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		requestFrame, err := reader.ReadBytes('\n')
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(requestFrame, &request))
		require.Equal(t, "session/prompt", request.Method)
		return request.ID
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
	if scenario.failOn == 2 {
		accepted := submit("first")
		firstID = readPromptID()
		first := <-accepted
		require.NoError(t, first.err)
		assert.Equal(t, new(true), first.receipt.Acceptance.Sent)
		firstReceipt = first.receipt
	}
	var submitted <-chan submission
	var failedID json.RawMessage
	locallyRejected := errors.Is(scenario.err, native.ErrFrameTooLarge)
	if !locallyRejected {
		submitted = submit("failing prompt")
		failedID = readPromptID()
	}
	var completions []native.Event
	if firstID != nil {
		first := reply(firstID)
		require.Equal(t, firstReceipt.Submission, first.Prompt.ID)
		completions = append(completions, first)
	}
	if scenario.matched {
		completions = append(completions, reply(failedID))
	}

	if errors.Is(scenario.err, native.ErrProtocol) {
		_, err := io.WriteString(peer, "{\n")
		require.NoError(t, err)
		synctest.Wait()
		require.ErrorIs(t, client.Err(), native.ErrProtocol)
	}
	if locallyRejected {
		submitted = submit(strings.Repeat("x", frameLimit))
	}
	failWrite()
	result := <-submitted
	require.ErrorIs(t, result.err, scenario.err)
	assert.Equal(t, agent.InputNotApplied, result.receipt.Result)
	assert.Equal(t, new(false), result.receipt.Acceptance.Sent)
	assert.Empty(t, result.receipt.Submission)

	for _, completion := range completions {
		require.NoError(t, session.project(completion))
	}
	switch {
	case scenario.failOn == 1 || locallyRejected:
		event, err := stream.Next(ctx)
		require.NoError(t, err)
		require.Equal(t, agent.EventSessionUsageUpdate, event.Type())
		turn := event.Payload.(agent.UsageUpdatePayload).Turn
		require.NotNil(t, turn)
		assert.Equal(t, completions[0].Prompt.ID, turn.TurnID)
		assert.Equal(t, int64(100), turn.TotalTokens)
	case scenario.matched:
		event, err := stream.Next(ctx)
		require.NoError(t, err)
		require.Equal(t, agent.EventSessionUnsupportedNativeEvent, event.Type())
		assert.Equal(t, completions[0].Raw, event.Payload.(agent.UnsupportedNativeEventPayload).Raw)
	}
	state, err := stream.Next(ctx)
	require.NoError(t, err)
	require.Equal(t, agent.EventSessionStateUpdate, state.Type())
	idle := state.Payload.(agent.StateUpdatePayload)
	assert.Equal(t, new(agent.StateIdle), idle.State)
	assert.Equal(t, "end_turn", idle.StopReason)
}
