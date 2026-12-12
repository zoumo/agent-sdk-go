package corelease

import (
	"context"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
)

type Connection struct {
	Generation uint64
	done       <-chan struct{}
	cause      func() error
}

func (lease *Core[R, I]) NewConnection(done <-chan struct{}, cause func() error) *Connection {
	return &Connection{Generation: lease.generation.Add(1), done: done, cause: cause}
}

func (connection *Connection) Wait(ctx context.Context) error {
	return Wait(ctx, connection.done, connection.cause)
}

func Wait(ctx context.Context, done <-chan struct{}, cause func() error) error {
	select {
	case <-done:
		return cause()
	default:
	}
	select {
	case <-done:
		return cause()
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (lease *Core[R, I]) Wait(ctx context.Context) error {
	return Wait(ctx, lease.done, func() error { return lease.cause })
}

type Recovery[R any, I comparable] struct {
	Timeout        time.Duration
	Retry          func(error) bool
	CloseCandidate func(R) error
	Discard        func(I) error
}

func NewShared[R any, I comparable](
	capabilities agent.Capabilities,
	acquire func(context.Context) (R, error),
	release func(context.Context, R) error,
	observe func(R) (<-chan struct{}, func() error),
	recovery *Recovery[R, I],
) *Core[R, I] {
	lease := New[R, I](capabilities, acquire, release)
	lease.observe = observe
	lease.recovery = recovery
	return lease
}

func (lease *Core[R, I]) bindShared(done <-chan struct{}, cause func() error) {
	connection := lease.NewConnection(done, cause)
	lease.shared = connection
	go func() {
		select {
		case <-done:
		case <-lease.done:
			return
		}
		lease.mu.Lock()
		defer lease.mu.Unlock()
		if lease.shared != nil && lease.shared.Generation == connection.Generation {
			lease.checkShared()
		}
	}()
}

func (lease *Core[R, I]) checkShared() {
	if lease.state != stateStarted || lease.shared == nil {
		return
	}
	select {
	case <-lease.shared.done:
		if lease.recovery != nil {
			lease.state = stateRecovering
			ctx, cancel := context.WithTimeout(context.Background(), lease.recovery.Timeout)
			lease.cancel = cancel
			lease.recovered = make(chan struct{})
			go lease.reconnect(ctx, cancel, lease.recovered)
			return
		}
		lease.state = stateFailed
		lease.cause = lease.shared.cause()
		close(lease.done)
	default:
	}
}

func (lease *Core[R, I]) reconnect(ctx context.Context, cancel context.CancelFunc, recovered chan struct{}) {
	defer close(recovered)
	defer cancel()
	deadline, _ := ctx.Deadline()
	var lastErr error
	for delay := time.Second; ctx.Err() == nil && time.Now().Before(deadline); delay = min(2*delay, 8*time.Second) {
		resource, err := lease.acquire(ctx)
		if err == nil {
			done, cause := lease.observe(resource)
			lease.mu.Lock()
			select {
			case <-done:
				err = cause()
			default:
				if lease.state == stateRecovering && time.Now().Before(deadline) {
					lease.resource = resource
					lease.state = stateStarted
					lease.cancel = nil
					lease.bindShared(done, cause)
					lease.mu.Unlock()
					return
				}
			}
			lease.mu.Unlock()
			_ = lease.recovery.CloseCandidate(resource)
		}
		lastErr = err
		if ctx.Err() != nil || !time.Now().Before(deadline) || !lease.recovery.Retry(err) {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(delay):
		}
	}
	lease.mu.Lock()
	defer lease.mu.Unlock()
	if lease.state == stateRecovering {
		if !time.Now().Before(deadline) {
			lastErr = context.DeadlineExceeded
		}
		lease.cancel = nil
		lease.state = stateFailed
		lease.cause = &agent.Error{Code: agent.ErrorUnavailable, Reason: agent.ErrorReasonCoreTerminated, Message: "shared connection recovery failed", Cause: lastErr}
		close(lease.done)
	}
}

func (lease *Core[R, I]) AwaitResource(ctx context.Context) (R, uint64, error) {
	for {
		lease.mu.Lock()
		resource, err := lease.resourceLocked()
		if lease.state != stateRecovering {
			if lease.cause != nil {
				err = lease.cause
			}
			var generation uint64
			if lease.shared != nil {
				generation = lease.shared.Generation
			}
			lease.mu.Unlock()
			return resource, generation, err
		}
		recovered := lease.recovered
		lease.mu.Unlock()
		select {
		case <-recovered:
		case <-ctx.Done():
			var zero R
			return zero, 0, ctx.Err()
		}
	}
}
