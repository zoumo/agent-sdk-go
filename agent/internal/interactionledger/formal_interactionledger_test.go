package interactionledger_test

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/interactionledger"
)

func TestFormalInteractionLedgerUnknown(t *testing.T) {
	var slot interactionledger.Slot
	require.True(t, slot.Claim())
	require.True(t, slot.CompleteTerminal(agent.InteractionFailed, "answer_outcome_unknown"))
	require.False(t, slot.Claim(), "admitted after unknown dispatch")
	result := slot.Resolve(interactionledger.Result{Outcome: agent.InteractionExpired}, "session_closed")
	assert.Equal(t, interactionledger.Result{Outcome: agent.InteractionFailed, Reason: "answer_outcome_unknown"}, result)
}

func TestFormalInteractionLedgerLateRelease(t *testing.T) {
	var slot interactionledger.Slot
	require.True(t, slot.Claim())
	require.True(t, slot.ReleaseNotSent())
	fallback := interactionledger.Result{Outcome: agent.InteractionCancelled, Reason: "native_resolved"}
	require.Equal(t, fallback, slot.Resolve(fallback, "native_resolved"))
	released := slot.ReleaseNotSent()
	assert.False(t, slot.Claim(), "late non-delivery reopened resolved slot")
	assert.False(t, released)
}

func TestFormalInteractionLedgerContended(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var slot interactionledger.Slot
		require.True(t, slot.Claim())
		require.False(t, slot.Claim(), "two overlapping admissions")
		result := make(chan interactionledger.Result, 1)
		go func() {
			result <- slot.Resolve(interactionledger.Result{Outcome: agent.InteractionExpired}, "session_closed")
		}()
		synctest.Wait()
		assert.Empty(t, result)
		require.True(t, slot.CompleteSent(agent.InteractionAnswered))
		select {
		case settled := <-result:
			assert.Equal(t, interactionledger.Result{Outcome: agent.InteractionAnswered, Reason: "session_closed"}, settled)
		case <-time.After(time.Second):
			t.Fatal("Resolve did not resume")
		}
	})
}

func TestFormalInteractionLedgerRepeat(t *testing.T) {
	var slot interactionledger.Slot
	first := interactionledger.Result{Outcome: agent.InteractionCancelled, Reason: "native_resolved"}
	second := interactionledger.Result{Outcome: agent.InteractionExpired, Reason: "turn_completed"}
	require.Equal(t, first, slot.Resolve(first, first.Reason))
	assert.Equal(t, first, slot.Resolve(second, second.Reason), "second Resolve replaced first result")
}
