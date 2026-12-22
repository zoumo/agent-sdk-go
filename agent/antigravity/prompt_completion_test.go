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
	"github.com/zoumo/agent-sdk-go/agent/internal/eventenvelope"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventstream"
	native "github.com/zoumo/agent-sdk-go/client/antigravity"
	"github.com/zoumo/agent-sdk-go/internal/antigravitycontrol"
)

type pauseAfterFrame struct {
	net.Conn
	release   <-chan struct{}
	err       error
	remaining int
}

func (w *pauseAfterFrame) Write(data []byte) (int, error) {
	written, err := w.Conn.Write(data)
	if err == nil && bytes.HasSuffix(data, []byte{'\n'}) {
		w.remaining--
		if w.remaining == 0 {
			<-w.release
			return written, w.err
		}
	}
	return written, err
}

type promptSubmission struct {
	receipt agent.InputReceipt
	err     error
}

func submitObservedPrompt(ctx context.Context, session *session, text string) <-chan promptSubmission {
	submitted := make(chan promptSubmission, 1)
	go func() {
		receipt, err := session.StartOrSteer(ctx, agent.Input{
			Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: text}}},
		})
		submitted <- promptSubmission{receipt, err}
	}()
	return submitted
}

func readPromptTestRequest(t *testing.T, reader *bufio.Reader, method string) json.RawMessage {
	t.Helper()
	var request struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
	}
	frame, err := reader.ReadBytes('\n')
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(frame, &request))
	require.Equal(t, method, request.Method)
	return request.ID
}

func observePromptResponse(t *testing.T, ctx context.Context, peer net.Conn, client *native.Client, id json.RawMessage, tokens int) native.Event {
	t.Helper()
	require.NoError(t, json.NewEncoder(peer).Encode(map[string]any{
		"jsonrpc": "2.0", "id": id,
		"result": map[string]any{"stopReason": "end_turn", "usage": map[string]any{"totalTokens": tokens, "cachedReadTokens": 0, "cachedWriteTokens": 1}},
	}))
	completion, err := client.Receive(ctx)
	require.NoError(t, err)
	require.NotNil(t, completion.Prompt)
	require.NoError(t, completion.Prompt.Err)
	require.NotEmpty(t, completion.Prompt.Response.Raw)
	return completion
}

func assertPromptTurn(t *testing.T, ctx context.Context, stream agent.EventStream, id string, tokens int64) {
	t.Helper()
	event, err := stream.Next(ctx)
	require.NoError(t, err)
	require.Equal(t, agent.EventSessionUsageUpdate, event.Type())
	assert.Equal(t, &agent.TurnUsagePayload{
		TurnID: id, TotalTokens: tokens, CacheReadTokens: new(int64(0)), CacheWriteTokens: new(int64(1)), Coverage: agent.UsageCoverageNative,
	}, event.Payload.(agent.UsageUpdatePayload).Turn)
}

func TestPromptUsageAdmittedBeforeLaterWrite(t *testing.T) {
	for _, scenario := range []struct {
		name      string
		steer     bool
		confirmed bool
	}{
		{name: "steer pending confirmation", steer: true},
		{name: "steer confirmed", steer: true, confirmed: true},
		{name: "interrupt pending confirmation"},
		{name: "interrupt confirmed", confirmed: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				local, peer := net.Pipe()
				defer peer.Close()
				require.NoError(t, peer.SetDeadline(time.Now().Add(10*time.Second)))
				release := make(chan struct{})
				client, err := native.Attach(&pauseAfterFrame{Conn: local, release: release, remaining: 2}, local, native.ConnectionOptions{})
				require.NoError(t, err)
				session := newSession(New(Config{}), client, "synthetic-session", agent.Capabilities{}, false)
				defer func() {
					session.stream.ObservationEnded(nil)
					_ = session.Wait(context.Background())
				}()
				releaseWrite := sync.OnceFunc(func() { close(release) })
				defer releaseWrite()
				stream, err := session.Events()
				require.NoError(t, err)
				reader := bufio.NewReader(peer)

				first := submitObservedPrompt(ctx, session, "first")
				firstID := readPromptTestRequest(t, reader, "session/prompt")
				firstSent := <-first
				require.NoError(t, firstSent.err)
				firstCompleted := observePromptResponse(t, ctx, peer, client, firstID, 31)
				require.Equal(t, firstSent.receipt.Submission, firstCompleted.Prompt.ID)

				var secondCompleted native.Event
				var confirmWrite func()
				if scenario.steer {
					second := submitObservedPrompt(ctx, session, "second")
					secondID := readPromptTestRequest(t, reader, "session/prompt")
					secondCompleted = observePromptResponse(t, ctx, peer, client, secondID, 47)
					synctest.Wait()
					require.Empty(t, second)
					confirmWrite = func() {
						sent := <-second
						require.NoError(t, sent.err)
						assert.Equal(t, new(true), sent.receipt.Acceptance.Sent)
						assert.Equal(t, secondCompleted.Prompt.ID, sent.receipt.Submission)
					}
				} else {
					type interruptResult struct {
						receipt agent.InterruptReceipt
						err     error
					}
					interrupted := make(chan interruptResult, 1)
					go func() {
						receipt, err := session.Interrupt(ctx, agent.InterruptOptions{})
						interrupted <- interruptResult{receipt, err}
					}()
					assert.Empty(t, readPromptTestRequest(t, reader, "session/cancel"))
					synctest.Wait()
					require.Empty(t, interrupted)
					confirmWrite = func() {
						result := <-interrupted
						require.NoError(t, result.err)
						assert.Equal(t, agent.InterruptAcknowledged, result.receipt.Result)
					}
				}
				if scenario.confirmed {
					releaseWrite()
					confirmWrite()
				}

				require.NoError(t, session.project(firstCompleted))
				if !scenario.steer {
					assertExpandedCompletion(t, ctx, stream, firstCompleted.Raw)
				}
				assertPromptTurn(t, ctx, stream, firstCompleted.Prompt.ID, 31)
				if scenario.steer {
					require.NoError(t, session.project(secondCompleted))
					assertExpandedCompletion(t, ctx, stream, secondCompleted.Raw)
					assertPromptTurn(t, ctx, stream, secondCompleted.Prompt.ID, 47)
				}
				event, err := stream.Next(ctx)
				require.NoError(t, err)
				require.Equal(t, agent.EventSessionStateUpdate, event.Type())
				assert.Equal(t, agent.StateIdle, event.Payload.(agent.StateUpdatePayload).State)
				if !scenario.confirmed {
					releaseWrite()
					confirmWrite()
				}
			})
		})
	}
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
	client, err := native.Attach(&pauseAfterFrame{Conn: local, release: fail, err: io.ErrClosedPipe, remaining: scenario.failOn}, local,
		native.ConnectionOptions{Limits: native.Limits{MaxFrameBytes: frameLimit}})
	require.NoError(t, err)
	session := newSession(New(Config{}), client, "synthetic-session", agent.Capabilities{}, false)
	defer func() {
		session.stream.ObservationEnded(nil)
		_ = session.Wait(context.Background())
	}()
	failWrite := sync.OnceFunc(func() { close(fail) })
	defer failWrite()
	stream, err := session.Events()
	require.NoError(t, err)

	reader := bufio.NewReader(peer)
	var firstID json.RawMessage
	var firstReceipt agent.InputReceipt
	if scenario.failOn == 2 {
		accepted := submitObservedPrompt(ctx, session, "first")
		firstID = readPromptTestRequest(t, reader, "session/prompt")
		first := <-accepted
		require.NoError(t, first.err)
		assert.Equal(t, new(true), first.receipt.Acceptance.Sent)
		firstReceipt = first.receipt
	}
	var submitted <-chan promptSubmission
	var failedID json.RawMessage
	locallyRejected := errors.Is(scenario.err, native.ErrFrameTooLarge)
	if !locallyRejected {
		submitted = submitObservedPrompt(ctx, session, "failing prompt")
		failedID = readPromptTestRequest(t, reader, "session/prompt")
	}
	var completions []native.Event
	if firstID != nil {
		first := observePromptResponse(t, ctx, peer, client, firstID, 100)
		require.Equal(t, firstReceipt.Submission, first.Prompt.ID)
		completions = append(completions, first)
	}
	if scenario.matched {
		completions = append(completions, observePromptResponse(t, ctx, peer, client, failedID, 100))
	}

	if errors.Is(scenario.err, native.ErrProtocol) {
		_, err := io.WriteString(peer, "{\n")
		require.NoError(t, err)
		synctest.Wait()
		require.ErrorIs(t, client.Err(), native.ErrProtocol)
	}
	if locallyRejected {
		submitted = submitObservedPrompt(ctx, session, strings.Repeat("x", frameLimit))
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
		assertExpandedCompletion(t, ctx, stream, completions[0].Raw)
		assertPromptTurn(t, ctx, stream, completions[0].Prompt.ID, 100)
	case scenario.matched:
		event, err := stream.Next(ctx)
		require.NoError(t, err)
		require.Equal(t, agent.EventSessionNativeEvent, event.Type())
		assert.Equal(t, completions[0].Raw, event.Native.Raw)
	}
	state, err := stream.Next(ctx)
	require.NoError(t, err)
	require.Equal(t, agent.EventSessionStateUpdate, state.Type())
	idle := state.Payload.(agent.StateUpdatePayload)
	assert.Equal(t, agent.StateIdle, idle.State)
	assert.Equal(t, "end_turn", idle.StopReason)
}

func assertExpandedCompletion(t *testing.T, ctx context.Context, stream agent.EventStream, raw json.RawMessage) {
	t.Helper()
	event, err := stream.Next(ctx)
	require.NoError(t, err)
	require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventExpanded}, event.Payload)
	require.NotNil(t, event.Native)
	assert.Equal(t, raw, event.Native.Raw)
}

func TestSyntheticPromptCompletionHasNoNativeSource(t *testing.T) {
	const promptID = "local-prompt"
	envelope := eventenvelope.Envelope{SessionID: "synthetic-session"}
	s := session{
		envelope: envelope, nativeEvents: eventenvelope.NativeSource{Envelope: envelope, AgentType: "antigravity"},
		prompts: map[string]*antigravitycontrol.PromptWriteState{promptID: {}},
		stream:  eventstream.New(eventstream.Hooks{}),
	}
	t.Cleanup(func() { s.stream.ObservationEnded(nil); <-s.stream.Done() })
	stream, err := s.Events()
	require.NoError(t, err)

	require.NoError(t, s.project(native.Event{Prompt: &native.PromptCompletion{
		ID: promptID, Err: native.ErrDisconnected,
	}}))
	event, err := stream.Next(t.Context())
	require.NoError(t, err)
	require.Equal(t, agent.EventSessionStateUpdate, event.Type())
	require.Nil(t, event.Native)
	require.Equal(t, agent.StateIdle, event.Payload.(agent.StateUpdatePayload).State)
}
