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
	fail <-chan struct{}
}

func (w failAfterPromptFrame) Write(data []byte) (int, error) {
	written, err := w.Conn.Write(data)
	if err == nil && bytes.HasSuffix(data, []byte{'\n'}) {
		<-w.fail
		return written, io.ErrClosedPipe
	}
	return written, err
}

func TestObservedPromptCompletionAfterLocalWriteFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		local, peer := net.Pipe()
		defer peer.Close()
		require.NoError(t, peer.SetDeadline(time.Now().Add(10*time.Second)))
		fail := make(chan struct{})
		client, err := native.Attach(failAfterPromptFrame{Conn: local, fail: fail}, local, native.ConnectionOptions{})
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
		submitted := make(chan submission, 1)
		go func() {
			receipt, err := session.StartOrSteer(ctx, agent.Input{
				Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "example"}}},
			})
			submitted <- submission{receipt, err}
		}()
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		requestFrame, err := bufio.NewReader(peer).ReadBytes('\n')
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(requestFrame, &request))
		require.Equal(t, "session/prompt", request.Method)
		require.NoError(t, json.NewEncoder(peer).Encode(map[string]any{
			"jsonrpc": "2.0", "id": request.ID,
			"result": map[string]any{"stopReason": "end_turn", "usage": map[string]any{"totalTokens": 100}},
		}))
		completion, err := client.Receive(ctx)
		require.NoError(t, err)
		require.NotNil(t, completion.Prompt)
		require.NoError(t, completion.Prompt.Err)
		require.NotEmpty(t, completion.Prompt.Response.Raw)

		failWrite()
		result := <-submitted
		require.ErrorIs(t, result.err, native.ErrDisconnected)
		assert.Equal(t, agent.InputNotApplied, result.receipt.Result)
		assert.Equal(t, new(false), result.receipt.Acceptance.Sent)
		assert.Empty(t, result.receipt.Submission)

		require.NoError(t, session.project(completion))
		usage, err := stream.Next(ctx)
		require.NoError(t, err)
		require.Equal(t, agent.EventSessionUsageUpdate, usage.Type())
		turn := usage.Payload.(agent.UsageUpdatePayload).Turn
		require.NotNil(t, turn)
		assert.Equal(t, completion.Prompt.ID, turn.TurnID)
		assert.Equal(t, int64(100), turn.TotalTokens)
		state, err := stream.Next(ctx)
		require.NoError(t, err)
		require.Equal(t, agent.EventSessionStateUpdate, state.Type())
		idle := state.Payload.(agent.StateUpdatePayload)
		assert.Equal(t, new(agent.StateIdle), idle.State)
		assert.Equal(t, "end_turn", idle.StopReason)
	})
}
