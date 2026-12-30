package modelcatalog

import (
	"context"
	"slices"
	"sync"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/corelease"
)

// Cache owns one Core's successful model snapshot and any shared probe.
// Its zero value is ready to use. Call Clear on admitted Core release.
type Cache struct {
	mu       sync.Mutex
	snapshot agent.ModelCatalog
	current  *flight
}

type flight struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	catalog agent.ModelCatalog
	err     error
}

// List checks the Core lifecycle even on hits. The shared probe has its own
// lease so the native resource remains owned until its cleanup is complete.
func List[Resource any, Identity comparable](
	ctx context.Context,
	cache *Cache,
	lease *corelease.Core[Resource, Identity],
	options agent.ListModelsOptions,
	probe func(context.Context, Resource) (agent.ModelCatalog, error),
) (agent.ModelCatalog, error) {
	if err := ctx.Err(); err != nil {
		return agent.ModelCatalog{}, err
	}
	var catalog agent.ModelCatalog
	err := lease.Use(ctx, func(ctx context.Context, _ Resource) error {
		var err error
		catalog, err = cache.list(ctx, options.Refresh, func(ctx context.Context) (agent.ModelCatalog, error) {
			var result agent.ModelCatalog
			err := lease.Use(ctx, func(ctx context.Context, resource Resource) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				var err error
				result, err = probe(ctx, resource)
				return err
			})
			return result, err
		})
		return err
	})
	return catalog, err
}

func (cache *Cache) list(
	ctx context.Context, refresh bool, probe func(context.Context) (agent.ModelCatalog, error),
) (agent.ModelCatalog, error) {
	for {
		cache.mu.Lock()
		if err := ctx.Err(); err != nil {
			cache.mu.Unlock()
			return agent.ModelCatalog{}, err
		}
		if !refresh && cache.snapshot.Models != nil {
			result := cache.snapshot
			cache.mu.Unlock()
			return clone(result), nil
		}
		current := cache.current
		if current == nil {
			probeCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
			current = &flight{done: make(chan struct{}), cancel: cancel, waiters: 1}
			cache.current = current
			cache.mu.Unlock()
			go cache.run(probeCtx, current, probe)
			return cache.wait(ctx, current)
		}
		if current.waiters > 0 {
			current.waiters++
			cache.mu.Unlock()
			return cache.wait(ctx, current)
		}
		cache.mu.Unlock()
		select {
		case <-current.done:
		case <-ctx.Done():
			return agent.ModelCatalog{}, ctx.Err()
		}
	}
}

func (cache *Cache) wait(ctx context.Context, current *flight) (agent.ModelCatalog, error) {
	select {
	case <-current.done:
	case <-ctx.Done():
	}
	if err := ctx.Err(); err != nil {
		cache.mu.Lock()
		current.waiters--
		if current.waiters == 0 {
			current.cancel()
		}
		cache.mu.Unlock()
		return agent.ModelCatalog{}, err
	}
	if current.err != nil {
		return agent.ModelCatalog{}, current.err
	}
	return clone(current.catalog), nil
}

func (cache *Cache) run(
	ctx context.Context, current *flight, probe func(context.Context) (agent.ModelCatalog, error),
) {
	result, err := probe(ctx)
	current.cancel()
	if err == nil {
		for _, model := range result.Models {
			if invalid := (agent.SessionConfig{Model: model.ID}).Validate(); invalid != nil {
				err = Unavailable(invalid)
				break
			}
		}
	}

	cache.mu.Lock()
	defer cache.mu.Unlock()
	if current.waiters > 0 && err == nil {
		current.catalog = clone(result)
		cache.snapshot = current.catalog
	}
	current.err = err
	cache.current = nil
	close(current.done)
}

// Clear drops the snapshot after Stop has excluded further callers.
func (cache *Cache) Clear() {
	cache.mu.Lock()
	cache.snapshot = agent.ModelCatalog{}
	cache.mu.Unlock()
}

func clone(catalog agent.ModelCatalog) agent.ModelCatalog {
	models := make([]agent.Model, len(catalog.Models))
	copy(models, catalog.Models)
	for index := range models {
		models[index].ReasoningEfforts = slices.Clone(models[index].ReasoningEfforts)
	}
	return agent.ModelCatalog{Models: models}
}

func Unsupported(cause error) error {
	return &agent.Error{
		Code: agent.ErrorUnsupported, Reason: agent.ErrorReasonListModelsUnsupported,
		Message: "native runtime does not support listing models", Cause: cause,
	}
}

func Unavailable(cause error) error {
	return &agent.Error{
		Code: agent.ErrorUnavailable, Reason: agent.ErrorReasonListModelsUnavailable,
		Message: "native model listing could not be obtained", Cause: cause,
	}
}
