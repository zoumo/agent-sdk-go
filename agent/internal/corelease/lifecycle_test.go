package corelease_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/corelease"
)

func startLease(test *testing.T, failure error) (*corelease.Core[struct{}, int], *atomic.Int32) {
	test.Helper()
	var releases atomic.Int32
	lease := corelease.NewShared[struct{}, int](agent.Capabilities{}, nil, func(context.Context, struct{}) error {
		releases.Add(1)
		return failure
	}, nil, nil)
	_, _, err := lease.Start(test.Context())
	require.NoError(test, err)
	return lease, &releases
}

func requireBusy[R any](test *testing.T, lease *corelease.Core[R, int], releases *atomic.Int32) {
	test.Helper()
	result := make(chan error, 1)
	go func() { result <- stopError(lease.Stop(test.Context())) }()
	err := receiveWithin(test, result, "Stop before callback or session completion")
	test.Logf("busy Stop=%v releases=%d", err, releases.Load())
	requireLifecycleError(test, err, agent.ErrorFailedPrecondition, agent.ErrorReasonCoreHasOpenSessions)
	assert.Zero(test, releases.Load())
}

func TestCoreLeasePending(test *testing.T) {
	for _, operation := range []string{"TwoOpens", "Open", "Use"} {
		test.Run(operation, func(test *testing.T) {
			ctx, cancel := context.WithTimeout(test.Context(), 10*time.Second)
			defer cancel()
			lease, releases := startLease(test, nil)
			pending := func(name string) func() {
				failure := errors.New(name + " failed")
				entered, finish := make(chan struct{}), make(chan struct{})
				result := make(chan error, 1)
				block := func(ctx context.Context, _ struct{}) error {
					close(entered)
					select {
					case <-finish:
						return failure
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				go func() {
					if operation == "Use" {
						result <- lease.Use(ctx, block)
						return
					}
					_, openErr := lease.Open(ctx, func(ctx context.Context, resource struct{}) (int, error) {
						return 0, block(ctx, resource)
					})
					result <- openErr
				}()
				receiveWithin(test, entered, name+" entry")
				return func() {
					close(finish)
					require.ErrorIs(test, receiveWithin(test, result, name+" completion"), failure)
				}
			}
			finish := pending("A")
			if operation == "TwoOpens" {
				finishSecond := pending("B")
				finish()
				finish = finishSecond
			}
			requireBusy(test, lease, releases)
			finish()
			require.NoError(test, stopError(lease.Stop(ctx)))
			assert.EqualValues(test, 1, releases.Load())
		})
	}
}

func TestCoreLeaseRegistered(test *testing.T) {
	ctx := test.Context()
	lease, releases := startLease(test, nil)
	identity, err := lease.Open(ctx, func(context.Context, struct{}) (int, error) { return 1, nil })
	require.NoError(test, err)
	require.Equal(test, 1, identity)
	requireBusy(test, lease, releases)
	lease.SessionClosed(identity)
	require.NoError(test, stopError(lease.Stop(ctx)))
	assert.EqualValues(test, 1, releases.Load())
}

func TestCoreLeaseReleaseOnce(test *testing.T) {
	for _, scenario := range []struct {
		name    string
		failure error
	}{
		{"Success", nil},
		{"Failure", errors.New("release failed")},
	} {
		test.Run(scenario.name, func(test *testing.T) {
			ctx := test.Context()
			lease, releases := startLease(test, scenario.failure)
			reused, err := lease.Stop(ctx)
			require.ErrorIs(test, err, scenario.failure)
			require.False(test, reused)
			require.EqualValues(test, 1, releases.Load())
			reused, err = lease.Stop(ctx)
			test.Logf("repeated Stop reused=%t releases=%d", reused, releases.Load())
			assert.True(test, reused)
			assert.ErrorIs(test, err, scenario.failure)
			assert.EqualValues(test, 1, releases.Load())
		})
	}
}

func TestCoreLeaseRecovery(test *testing.T) {
	for _, scenario := range []string{"DuringReconnect", "AfterReconnect", "LateCandidate"} {
		test.Run(scenario, func(test *testing.T) {
			ctx, cancel := context.WithTimeout(test.Context(), 10*time.Second)
			defer cancel()
			original, candidate := make(chan struct{}), make(chan struct{})
			dialing, finish := make(chan struct{}), make(chan struct{})
			discarding := make(chan int, 1)
			stale := errors.New("discarded stale session")
			var calls, releases, rejected atomic.Int32
			lease := corelease.NewShared(agent.Capabilities{},
				func(request context.Context) (chan struct{}, error) {
					if calls.Add(1) == 1 {
						return original, nil
					}
					close(dialing)
					if scenario == "AfterReconnect" {
						return candidate, nil
					}
					select {
					case <-request.Done():
						if scenario == "LateCandidate" && errors.Is(request.Err(), context.Canceled) {
							return candidate, nil
						}
						return nil, request.Err()
					case <-ctx.Done():
						return nil, ctx.Err()
					}
				},
				func(context.Context, chan struct{}) error {
					releases.Add(1)
					return nil
				},
				func(resource chan struct{}) (<-chan struct{}, func() error) {
					return resource, func() error { return stale }
				},
				&corelease.Recovery[chan struct{}, int]{
					Timeout: 15 * time.Second,
					Retry:   func(error) bool { return false },
					CloseCandidate: func(resource chan struct{}) error {
						if resource == candidate {
							rejected.Add(1)
						}
						return nil
					},
					Discard: func(identity int) error {
						select {
						case discarding <- identity:
						case <-ctx.Done():
							return ctx.Err()
						}
						select {
						case <-finish:
							return stale
						case <-ctx.Done():
							return ctx.Err()
						}
					},
				})
			_, _, err := lease.Start(ctx)
			require.NoError(test, err)
			if scenario == "LateCandidate" {
				close(original)
				receiveWithin(test, dialing, "reconnect entry")
				require.NoError(test, stopError(lease.Stop(ctx)))
				_, resourceErr := lease.Resource()
				_, _, startErr := lease.Start(ctx)
				opened := false
				_, openErr := lease.Open(ctx, func(context.Context, chan struct{}) (int, error) {
					opened = true
					return 1, nil
				})
				test.Logf("after Stop Resource=%v rejected=%d opened=%t", resourceErr, rejected.Load(), opened)
				assert.False(test, opened)
				assert.EqualValues(test, 1, rejected.Load())
				requireLifecycleError(test, resourceErr, agent.ErrorClosed, agent.ErrorReasonCoreStopped)
				requireLifecycleError(test, startErr, agent.ErrorClosed, agent.ErrorReasonCoreStopped)
				requireLifecycleError(test, openErr, agent.ErrorClosed, agent.ErrorReasonCoreStopped)
			} else {
				result := make(chan error, 1)
				go func() {
					_, openErr := lease.Open(ctx, func(ctx context.Context, resource chan struct{}) (int, error) {
						close(resource)
						select {
						case <-dialing:
						case <-ctx.Done():
							return 0, ctx.Err()
						}
						if scenario == "AfterReconnect" {
							next, generation, err := lease.AwaitResource(ctx)
							if err != nil || generation != 2 || next != candidate {
								return 0, errors.New("missing replacement connection")
							}
						}
						return 1, nil
					})
					result <- openErr
				}()
				require.Equal(test, 1, receiveWithin(test, discarding, "Discard entry"))
				requireBusy(test, lease, &releases)
				close(finish)
				require.ErrorIs(test, receiveWithin(test, result, "discarded Open"), stale)
				require.NoError(test, stopError(lease.Stop(ctx)))
				test.Logf("after Discard Stop succeeded releases=%d", releases.Load())
			}
			assert.EqualValues(test, 1, releases.Load())
		})
	}
}
