package codextest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/client/codex"
)

// AssertZeroAnswerHandleFailsLocally checks the same zero-value contract in the
// component test and the transport parity matrix.
func AssertZeroAnswerHandleFailsLocally(t *testing.T) {
	t.Helper()
	var r codex.Request
	require.False(t, r.ID().Valid() || r.Method() != "" || r.Params() != nil, "zero request invented identity")
	data, err := r.Data()
	require.False(t, data != nil || !errors.Is(err, codex.ErrInvalidAnswerHandle), "zero request Data = %#v %v", data, err)

	h := r.Handle()
	select {
	case <-h.Done():
	case <-time.After(3 * time.Second):
		require.FailNow(t, "answer handle did not terminate")
	}
	require.ErrorIs(t, h.Err(), codex.ErrInvalidAnswerHandle)
	for _, err := range []error{
		h.Answer(context.Background(), nil),
		h.Reject(context.Background(), &codex.RPCError{Code: -1, Message: "invalid"}),
	} {
		var answer *codex.AnswerError
		require.ErrorAs(t, err, &answer)
		assert.Equal(t, codex.NotSent, answer.Dispatch)
		assert.Equal(t, r.Method(), answer.Method)
		assert.Equal(t, r.ID(), answer.ID)
		require.ErrorIs(t, err, codex.ErrInvalidAnswerHandle)
	}
	require.ErrorIs(t, h.Cancel(), codex.ErrInvalidAnswerHandle, "zero handle cancellation succeeded")
}
