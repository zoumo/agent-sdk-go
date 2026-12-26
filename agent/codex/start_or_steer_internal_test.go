package agentcodex

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

func TestStartOrSteerRefusesLocalConcurrentWrite(t *testing.T) {
	tests := []struct {
		name  string
		setup func(*testing.T, *mainTurnOwnership)
	}{
		{
			name:  "concurrent write",
			setup: func(t *testing.T, work *mainTurnOwnership) { beginTestSubmit(t, work) },
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := &session{provider: New(Config{})}
			test.setup(t, &s.mainTurn)

			receipt, err := s.StartOrSteer(context.Background(), agent.Input{
				Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "retained"}}},
			})
			require.NoError(t, err)
			assert.Equal(t, agent.InputNotApplied, receipt.Result)
			assert.Empty(t, receipt.Submission)
			require.NotNil(t, receipt.Acceptance.Sent)
			assert.False(t, *receipt.Acceptance.Sent)
			assert.Nil(t, receipt.Acceptance.NativeAccepted)
			assert.Nil(t, receipt.Acceptance.NativeRecorded)
		})
	}
}

func TestStartOrSteerClosedSessionRemainsAnError(t *testing.T) {
	s := &session{provider: New(Config{}), closed: true}
	_, err := s.StartOrSteer(context.Background(), agent.Input{
		Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "closed"}}},
	})
	require.Error(t, err)
	assert.Equal(t, agent.ErrorClosed, agent.CodeOf(err))
}
