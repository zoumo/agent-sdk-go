package claudecontrol

import "context"

const (
	ModelChangeAccepted    = "internal_model_change_accepted"
	ContextSummaryObserved = "internal_context_summary_observed"
	LiveConsumed           = "internal_live_consumed"
	LiveUnmapped           = "internal_live_unmapped"
	ResumeStaging          = "resume event staging"
)

type liveProjectionKey struct{}

// WithLiveProjection opts into adapter gap records and optional raw delivery.
func WithLiveProjection(ctx context.Context, capture bool) context.Context {
	return context.WithValue(ctx, liveProjectionKey{}, capture)
}

func LiveProjection(ctx context.Context) (observe, capture bool) {
	capture, enabled := ctx.Value(liveProjectionKey{}).(bool)
	return enabled, capture
}

type ContextSummary struct {
	Generation uint64
}

type modelResponseAdmissionKey struct{}

// The matching success response can take ownership of settling an adapter
// model edit. A canceled or failed caller can settle it first.
func WithModelResponseAdmission(ctx context.Context, admit func() bool) context.Context {
	return context.WithValue(ctx, modelResponseAdmissionKey{}, admit)
}

func ModelResponseAdmission(ctx context.Context) func() bool {
	admit, _ := ctx.Value(modelResponseAdmissionKey{}).(func() bool)
	return admit
}
