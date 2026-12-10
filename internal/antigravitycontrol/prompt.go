package antigravitycontrol

import (
	"context"
	"sync/atomic"
)

type promptWriteAttemptKey struct{}

func WithPromptWriteAttempt(ctx context.Context, attempted *atomic.Bool) context.Context {
	return context.WithValue(ctx, promptWriteAttemptKey{}, attempted)
}

func PromptWriteAttemptFromContext(ctx context.Context) *atomic.Bool {
	attempted, _ := ctx.Value(promptWriteAttemptKey{}).(*atomic.Bool)
	return attempted
}
