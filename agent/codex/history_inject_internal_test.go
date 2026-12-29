package agentcodex

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/codex"
)

func TestInjectHistoryDoesNotWriteDuringOverlapOrRecovery(t *testing.T) {
	for name, setup := range map[string]func(*testing.T, *session){
		"query in flight":     func(t *testing.T, s *session) { beginTestSubmit(t, &s.mainTurn) },
		"injection in flight": func(t *testing.T, s *session) { require.True(t, s.mainTurn.beginInject()) },
		"write pending": func(t *testing.T, s *session) {
			s.mainTurn.writeDone = make(chan struct{})
		},
		"recovering": func(t *testing.T, s *session) {
			s.reconciling = true
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := &session{provider: New(Config{})}
			setup(t, s)
			wantCode := agent.ErrorFailedPrecondition
			if name == "recovering" {
				info := s.InjectReadiness()
				assert.Equal(t, agent.InjectReadinessNotReady, info.Status)
				assert.Equal(t, "session_recovering", info.Reason)
				wantCode = agent.ErrorUnavailable
			}
			receipt, err := s.InjectHistory(context.Background(), []agent.HistoryMessage{
				{Role: agent.HistoryRoleUser, Content: agent.ContentBlock{Text: &agent.ContentBlockText{Text: "context"}}},
			})
			require.Error(t, err)
			assert.Equal(t, wantCode, agent.CodeOf(err))
			assert.Equal(t, agent.Acceptance{Sent: new(false)}, receipt.Acceptance)
		})
	}
}

func TestCodexInjectReadinessResetsWhenNativeAttachmentChanges(t *testing.T) {
	first := &codex.Session{}
	second := &codex.Session{}
	s := &session{native: first}

	// Simulate observed unsupported on first attachment.
	s.mu.Lock()
	s.recordInjectOutcomeLocked(first, rpcOutcome{
		acceptance: agent.Acceptance{Sent: new(true), NativeAccepted: new(false)},
		rejection:  &codex.RPCError{Code: -32601},
	}, true)
	s.mu.Unlock()
	assert.Equal(t, agent.InjectReadinessUnsupported, s.InjectReadiness().Status)

	// Simulate recovery swapping s.native to a new connection.
	s.mu.Lock()
	s.native = second
	s.mu.Unlock()
	got := s.InjectReadiness()
	assert.Equal(t, agent.InjectReadinessUnknown, got.Status)
	assert.Equal(t, "no_authoritative_capability_query", got.Reason)

	// Stale completion from first attachment must not overwrite second.
	s.mu.Lock()
	s.recordInjectOutcomeLocked(first, rpcOutcome{
		acceptance: agent.Acceptance{Sent: new(true), NativeAccepted: new(true)},
	}, true)
	s.mu.Unlock()
	assert.Equal(t, agent.InjectReadinessUnknown, s.InjectReadiness().Status)
}
