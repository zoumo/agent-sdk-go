package corelease_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/corelease"
)

type fakeResource struct {
	id int
}

type fakeSession struct {
	id int
}

func TestCoreReconnectDiscardsLateOpen(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	stale := errors.New("stale attachment")
	var discarded *fakeSession
	lease := corelease.NewShared(agent.Capabilities{},
		func(context.Context) (chan struct{}, error) { return make(chan struct{}), nil },
		func(_ context.Context, resource chan struct{}) error {
			close(resource)
			return nil
		},
		func(resource chan struct{}) (<-chan struct{}, func() error) {
			return resource, func() error { return stale }
		},
		&corelease.Recovery[chan struct{}, *fakeSession]{
			Timeout: time.Second,
			Retry:   func(error) bool { return false },
			CloseCandidate: func(resource chan struct{}) error {
				close(resource)
				return nil
			},
			Discard: func(session *fakeSession) error {
				discarded = session
				return stale
			},
		})
	_, _, err := lease.Start(ctx)
	require.NoError(t, err)
	late := &fakeSession{id: 1}
	opened, err := lease.Open(ctx, func(ctx context.Context, original chan struct{}) (*fakeSession, error) {
		close(original)
		next, generation, err := lease.AwaitResource(ctx)
		require.NoError(t, err)
		assert.NotEqual(t, original, next)
		assert.EqualValues(t, 2, generation)
		_, err = lease.Stop(ctx)
		require.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(err))
		return late, nil
	})
	require.ErrorIs(t, err, stale)
	assert.Nil(t, opened)
	assert.Same(t, late, discarded)
	_, err = lease.Stop(ctx)
	require.NoError(t, err)
	require.NoError(t, lease.Wait(ctx))
}

func TestCoreWaitPreservesReleaseFailureAndConnectionIsolation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	failure := errors.New("release failed")
	lease := corelease.New[struct{}, string](agent.Capabilities{}, nil, func(context.Context, struct{}) error { return failure })
	probe, cancelProbe := context.WithCancel(ctx)
	cancelProbe()
	require.ErrorIs(t, lease.Wait(probe), context.Canceled)
	_, _, err := lease.Start(ctx)
	require.NoError(t, err)
	first, second := make(chan struct{}), make(chan struct{})
	previous := lease.NewConnection(first, func() error { return failure })
	current := lease.NewConnection(second, func() error { return nil })
	require.Greater(t, current.Generation, previous.Generation)
	close(first)
	require.Same(t, failure, previous.Wait(ctx))
	require.ErrorIs(t, current.Wait(probe), context.Canceled)
	close(second)
	require.NoError(t, current.Wait(ctx))
	require.ErrorIs(t, lease.Wait(probe), context.Canceled)
	_, err = lease.Stop(ctx)
	require.Same(t, failure, err)
	require.Same(t, failure, lease.Wait(ctx))
	require.Same(t, failure, lease.Wait(probe))
}

func TestStartAcquiresOnceAndReturnsCapabilityCopies(t *testing.T) {
	var acquireCalls, releaseCalls atomic.Int32
	resource := &fakeResource{id: 1}
	base := testCapabilities()
	provider := corelease.New[*fakeResource, *fakeSession](
		base,
		func(context.Context) (*fakeResource, error) {
			acquireCalls.Add(1)
			return resource, nil
		},
		func(context.Context, *fakeResource) error {
			releaseCalls.Add(1)
			return nil
		},
	)

	base.Prompt.Image = false
	base.Permissions = nil
	first, _, err := provider.Start(context.Background())
	require.NoError(t, err)
	assert.Equal(t, testCapabilities(), first)
	assert.Equal(t, int32(1), acquireCalls.Load())
	assert.True(t, first.Supports(agent.CapabilityPromptImage))
	assert.True(t, first.Supports(agent.CapabilityPermissionApprovalRequest))

	first.Prompt.Image = false
	first.Tools = nil
	second, _, err := provider.Start(context.Background())
	require.NoError(t, err)
	assert.Equal(t, testCapabilities(), second)
	assert.True(t, second.Supports(agent.CapabilityPromptImage))
	assert.True(t, second.Supports(agent.CapabilityToolElicitation))
	assert.Equal(t, int32(1), acquireCalls.Load())

	active, err := provider.Resource()
	require.NoError(t, err)
	assert.Same(t, resource, active)

	require.NoError(t, stopError(provider.Stop(context.Background())))
	assert.Equal(t, int32(1), releaseCalls.Load())
}

func TestOperationsBeforeStartAreRejected(t *testing.T) {
	provider := corelease.New[*fakeResource, *fakeSession](
		testCapabilities(),
		func(context.Context) (*fakeResource, error) {
			return &fakeResource{}, nil
		},
		func(context.Context, *fakeResource) error {
			return nil
		},
	)

	identity, err := provider.Open(
		context.Background(),
		func(context.Context, *fakeResource) (*fakeSession, error) {
			t.Fatal("Open callback must not run before Start")
			return nil, nil
		},
	)
	requireLifecycleError(
		t,
		err,
		agent.ErrorFailedPrecondition,
		agent.ErrorReasonCoreNotStarted,
	)
	assert.Nil(t, identity)
	resource, err := provider.Resource()
	requireLifecycleError(
		t,
		err,
		agent.ErrorFailedPrecondition,
		agent.ErrorReasonCoreNotStarted,
	)
	assert.Nil(t, resource)
	require.NoError(t, stopError(provider.Stop(context.Background())))
}

func TestFailedStartLeavesLifecycleRetryable(t *testing.T) {
	startFailure := errors.New("synthetic acquire failure")
	var acquireCalls atomic.Int32
	resource := &fakeResource{id: 2}
	provider := corelease.New[*fakeResource, *fakeSession](
		testCapabilities(),
		func(context.Context) (*fakeResource, error) {
			if acquireCalls.Add(1) == 1 {
				return nil, startFailure
			}
			return resource, nil
		},
		func(context.Context, *fakeResource) error {
			return nil
		},
	)

	_, _, err := provider.Start(context.Background())
	require.ErrorIs(t, err, startFailure)
	_, err = provider.Resource()
	requireLifecycleError(
		t,
		err,
		agent.ErrorFailedPrecondition,
		agent.ErrorReasonCoreNotStarted,
	)

	_, _, err = provider.Start(context.Background())
	require.NoError(t, err)
	active, err := provider.Resource()
	require.NoError(t, err)
	assert.Same(t, resource, active)
	require.NoError(t, stopError(provider.Stop(context.Background())))
	assert.Equal(t, int32(2), acquireCalls.Load())
}

func TestStopBeforeStartIsTerminalWithoutRelease(t *testing.T) {
	var releaseCalls atomic.Int32
	var openCalls atomic.Int32
	provider := corelease.New[*fakeResource, *fakeSession](
		testCapabilities(),
		func(context.Context) (*fakeResource, error) {
			t.Fatal("acquire must not run after Stop")
			return nil, nil
		},
		func(context.Context, *fakeResource) error {
			releaseCalls.Add(1)
			return nil
		},
	)

	require.NoError(t, stopError(provider.Stop(context.Background())))
	require.NoError(t, stopError(provider.Stop(context.Background())))
	assert.Equal(t, int32(0), releaseCalls.Load())

	_, _, err := provider.Start(context.Background())
	requireLifecycleError(t, err, agent.ErrorClosed, agent.ErrorReasonCoreStopped)
	identity, err := provider.Open(
		context.Background(),
		func(context.Context, *fakeResource) (*fakeSession, error) {
			openCalls.Add(1)
			return nil, nil
		},
	)
	requireLifecycleError(t, err, agent.ErrorClosed, agent.ErrorReasonCoreStopped)
	assert.Nil(t, identity)
	assert.Equal(t, int32(0), openCalls.Load())
	_, err = provider.Resource()
	requireLifecycleError(t, err, agent.ErrorClosed, agent.ErrorReasonCoreStopped)
}

func TestSuccessfulStopIsTerminalAndReleasesOnce(t *testing.T) {
	var releaseCalls atomic.Int32
	provider := corelease.New[*fakeResource, *fakeSession](
		testCapabilities(),
		func(context.Context) (*fakeResource, error) {
			return &fakeResource{}, nil
		},
		func(context.Context, *fakeResource) error {
			releaseCalls.Add(1)
			return nil
		},
	)

	_, _, err := provider.Start(context.Background())
	require.NoError(t, err)
	require.NoError(t, stopError(provider.Stop(context.Background())))
	require.NoError(t, stopError(provider.Stop(context.Background())))
	assert.Equal(t, int32(1), releaseCalls.Load())

	_, _, err = provider.Start(context.Background())
	requireLifecycleError(t, err, agent.ErrorClosed, agent.ErrorReasonCoreStopped)
	identity, err := provider.Open(
		context.Background(),
		func(context.Context, *fakeResource) (*fakeSession, error) {
			return &fakeSession{}, nil
		},
	)
	requireLifecycleError(t, err, agent.ErrorClosed, agent.ErrorReasonCoreStopped)
	assert.Nil(t, identity)
	resource, err := provider.Resource()
	requireLifecycleError(t, err, agent.ErrorClosed, agent.ErrorReasonCoreStopped)
	assert.Nil(t, resource)
}

func TestOpenRegistersSessionsUntilEachIdentityCloses(t *testing.T) {
	resource := &fakeResource{}
	var openCalls atomic.Int32
	provider := corelease.New[*fakeResource, *fakeSession](
		testCapabilities(),
		func(context.Context) (*fakeResource, error) {
			return resource, nil
		},
		func(context.Context, *fakeResource) error {
			return nil
		},
	)
	_, _, err := provider.Start(context.Background())
	require.NoError(t, err)

	first := &fakeSession{id: 1}
	second := &fakeSession{id: 2}
	for _, session := range []*fakeSession{first, second} {
		identity, err := provider.Open(
			context.Background(),
			func(_ context.Context, active *fakeResource) (*fakeSession, error) {
				openCalls.Add(1)
				assert.Same(t, resource, active)
				return session, nil
			},
		)
		require.NoError(t, err)
		assert.Same(t, session, identity)
	}
	assert.Equal(t, int32(2), openCalls.Load())

	requireLifecycleError(
		t,
		stopError(provider.Stop(context.Background())),
		agent.ErrorFailedPrecondition,
		agent.ErrorReasonCoreHasOpenSessions,
	)
	provider.SessionClosed(first)
	provider.SessionClosed(first)
	requireLifecycleError(
		t,
		stopError(provider.Stop(context.Background())),
		agent.ErrorFailedPrecondition,
		agent.ErrorReasonCoreHasOpenSessions,
	)
	provider.SessionClosed(second)
	require.NoError(t, stopError(provider.Stop(context.Background())))
}

func TestOpenFailureSettlesInFlightReservation(t *testing.T) {
	openFailure := errors.New("synthetic identity validation failure")
	provider := corelease.New[*fakeResource, *fakeSession](
		testCapabilities(),
		func(context.Context) (*fakeResource, error) {
			return &fakeResource{}, nil
		},
		func(context.Context, *fakeResource) error {
			return nil
		},
	)
	_, _, err := provider.Start(context.Background())
	require.NoError(t, err)

	identity, err := provider.Open(
		context.Background(),
		func(context.Context, *fakeResource) (*fakeSession, error) {
			return &fakeSession{id: 3}, openFailure
		},
	)
	require.ErrorIs(t, err, openFailure)
	assert.Nil(t, identity)
	require.NoError(t, stopError(provider.Stop(context.Background())))
}

func TestStopRejectsInFlightOpenWithoutRelease(t *testing.T) {
	var releaseCalls atomic.Int32
	provider := corelease.New[*fakeResource, *fakeSession](
		testCapabilities(),
		func(context.Context) (*fakeResource, error) {
			return &fakeResource{}, nil
		},
		func(context.Context, *fakeResource) error {
			releaseCalls.Add(1)
			return nil
		},
	)
	_, _, err := provider.Start(context.Background())
	require.NoError(t, err)

	openEntered := make(chan struct{})
	releaseOpen := make(chan struct{})
	var releaseOnce sync.Once
	finishOpen := func() {
		releaseOnce.Do(func() {
			close(releaseOpen)
		})
	}
	defer finishOpen()
	opened := &fakeSession{}
	openResult := make(chan error, 1)
	go func() {
		_, openErr := provider.Open(
			context.Background(),
			func(context.Context, *fakeResource) (*fakeSession, error) {
				close(openEntered)
				<-releaseOpen
				return opened, nil
			},
		)
		openResult <- openErr
	}()
	receiveWithin(t, openEntered, "Open callback entry")

	stopResult := make(chan error, 1)
	go func() {
		stopResult <- stopError(provider.Stop(context.Background()))
	}()
	stopErr := receiveWithin(t, stopResult, "Stop rejection during Open")
	requireLifecycleError(
		t,
		stopErr,
		agent.ErrorFailedPrecondition,
		agent.ErrorReasonCoreHasOpenSessions,
	)
	assert.Equal(t, int32(0), releaseCalls.Load())

	finishOpen()
	require.NoError(t, receiveWithin(t, openResult, "Open completion"))
	requireLifecycleError(
		t,
		stopError(provider.Stop(context.Background())),
		agent.ErrorFailedPrecondition,
		agent.ErrorReasonCoreHasOpenSessions,
	)
	provider.SessionClosed(opened)
	require.NoError(t, stopError(provider.Stop(context.Background())))
	assert.Equal(t, int32(1), releaseCalls.Load())
}

func TestStopAdmissionBlocksLaterOperationsUntilReleaseReturns(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	releaseFailure := errors.New("synthetic release failure")
	releaseEntered := make(chan struct{})
	releaseReturned := make(chan struct{})
	var releaseEntryOnce, releaseReturnOnce sync.Once
	finishRelease := func() {
		releaseReturnOnce.Do(func() {
			close(releaseReturned)
		})
	}
	defer finishRelease()

	var releaseCalls atomic.Int32
	provider := corelease.New[*fakeResource, *fakeSession](
		testCapabilities(),
		func(context.Context) (*fakeResource, error) {
			return &fakeResource{}, nil
		},
		func(context.Context, *fakeResource) error {
			releaseCalls.Add(1)
			releaseEntryOnce.Do(func() {
				close(releaseEntered)
			})
			<-releaseReturned
			return releaseFailure
		},
	)
	_, _, err := provider.Start(ctx)
	require.NoError(t, err)

	stopResult := make(chan error, 1)
	go func() {
		stopResult <- stopError(provider.Stop(ctx))
	}()
	receiveWithin(t, releaseEntered, "release callback entry")
	assert.Equal(t, int32(1), releaseCalls.Load())

	type startResult struct {
		capabilities agent.Capabilities
		err          error
	}
	startEntered := make(chan struct{})
	starts := make(chan startResult, 1)
	go func() {
		close(startEntered)
		capabilities, _, startErr := provider.Start(ctx)
		starts <- startResult{capabilities: capabilities, err: startErr}
	}()
	receiveWithin(t, startEntered, "later Start entry")

	openEntered := make(chan struct{})
	var openCallbacks atomic.Int32
	opens := make(chan error, 1)
	go func() {
		close(openEntered)
		_, openErr := provider.Open(
			ctx,
			func(context.Context, *fakeResource) (*fakeSession, error) {
				openCallbacks.Add(1)
				return &fakeSession{}, nil
			},
		)
		opens <- openErr
	}()
	receiveWithin(t, openEntered, "later Open entry")

	repeatedStopEntered := make(chan struct{})
	repeatedStops := make(chan error, 1)
	go func() {
		close(repeatedStopEntered)
		repeatedStops <- stopError(provider.Stop(ctx))
	}()
	receiveWithin(t, repeatedStopEntered, "repeated Stop entry")

	select {
	case result := <-starts:
		require.FailNowf(t, "Start crossed an admitted Stop", "result: %+v", result)
	case openErr := <-opens:
		require.FailNowf(t, "Open crossed an admitted Stop", "error: %v", openErr)
	case repeatedStopErr := <-repeatedStops:
		require.FailNowf(t, "repeated Stop returned early", "error: %v", repeatedStopErr)
	case <-time.After(50 * time.Millisecond):
	}

	finishRelease()

	firstStopErr := receiveWithin(t, stopResult, "admitted Stop completion")
	require.ErrorIs(t, firstStopErr, releaseFailure)
	start := receiveWithin(t, starts, "later Start result")
	assert.Equal(t, agent.Capabilities{}, start.capabilities)
	requireLifecycleError(
		t,
		start.err,
		agent.ErrorClosed,
		agent.ErrorReasonCoreStopped,
	)
	requireLifecycleError(
		t,
		receiveWithin(t, opens, "later Open result"),
		agent.ErrorClosed,
		agent.ErrorReasonCoreStopped,
	)
	assert.Zero(t, openCallbacks.Load())

	repeatedStopErr := receiveWithin(t, repeatedStops, "repeated Stop result")
	require.ErrorIs(t, repeatedStopErr, releaseFailure)
	require.Same(t, firstStopErr, repeatedStopErr)
	require.Same(t, firstStopErr, stopError(provider.Stop(ctx)))
	assert.Equal(t, int32(1), releaseCalls.Load())

	_, _, err = provider.Start(ctx)
	requireLifecycleError(t, err, agent.ErrorClosed, agent.ErrorReasonCoreStopped)
	identity, err := provider.Open(
		ctx,
		func(context.Context, *fakeResource) (*fakeSession, error) {
			openCallbacks.Add(1)
			return &fakeSession{}, nil
		},
	)
	requireLifecycleError(t, err, agent.ErrorClosed, agent.ErrorReasonCoreStopped)
	assert.Nil(t, identity)
	assert.Zero(t, openCallbacks.Load())
}

func TestConcurrentStartAcquiresOnce(t *testing.T) {
	var acquireCalls atomic.Int32
	acquireEntered := make(chan struct{})
	releaseAcquire := make(chan struct{})
	var enteredOnce sync.Once
	provider := corelease.New[*fakeResource, *fakeSession](
		testCapabilities(),
		func(context.Context) (*fakeResource, error) {
			acquireCalls.Add(1)
			enteredOnce.Do(func() {
				close(acquireEntered)
			})
			<-releaseAcquire
			return &fakeResource{}, nil
		},
		func(context.Context, *fakeResource) error {
			return nil
		},
	)

	type startResult struct {
		capabilities agent.Capabilities
		err          error
	}
	const callers = 8
	results := make(chan startResult, callers)
	for range callers {
		go func() {
			capabilities, _, err := provider.Start(context.Background())
			results <- startResult{capabilities: capabilities, err: err}
		}()
	}
	receiveWithin(t, acquireEntered, "acquisition entry")
	close(releaseAcquire)

	for range callers {
		result := receiveWithin(t, results, "concurrent Start result")
		require.NoError(t, result.err)
		assert.Equal(t, testCapabilities(), result.capabilities)
	}
	assert.Equal(t, int32(1), acquireCalls.Load())
	require.NoError(t, stopError(provider.Stop(context.Background())))
}

func TestReleaseFailureIsTerminalAndCached(t *testing.T) {
	releaseFailure := errors.New("synthetic release failure")
	var releaseCalls atomic.Int32
	provider := corelease.New[*fakeResource, *fakeSession](
		testCapabilities(),
		func(context.Context) (*fakeResource, error) {
			return &fakeResource{}, nil
		},
		func(context.Context, *fakeResource) error {
			releaseCalls.Add(1)
			return releaseFailure
		},
	)
	_, _, err := provider.Start(context.Background())
	require.NoError(t, err)

	first := stopError(provider.Stop(context.Background()))
	second := stopError(provider.Stop(context.Background()))
	require.ErrorIs(t, first, releaseFailure)
	assert.Same(t, first, second)
	assert.Equal(t, int32(1), releaseCalls.Load())

	_, _, err = provider.Start(context.Background())
	requireLifecycleError(t, err, agent.ErrorClosed, agent.ErrorReasonCoreStopped)
	resource, err := provider.Resource()
	requireLifecycleError(t, err, agent.ErrorClosed, agent.ErrorReasonCoreStopped)
	assert.Nil(t, resource)
}

func TestCoreSupportsNoCoreResource(t *testing.T) {
	provider := corelease.New[struct{}, *fakeSession](
		testCapabilities(),
		nil,
		nil,
	)

	capabilities, _, err := provider.Start(context.Background())
	require.NoError(t, err)
	assert.Equal(t, testCapabilities(), capabilities)
	_, err = provider.Resource()
	require.NoError(t, err)
	opened := &fakeSession{id: 4}
	identity, err := provider.Open(
		context.Background(),
		func(context.Context, struct{}) (*fakeSession, error) {
			return opened, nil
		},
	)
	require.NoError(t, err)
	assert.Same(t, opened, identity)
	requireLifecycleError(
		t,
		stopError(provider.Stop(context.Background())),
		agent.ErrorFailedPrecondition,
		agent.ErrorReasonCoreHasOpenSessions,
	)
	provider.SessionClosed(identity)
	require.NoError(t, stopError(provider.Stop(context.Background())))
}

func stopError(_ bool, err error) error { return err }

func testCapabilities() agent.Capabilities {
	return agent.Capabilities{
		Prompt: &agent.PromptCapabilities{Image: true},
		Permissions: &agent.PermissionCapabilities{
			ApprovalRequest: true,
		},
		Tools: &agent.ToolCapabilities{Elicitation: true},
	}
}

func requireLifecycleError(
	t *testing.T,
	err error,
	code agent.ErrorCode,
	reason string,
) {
	t.Helper()
	require.Error(t, err)
	var classified *agent.Error
	require.ErrorAs(t, err, &classified)
	assert.Equal(t, code, classified.Code)
	assert.Equal(t, reason, classified.Reason)
	assert.NotEmpty(t, classified.Message)
}

func receiveWithin[T any](t *testing.T, values <-chan T, operation string) T {
	t.Helper()
	select {
	case value := <-values:
		return value
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", operation)
		var zero T
		return zero
	}
}
