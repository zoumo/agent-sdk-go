package agentclaude

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/claude"
)

func TestClaudeInjectReadinessVerifiedRequiresFirstInputAndTransitions(t *testing.T) {
	s := &session{}
	s.injectReadiness.mode = injectInitRequiresFirstInput

	before := s.InjectReadiness()
	assert.Equal(t, agent.InjectReadinessNotReady, before.Status)
	assert.Equal(t, agent.InjectChannelSingle, before.Channel)
	assert.True(t, before.RequiresFirstInputForInit)
	assert.Equal(t, "init_requires_first_input", before.Reason)

	// Once first input has been attempted before live init arrives, readiness is unknown.
	s.injectReadiness.inputAttempted = true
	afterAttempt := s.InjectReadiness()
	assert.Equal(t, agent.InjectReadinessUnknown, afterAttempt.Status)
	assert.False(t, afterAttempt.RequiresFirstInputForInit)
	assert.Equal(t, "first_input_sent_awaiting_init", afterAttempt.Reason)

	// Live supported init resolves readiness.
	s.recordInjectInitLocked("2.1.341")
	ready := s.InjectReadiness()
	assert.Equal(t, agent.InjectReadinessSupported, ready.Status)
	assert.Equal(t, agent.InjectChannelSingle, ready.Channel)
	assert.True(t, s.injectSupported)

	// Closed session reports unknown with channel none.
	s.closed = true
	closed := s.InjectReadiness()
	assert.Equal(t, agent.InjectReadinessUnknown, closed.Status)
	assert.Equal(t, agent.InjectChannelNone, closed.Channel)
	assert.Equal(t, "session_closed", closed.Reason)
}

func TestClaudeInjectReadinessConflictingInitFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name  string
		first string
		next  string
	}{
		{"supported then unsupported", "2.1.341", "2.1.258"},
		{"unsupported then supported", "2.1.258", "2.1.341"},
		{"same supported class distinct versions", "2.1.341", "2.1.342"},
		{"same unsupported class distinct versions", "2.1.258", "2.1.292"},
		{"supported then missing", "2.1.341", ""},
		{"unsupported then missing", "2.1.258", ""},
		{"missing then supported", "", "2.1.341"},
		{"missing then unsupported", "", "2.1.258"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &session{}
			s.recordInjectInitLocked(tc.first)
			s.recordInjectInitLocked(tc.next)
			assert.False(t, s.injectSupported)
			got := s.InjectReadiness()
			assert.Equal(t, agent.InjectReadinessUnknown, got.Status)
			assert.Equal(t, agent.InjectChannelSingle, got.Channel)
			assert.Equal(t, "init_version_conflict", got.Reason)
		})
	}
}

func TestClaudeInjectInitVersionRepeatsAndConflictPersistence(t *testing.T) {
	for _, tc := range []struct {
		name       string
		versions   []string
		wantStatus agent.InjectReadinessStatus
		wantChan   agent.InjectChannel
		wantReason string
		wantReady  bool
	}{
		{
			name:       "same supported version repeated",
			versions:   []string{"2.1.341", "2.1.341"},
			wantStatus: agent.InjectReadinessSupported,
			wantChan:   agent.InjectChannelSingle,
			wantReason: "init_version_supported",
			wantReady:  true,
		},
		{
			name:       "same unsupported version repeated",
			versions:   []string{"2.1.258", "2.1.258"},
			wantStatus: agent.InjectReadinessUnsupported,
			wantChan:   agent.InjectChannelNone,
			wantReason: "init_version_unsupported",
		},
		{
			name:       "supported conflict persists across repeats",
			versions:   []string{"2.1.341", "2.1.342", "2.1.341", "2.1.342"},
			wantStatus: agent.InjectReadinessUnknown,
			wantChan:   agent.InjectChannelSingle,
			wantReason: "init_version_conflict",
		},
		{
			name:       "unsupported conflict persists across repeats",
			versions:   []string{"2.1.258", "2.1.292", "2.1.258", "2.1.292"},
			wantStatus: agent.InjectReadinessUnknown,
			wantChan:   agent.InjectChannelSingle,
			wantReason: "init_version_conflict",
		},
		{
			name:       "conflict does not clear on original version",
			versions:   []string{"2.1.341", "2.1.258", "2.1.341"},
			wantStatus: agent.InjectReadinessUnknown,
			wantChan:   agent.InjectChannelSingle,
			wantReason: "init_version_conflict",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &session{}
			for _, version := range tc.versions {
				s.recordInjectInitLocked(version)
			}
			assert.Equal(t, tc.wantReady, s.injectSupported)
			got := s.InjectReadiness()
			assert.Equal(t, tc.wantStatus, got.Status)
			assert.Equal(t, tc.wantChan, got.Channel)
			assert.Equal(t, tc.wantReason, got.Reason)
		})
	}
}

func TestClaudeSubagentInitDoesNotAffectMainReadiness(t *testing.T) {
	s := &session{id: "main-1"}
	s.injectReadiness.mode = injectInitIndependent
	agentID := "child-1"
	_, err := s.convertEvent(claude.Received{
		Kind: claude.ReceivedNative,
		Event: &claude.Event{
			Type:      "system",
			Subtype:   "init",
			SessionID: "main-1",
			AgentID:   &agentID,
			System: &claude.SystemEvent{
				ClaudeCodeVersion: "2.1.341",
			},
		},
	})
	assert.NoError(t, err)
	assert.False(t, s.injectSupported)
	assert.Equal(t, agent.InjectReadinessNotReady, s.InjectReadiness().Status)

	_, err = s.convertEvent(claude.Received{
		Kind: claude.ReceivedNative,
		Event: &claude.Event{
			Type:      "system",
			Subtype:   "init",
			SessionID: "main-1",
			System: &claude.SystemEvent{
				ClaudeCodeVersion: "2.1.341",
			},
		},
	})
	assert.NoError(t, err)
	assert.True(t, s.injectSupported)
	assert.Equal(t, agent.InjectReadinessSupported, s.InjectReadiness().Status)

	for _, version := range []string{"2.1.342", "2.1.258"} {
		_, err = s.convertEvent(claude.Received{
			Kind: claude.ReceivedNative,
			Event: &claude.Event{
				Type:      "system",
				Subtype:   "init",
				SessionID: "main-1",
				AgentID:   &agentID,
				System: &claude.SystemEvent{
					ClaudeCodeVersion: version,
				},
			},
		})
		assert.NoError(t, err)
		assert.True(t, s.injectSupported)
		got := s.InjectReadiness()
		assert.Equal(t, agent.InjectReadinessSupported, got.Status)
		assert.Equal(t, "init_version_supported", got.Reason)
	}
}

func TestClaudeReplayInitDoesNotAffectMainReadiness(t *testing.T) {
	isReplay := true

	t.Run("replay supported init before live init stays not_ready", func(t *testing.T) {
		s := &session{id: "main-1"}
		s.injectReadiness.mode = injectInitIndependent
		events, err := s.convertEvent(claude.Received{
			Kind: claude.ReceivedNative,
			Event: &claude.Event{
				Type:      "system",
				Subtype:   "init",
				SessionID: "main-1",
				IsReplay:  &isReplay,
				System: &claude.SystemEvent{
					ClaudeCodeVersion: "2.1.341",
				},
			},
		})
		assert.NoError(t, err)
		assert.Empty(t, events)
		assert.False(t, s.injectSupported)
		got := s.InjectReadiness()
		assert.Equal(t, agent.InjectReadinessNotReady, got.Status)
		assert.Equal(t, agent.InjectChannelSingle, got.Channel)
		assert.Equal(t, "awaiting_init", got.Reason)
	})

	t.Run("replay conflicting init after live init does not poison readiness", func(t *testing.T) {
		s := &session{id: "main-1"}
		s.injectReadiness.mode = injectInitIndependent
		s.recordInjectInitLocked("2.1.341")
		events, err := s.convertEvent(claude.Received{
			Kind: claude.ReceivedNative,
			Event: &claude.Event{
				Type:      "system",
				Subtype:   "init",
				SessionID: "main-1",
				IsReplay:  &isReplay,
				System: &claude.SystemEvent{
					ClaudeCodeVersion: "2.1.258",
				},
			},
		})
		assert.NoError(t, err)
		assert.Empty(t, events)
		assert.True(t, s.injectSupported)
		got := s.InjectReadiness()
		assert.Equal(t, agent.InjectReadinessSupported, got.Status)
		assert.Equal(t, agent.InjectChannelSingle, got.Channel)
		assert.Equal(t, "init_version_supported", got.Reason)
	})
}
