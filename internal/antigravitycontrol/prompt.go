package antigravitycontrol

import (
	"context"
	"sync/atomic"
)

type promptWriteStateKey struct{}

type PromptWriteState struct {
	attempted atomic.Bool
	ambiguous atomic.Bool
}

func (s *PromptWriteState) Attempted() bool {
	return s.attempted.Load()
}

func (s *PromptWriteState) MarkAttempted() {
	s.attempted.Store(true)
}

func (s *PromptWriteState) Ambiguous() bool {
	return s.ambiguous.Load()
}

func (s *PromptWriteState) MarkAmbiguous() {
	s.ambiguous.Store(true)
}

func WithPromptWriteState(ctx context.Context, state *PromptWriteState) context.Context {
	return context.WithValue(ctx, promptWriteStateKey{}, state)
}

func PromptWriteStateFromContext(ctx context.Context) *PromptWriteState {
	state, _ := ctx.Value(promptWriteStateKey{}).(*PromptWriteState)
	return state
}
