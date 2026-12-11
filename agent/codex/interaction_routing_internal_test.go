package agentcodex

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/interactionledger"
)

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
	interaction := s.interactions[ref]
	s.mu.Unlock()
	require.NotNil(t, interaction)
	return interaction.request.Context(), func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.interactions[ref] == interaction && interaction.slot.State() == interactionledger.Pending
	}
}
