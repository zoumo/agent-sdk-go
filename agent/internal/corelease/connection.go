package corelease

import (
	"context"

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

func NewShared[R any, I comparable](
	capabilities agent.Capabilities,
	acquire func(context.Context) (R, error),
	release func(context.Context, R) error,
	observe func(R) (<-chan struct{}, func() error),
) *Core[R, I] {
	lease := New[R, I](capabilities, acquire, release)
	lease.observe = observe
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
		lease.state = stateFailed
		lease.cause = lease.shared.cause()
		close(lease.done)
	default:
	}
}
