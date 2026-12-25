package modelcatalog_test

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/corelease"
	"github.com/zoumo/agent-sdk-go/agent/internal/modelcatalog"
)

func TestListCancelsAbandonedProbeAndWaitsForCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var cache modelcatalog.Cache
		lease := corelease.New[struct{}, string](agent.Capabilities{}, nil, func(context.Context, struct{}) error {
			cache.Clear()
			return nil
		})
		ctx := t.Context()
		_, _, err := lease.Start(ctx)
		require.NoError(t, err)

		cleanup := make(chan struct{})
		probeCanceled := make(chan struct{})
		callerCanceled := make(chan error, 1)
		caller, cancel := context.WithCancel(ctx)
		defer cancel()
		go func() {
			_, err := modelcatalog.List(caller, &cache, lease, agent.ListModelsOptions{}, func(ctx context.Context, _ struct{}) (agent.ModelCatalog, error) {
				<-ctx.Done()
				close(probeCanceled)
				<-cleanup
				return agent.ModelCatalog{Models: []agent.Model{{ID: "abandoned"}}}, nil
			})
			callerCanceled <- err
		}()
		synctest.Wait()
		cancel()
		require.ErrorIs(t, <-callerCanceled, context.Canceled)
		<-probeCanceled
		_, err = lease.Stop(ctx)
		require.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(err))

		type outcome struct {
			catalog agent.ModelCatalog
			err     error
		}
		retry := make(chan outcome, 1)
		go func() {
			catalog, err := modelcatalog.List(ctx, &cache, lease, agent.ListModelsOptions{}, func(context.Context, struct{}) (agent.ModelCatalog, error) {
				return agent.ModelCatalog{Models: []agent.Model{{ID: "retried"}}}, nil
			})
			retry <- outcome{catalog, err}
		}()
		synctest.Wait()
		assert.Empty(t, retry)
		close(cleanup)
		result := <-retry
		require.NoError(t, result.err)
		assert.Equal(t, []agent.Model{{ID: "retried"}}, result.catalog.Models)
		_, err = lease.Stop(ctx)
		require.NoError(t, err)
	})
}
