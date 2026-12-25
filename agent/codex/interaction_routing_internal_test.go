package agentcodex

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventstream"
	"github.com/zoumo/agent-sdk-go/agent/internal/interactionledger"
)

func TestInteractionAnswerRequiresPublishedRequest(t *testing.T) {
	s := &session{id: "root", provider: New(Config{}), stream: eventstream.New(eventstream.Hooks{})}
	t.Cleanup(func() {
		s.stream.ObservationEnded(nil)
		<-s.stream.Done()
	})
	interaction := &pendingInteraction{method: "item/tool/requestUserInput"}
	events, err := s.registerInteraction(interaction, agent.InteractionRequest{
		Kind: agent.InteractionForm, Message: "test publication gate", RequestedSchema: map[string]any{},
	})
	require.NoError(t, err)
	ref := events[0].Payload.(agent.InteractionRequestedPayload).Interaction
	pending, err := s.PendingInteractions()
	require.NoError(t, err)
	require.Empty(t, pending)
	answer := agent.FormAnswer{Outcome: agent.FormCancel}
	_, err = s.Answer(t.Context(), ref, answer)
	var failure *agent.Error
	require.ErrorAs(t, err, &failure)
	require.Equal(t, agent.ErrorReasonInvalidInteractionRef, failure.Reason)

	stream, err := s.Events()
	require.NoError(t, err)
	require.NoError(t, s.pushEvents(events))
	event, err := stream.Next(t.Context())
	require.NoError(t, err)
	require.Equal(t, ref, event.Payload.(agent.InteractionRequestedPayload).Interaction)
	_, err = s.Answer(t.Context(), ref, answer)
	require.ErrorAs(t, err, &failure)
	require.Equal(t, agent.ErrorReasonElicitationToolDisabled, failure.Reason)
}

func TestConfirmedInteractionThreadRequiresSessionTree(t *testing.T) {
	parents := map[string]string{
		"child":       "root",
		"grandchild":  "child",
		"foreign":     "foreign-root",
		"cyclic-a":    "cyclic-b",
		"cyclic-b":    "cyclic-a",
		"unconfirmed": "",
	}
	parentThread := func(threadID string) string {
		return parents[threadID]
	}

	tests := []struct {
		name     string
		threadID string
		want     string
	}{
		{name: "root", threadID: "root", want: "root"},
		{name: "direct child", threadID: "child", want: "child"},
		{name: "nested child", threadID: "grandchild", want: "grandchild"},
		{name: "foreign tree", threadID: "foreign", want: ""},
		{name: "unconfirmed parent", threadID: "unconfirmed", want: ""},
		{name: "cycle", threadID: "cyclic-a", want: ""},
		{name: "empty identity", threadID: "", want: ""},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := confirmedInteractionThread("root", test.threadID, parentThread)
			assert.Equal(t, test.want, got)
		})
	}
}

// ObservePendingNativeRequestForTest distinguishes native invalidation from
// removal by the adapter observer.
func ObservePendingNativeRequestForTest(t *testing.T, sessionValue agent.Session, ref agent.InteractionRef) (context.Context, func() bool) {
	t.Helper()
	s, ok := sessionValue.(*session)
	require.True(t, ok)
	s.mu.Lock()
	interaction := s.interactions.Get(ref)
	s.mu.Unlock()
	require.NotNil(t, interaction)
	return interaction.request.Context(), func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.interactions.Get(ref) == interaction && interaction.State() == interactionledger.Pending
	}
}
