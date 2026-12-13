package claudecontrol

import "context"

const (
	ContextSummaryObserved = "internal_context_summary_observed"
	LiveConsumed           = "internal_live_consumed"
	LiveUnmapped           = "internal_live_unmapped"
)

type liveFramesKey struct{}

func CaptureLiveFrames(ctx context.Context) context.Context {
	return context.WithValue(ctx, liveFramesKey{}, true)
}

func CapturesLiveFrames(ctx context.Context) bool {
	return ctx.Value(liveFramesKey{}) == true
}

type ContextSummary struct {
	Generation uint64
}
