package agent

import "context"

// Session owns a stable main-session identity, one event stream and the current
// native attachment. Replacing the attachment invalidates its interaction authority.
type Session interface {
	// ID is the nonempty native main-session identity fixed before Open or
	// Resume returns. It remains unchanged for the session's lifetime.
	ID() string

	// Status reads the current attachment without I/O or an event subscription.
	Status() SessionStatus

	Capabilities() Capabilities
	EffectiveTools() EffectiveTools

	// Events returns the session's only event stream. Only the first successful
	// call may return a stream; later calls must fail. A stream has one
	// consumer. Accepted live events can be drained after Close once live
	// delivery has started. Closing before replay completion terminates replay.
	Events() (EventStream, error)

	// StartOrSteer validates and copies input before writing to the native
	// protocol. It tries to join acceptable active work, otherwise it starts or
	// hands the input to native scheduling. It never queues, waits for idle,
	// persists, or retries. An adapter may retain internal attribution state for
	// accepted input without claiming the provider scheduled it. InputNotApplied
	// leaves Submission empty and leaves the input with the caller.
	StartOrSteer(ctx context.Context, input Input) (InputReceipt, error)

	// Answer rechecks the live session, request identity, and answer kind before
	// sending. An interaction is answerable at most once.
	Answer(
		ctx context.Context,
		interaction InteractionRef,
		answer Answer,
	) (InteractionReceipt, error)

	// Interrupt stops the foreground request already confirmed for this session.
	// It returns no_active_work without a native interrupt when none is active.
	Interrupt(
		ctx context.Context,
		options InterruptOptions,
	) (InterruptReceipt, error)

	// Close releases this session attachment and its session-owned resources
	// without stopping the provider or recursively stopping all child agents. It
	// rejects new operations, invalidates unsettled interactions, does not wait
	// for external consumers, and returns the same cleanup result when repeated.
	Close(ctx context.Context) error

	Wait(ctx context.Context) error
}

// BackgroundCanceler is an optional Session capability for stopping individual
// background work items that carry a cancel object in Status.
type BackgroundCanceler interface {
	// CancelBackground submits a stop for work authorized by this attachment.
	// Successful submission alone does not remove work from Status.
	CancelBackground(ctx context.Context, cancel *BackgroundCancel) error
}

// PendingInteractionReader is an optional Session capability for reading the
// current attachment's interaction requests.
type PendingInteractionReader interface {
	// PendingInteractions returns independent copies of the original request
	// events. An in-flight answer remains visible while it might be retried.
	// An empty result reports no pending interactions. A closed attachment
	// returns ErrorClosed. Answer still checks whether it can admit a reply.
	PendingInteractions() ([]Event, error)
}

// Acceptance records three independent stages of native acceptance.
type Acceptance struct {
	Sent           *bool
	NativeAccepted *bool
	NativeRecorded *bool
}

// InputResult records whether StartOrSteer applied the input. Detailed
// evidence lives in Acceptance; errors carry an unknown or rejected result.
type InputResult string

const (
	// InputApplied reports a successful submission. Acceptance records native evidence.
	InputApplied InputResult = "applied"
	// InputNotApplied means the input was definitely not applied. Submission is
	// empty; the caller retains the input and controls any retry.
	InputNotApplied InputResult = "not_applied"
)

// InputReceipt identifies a submission, describes the observed result, and
// records the acceptance stages observed for it. Submission identifies the
// applied input; it is empty for InputNotApplied and does not prove execution
// started or completed.
type InputReceipt struct {
	Submission string
	Result     InputResult
	Acceptance Acceptance
}

// InteractionReceipt identifies the answered interaction and acceptance
// stages observed during the answer operation.
type InteractionReceipt struct {
	Interaction InteractionRef
	Acceptance  Acceptance
}

type InterruptOptions struct {
	OncePerTarget bool
}

// InterruptResult describes the native control outcome of an interrupt.
type InterruptResult string

const (
	InterruptAcknowledged InterruptResult = "control_acknowledged"
	InterruptNoActiveWork InterruptResult = "no_active_work"
)

// InterruptReceipt records the control acknowledgement observed for the
// interrupt. The selected native target remains private to the session.
type InterruptReceipt struct {
	Result     InterruptResult
	Acceptance Acceptance
}
