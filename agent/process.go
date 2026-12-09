package agent

import "context"

// LocalProcessOwner is an optional capability of a Session or Core. The
// handle belongs to one locally owned process instance, not a persistent ID.
type LocalProcessOwner interface {
	LocalProcess() (LocalProcess, bool)
}

// LocalProcess reports two independent, retained results. Waiting neither
// starts cleanup nor claims the event stream. Context cancellation only stops
// the caller's wait.
type LocalProcess interface {
	// WaitExit returns a result only after the owned process was waited on.
	WaitExit(context.Context) (ProcessExit, error)
	// WaitRelease returns nil only after local teardown and SDK output
	// handoff. It does not wait for a consumer of the public agent stream.
	WaitRelease(context.Context) error
}

// ProcessExit is the result of the owner's sole process wait. Expected means
// the owner accepted an explicit shutdown before it recorded the exit. A nil
// WaitErr means zero exit status, not necessarily an expected exit or release.
type ProcessExit struct {
	Expected bool
	WaitErr  error
}
