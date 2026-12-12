package agent

import "context"

// Core owns Core-scoped lifecycle resources. An adapter may share one
// native connection across sessions or create native resources per session.
type Core interface {
	// Start acquires Core-scoped resources and enters the started state.
	// It returns the base capabilities supplied by the adapter; the lifecycle
	// freezes a copy and returns copies from repeated calls without creating
	// another owner. After an admitted Stop, Start cannot be called again.
	Start(ctx context.Context) (Capabilities, error)

	// Open creates a new native main session with a nonempty, stable identity.
	// An adapter may assign that identity through an official native creation
	// option and return after initialization, before later session notifications.
	// The Core must have been started successfully.
	Open(ctx context.Context, options OpenOptions) (Session, error)

	// Resume restores an existing native main session instead of creating one.
	// The Core must have been started successfully. Saved native history may
	// support recovery but must not be emitted as live events.
	Resume(ctx context.Context, options ResumeOptions) (Session, error)

	// Stop releases only resources owned by this Core. It rejects the call
	// while a session is open or a Core operation uses its resources. Once
	// admitted, Stop is terminal even if release fails: it releases at most
	// once, caches the release result, and prevents later Start, Open, or Resume.
	// Repeating Stop returns the same cached result.
	Stop(ctx context.Context) error

	Wait(ctx context.Context) error
}
