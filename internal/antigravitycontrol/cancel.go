package antigravitycontrol

import (
	"context"
	"sync/atomic"
)

type cancelWriteKey struct{}

type CancelWrite struct {
	started atomic.Bool
}

func (w *CancelWrite) Started() bool {
	return w.started.Load()
}

func (w *CancelWrite) MarkStarted() {
	w.started.Store(true)
}

func WithCancelWrite(ctx context.Context, write *CancelWrite) context.Context {
	return context.WithValue(ctx, cancelWriteKey{}, write)
}

func CancelWriteFromContext(ctx context.Context) *CancelWrite {
	write, _ := ctx.Value(cancelWriteKey{}).(*CancelWrite)
	return write
}
