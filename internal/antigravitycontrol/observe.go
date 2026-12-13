package antigravitycontrol

import "context"

type sessionObservationKey struct{}

// WithSessionObservation configures the native client's delivery during the
// unified adapter's Initialize call.
func WithSessionObservation(ctx context.Context, nativeEvents bool) context.Context {
	return context.WithValue(ctx, sessionObservationKey{}, nativeEvents)
}

func SessionObservationFromContext(ctx context.Context) (nativeEvents, configured bool) {
	nativeEvents, configured = ctx.Value(sessionObservationKey{}).(bool)
	return nativeEvents, configured
}
