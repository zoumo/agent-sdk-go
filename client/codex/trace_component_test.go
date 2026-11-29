package codex_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/client/codex"
	"github.com/zoumo/agent-sdk-go/client/codex/types"
)

const traceParent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"

func TestTraceContextHelpers(t *testing.T) {
	for _, ctx := range []context.Context{nil, context.Background()} {
		_, ok := codex.TraceContextFromContext(ctx)
		assert.False(t, ok)
	}
	original := codex.TraceContext{Traceparent: types.Some(traceParent)}
	ctx := codex.WithTraceContext(context.Background(), original)
	derived, cancel := context.WithCancel(ctx)
	defer cancel()
	got, ok := codex.TraceContextFromContext(derived)
	require.True(t, ok)
	assert.Equal(t, original, got)
	invalid := types.W3cTraceContext{Tracestate: types.Some("invalid")}
	ctx = codex.WithTraceContext(derived, invalid)
	got, ok = codex.TraceContextFromContext(ctx)
	require.True(t, ok, "reading a carrier does not validate it")
	assert.Equal(t, invalid, got)
	got, _ = codex.TraceContextFromContext(derived)
	assert.Equal(t, original, got, "overrides do not change the parent context")
}
