package agentcodex

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/codex"
)

func TestArchiveReceiptDispatch(t *testing.T) {
	for _, operation := range []string{"archive", "unarchive"} {
		for _, tc := range []struct {
			name       string
			method     string
			dispatch   codex.DispatchState
			cause      error
			code       agent.ErrorCode
			acceptance agent.Acceptance
		}{
			{
				"read timeout", "thread/read", codex.OutcomeUnknown, context.DeadlineExceeded,
				agent.ErrorUnavailable,
				agent.Acceptance{Sent: new(false)},
			},
			{
				"read rejected", "thread/read", codex.Responded, &codex.RPCError{Code: -32600, Message: "missing thread"},
				agent.ErrorNativeRejected,
				agent.Acceptance{Sent: new(false)},
			},
			{
				"write timeout after dispatch", "thread/" + operation, codex.OutcomeUnknown, context.DeadlineExceeded,
				agent.ErrorOutcomeUnknown,
				agent.Acceptance{Sent: new(true)},
			},
			{
				"write rejected", "thread/" + operation, codex.Responded, &codex.RPCError{Code: -32010, Message: "refused"},
				agent.ErrorNativeRejected,
				agent.Acceptance{Sent: new(true), NativeAccepted: new(false)},
			},
		} {
			t.Run(operation+"/"+tc.name, func(t *testing.T) {
				call := &codex.CallError{Method: tc.method, Dispatch: tc.dispatch, Written: true, Cause: tc.cause}
				receipt, err := archiveReceipt(operation, call)
				require.ErrorIs(t, err, call)
				assert.ErrorIs(t, err, tc.cause)
				assert.Equal(t, tc.code, agent.CodeOf(err))
				assert.Equal(t, tc.acceptance, receipt.Acceptance)
				if tc.code == agent.ErrorUnavailable {
					assert.NotContains(t, err.Error(), "do not retry")
				}
			})
		}
	}
}
