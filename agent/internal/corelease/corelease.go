// Package corelease owns the Core-scoped state shared by unified Agent
// adapters. It stores native resources opaquely and never invokes Session
// methods.
package corelease

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"github.com/zoumo/agent-sdk-go/agent"
)

type state uint8

func OpenError(err error) error {
	if _, recorded := errors.AsType[*agent.OpenFailure](err); err == nil || recorded {
		return err
	}
	return &agent.OpenFailure{Cause: err, Released: true}
}

const (
	stateNew state = iota
	stateStarted
	stateRecovering
	stateFailed
	stateStopped
)

// Core owns one Core-scoped resource and the identities of Sessions
// opened from it. The adapter supplies resource acquisition, release and the
// base capabilities.
type Core[R any, I comparable] struct {
	mu           sync.Mutex
	capabilities agent.Capabilities
	acquire      func(context.Context) (R, error)
	release      func(context.Context, R) error
	state        state
	resource     R
	opening      int
	sessions     map[I]struct{}
	stopErr      error
	generation   atomic.Uint64
	shared       *Connection
	observe      func(R) (<-chan struct{}, func() error)
	recovery     *Recovery[R, I]
	cancel       context.CancelFunc
	recovered    chan struct{}
	done         chan struct{}
	cause        error
}

// New constructs Core lease tracking. Acquire and release callbacks run while
// Core mutation is serialized and must not re-enter this module. A nil
// acquire and release support adapters without a Core-scoped resource.
func New[R any, I comparable](
	capabilities agent.Capabilities,
	acquire func(context.Context) (R, error),
	release func(context.Context, R) error,
) *Core[R, I] {
	return &Core[R, I]{
		capabilities: capabilities.Clone(),
		done:         make(chan struct{}),
		acquire:      acquire,
		release:      release,
	}
}

// Start acquires the Core resource once and returns a copy of the base
// capabilities and whether the resource was already started. A failed
// acquisition leaves the lifecycle retryable.
func (l *Core[R, I]) Start(ctx context.Context) (agent.Capabilities, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.checkShared()

	switch l.state {
	case stateStarted, stateRecovering:
		return l.capabilities.Clone(), true, nil
	case stateFailed, stateStopped:
		return agent.Capabilities{}, false, coreStoppedError()
	}

	var (
		resource R
		err      error
	)
	if l.acquire != nil {
		resource, err = l.acquire(ctx)
		if err != nil {
			return agent.Capabilities{}, false, err
		}
	}
	l.resource = resource
	l.state = stateStarted
	if l.observe != nil {
		l.bindShared(l.observe(resource))
	}
	return l.capabilities.Clone(), false, nil
}

// Open reserves one in-flight operation, runs open outside the lifecycle lock,
// and settles the reservation automatically. A successful callback registers
// the returned Session identity; a failed callback registers nothing.
func (l *Core[R, I]) Open(
	ctx context.Context,
	open func(context.Context, R) (I, error),
) (I, error) {
	resource, connection, err := l.reserve()
	if err != nil {
		var zero I
		return zero, err
	}

	identity, err := open(ctx, resource)

	l.mu.Lock()
	defer l.mu.Unlock()
	if err == nil && l.recovery != nil {
		l.checkShared()
		if l.state != stateStarted || connection != l.shared {
			l.mu.Unlock()
			err = l.recovery.Discard(identity)
			l.mu.Lock()
		}
	}
	l.opening--
	if err != nil {
		var zero I
		return zero, err
	}
	if l.sessions == nil {
		l.sessions = make(map[I]struct{})
	}
	l.sessions[identity] = struct{}{}
	return identity, nil
}

// Use reserves a started Core for an operation that returns no live Session.
// The reservation includes any cleanup done by use.
func (l *Core[R, I]) Use(ctx context.Context, use func(context.Context, R) error) error {
	resource, _, err := l.reserve()
	if err != nil {
		return err
	}
	defer func() {
		l.mu.Lock()
		l.opening--
		l.mu.Unlock()
	}()
	return use(ctx, resource)
}

func (l *Core[R, I]) reserve() (R, *Connection, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	resource, err := l.resourceLocked()
	if err == nil {
		l.opening++
	}
	return resource, l.shared, err
}

// Resource returns the active Core resource. It never creates a new
// resource on demand.
func (l *Core[R, I]) Resource() (R, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.resourceLocked()
}

func (l *Core[R, I]) resourceLocked() (R, error) {
	l.checkShared()

	switch l.state {
	case stateStarted:
		return l.resource, nil
	case stateRecovering:
		var zero R
		return zero, &agent.Error{Code: agent.ErrorUnavailable, Reason: "core_recovering", Message: "core reconnecting, operation not sent"}
	case stateFailed, stateStopped:
		var zero R
		return zero, coreStoppedError()
	default:
		var zero R
		return zero, coreNotStartedError()
	}
}

// SessionClosed removes a Session identity. Repeated calls are harmless.
func (l *Core[R, I]) SessionClosed(identity I) {
	l.mu.Lock()
	delete(l.sessions, identity)
	l.mu.Unlock()
}

// Stop is terminal once admitted. It rejects while an Open is in flight or any
// Session remains registered, releases at most once, and reports whether the
// terminal result was reused.
func (l *Core[R, I]) Stop(ctx context.Context) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	switch l.state {
	case stateStopped:
		l.mu.Unlock()
		<-l.done
		l.mu.Lock()
		return true, l.stopErr
	case stateNew:
		l.state = stateStopped
		close(l.done)
		return false, nil
	}
	if l.opening != 0 || len(l.sessions) != 0 {
		return false, coreHasOpenSessionsError()
	}

	if l.recovery == nil {
		l.checkShared()
	}
	failed := l.state == stateFailed
	l.state = stateStopped
	if l.cancel != nil {
		l.cancel()
		recovered := l.recovered
		l.mu.Unlock()
		<-recovered
		l.mu.Lock()
	}
	if l.release != nil {
		l.stopErr = l.release(ctx, l.resource)
	}
	if !failed {
		l.cause = l.stopErr
		close(l.done)
	}
	var zero R
	l.resource = zero
	l.shared = nil
	return false, l.stopErr
}

func coreStoppedError() error {
	return &agent.Error{
		Code:    agent.ErrorClosed,
		Reason:  agent.ErrorReasonCoreStopped,
		Message: "core has been stopped",
	}
}

func coreNotStartedError() error {
	return &agent.Error{
		Code:    agent.ErrorFailedPrecondition,
		Reason:  agent.ErrorReasonCoreNotStarted,
		Message: "core must be started before opening a session",
	}
}

func coreHasOpenSessionsError() error {
	return &agent.Error{
		Code:    agent.ErrorFailedPrecondition,
		Reason:  agent.ErrorReasonCoreHasOpenSessions,
		Message: "core cannot stop while sessions are open",
	}
}
