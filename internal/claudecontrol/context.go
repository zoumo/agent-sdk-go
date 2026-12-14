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

type modelResponseAdmittedKey struct{}

// WithModelResponseAdmitted settles the request on the reader and reports
// when the matching success response has queued the model change observation.
func WithModelResponseAdmitted(ctx context.Context, admitted func()) context.Context {
	return context.WithValue(ctx, modelResponseAdmittedKey{}, admitted)
}

func ModelResponseAdmitted(ctx context.Context) func() {
	admitted, _ := ctx.Value(modelResponseAdmittedKey{}).(func())
	return admitted
}
