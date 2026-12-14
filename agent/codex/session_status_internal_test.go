package agentcodex

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventenvelope"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventstream"
)

func TestSessionStatusBackgroundQueue(t *testing.T) {
	s := &session{stream: eventstream.New(eventstream.Hooks{})}
	assert.Equal(t, agent.SessionStatus{State: agent.StateUnknown, Background: []agent.BackgroundWork{}}, s.Status())
	s.state = new(agent.StateIdle)

	cancel, err := agent.NewBackgroundCancel(json.RawMessage(`{"processId":"a"}`))
	require.NoError(t, err)
	a := agent.BackgroundWork{Type: agent.BackgroundTerminal, TerminalID: "a", Title: "one", Cancel: cancel}
	b := agent.BackgroundWork{Type: agent.BackgroundToolCall, ToolCallID: "b", Title: "two"}
	envelope := eventenvelope.Envelope{SessionID: "session"}
	report := func(work ...agent.BackgroundWork) bool {
		s.mu.Lock()
		payload, err := s.background.Update(s.background.Revision(), s.foregroundStateLocked(), work)
		s.mu.Unlock()
		require.NoError(t, err)
		if payload == nil {
			return false
		}
		event, err := envelope.Event("", *payload, time.Time{}, nil)
		require.NoError(t, err)
		require.NoError(t, s.stream.Publish([]agent.Event{event}))
		return true
	}

	require.True(t, report(a, b))
	snapshot := s.Status()
	require.Len(t, snapshot.Background, 2)
	require.NotNil(t, snapshot.Background[0].Cancel)
	require.NoError(t, json.Unmarshal([]byte(`{"processId":"tampered"}`), snapshot.Background[0].Cancel))
	snapshot.Background[0].Title = "modified"
	require.Equal(t, "one", s.Status().Background[0].Title)
	require.False(t, s.Status().Background[0].Cancel.Equal(snapshot.Background[0].Cancel))
	require.False(t, report(b, a))
	a.Title = "updated"
	require.True(t, report(b, a))
	require.True(t, report(b))
	require.True(t, report())
	assert.Empty(t, s.Status().Background)

	stream, err := s.Events()
	require.NoError(t, err)
	for _, count := range []int{2, 2, 1, 0} {
		event, err := stream.Next(t.Context())
		require.NoError(t, err)
		assert.Equal(t, agent.EventSessionStateUpdate, event.Type())
		payload := event.Payload.(agent.StateUpdatePayload)
		assert.Equal(t, agent.StateIdle, payload.State)
		assert.Equal(t, agent.StateIdle, payload.PreviousState)
		assert.Len(t, payload.Background, count)
		assert.Nil(t, event.Work)
		assert.Empty(t, payload.StopReason)
		assert.Nil(t, payload.Error)
	}
}
