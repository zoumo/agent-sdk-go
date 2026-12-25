package agentopencode

import (
	"context"
	"errors"
	"net/http"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/modelcatalog"
	"github.com/zoumo/agent-sdk-go/client/opencode"
)

var _ agent.ModelLister = (*Core)(nil)

func (core *Core) ListModels(ctx context.Context, opts agent.ListModelsOptions) (agent.ModelCatalog, error) {
	return modelcatalog.List(ctx, &core.models, core.leases, opts, probeModels)
}

func probeModels(ctx context.Context, conn *connection) (agent.ModelCatalog, error) {
	native, err := conn.client.ListModels(ctx)
	if err != nil {
		if modelRouteMissing(err) {
			return agent.ModelCatalog{}, modelcatalog.Unsupported(err)
		}
		return agent.ModelCatalog{}, modelProbeError(ctx, err)
	}
	models := make([]agent.Model, 0, len(native))
	if len(native) == 0 {
		return agent.ModelCatalog{Models: models}, nil
	}
	defaultModel, err := conn.client.DefaultModel(ctx)
	if err != nil && !modelRouteMissing(err) {
		return agent.ModelCatalog{}, modelProbeError(ctx, err)
	}
	for _, item := range native {
		model := agent.Model{
			ID:        item.ProviderID + "/" + item.ID,
			Name:      item.Name,
			IsDefault: defaultModel != nil && defaultModel.ProviderID == item.ProviderID && defaultModel.ID == item.ID,
		}
		for _, variant := range item.Variants {
			model.ReasoningEfforts = append(model.ReasoningEfforts, agent.ReasoningEffort{ID: variant.ID})
			if variant.ID == item.Experimental.DefaultVariant {
				model.DefaultReasoningEffort = variant.ID
			}
		}
		models = append(models, model)
	}
	return agent.ModelCatalog{Models: models}, nil
}

func modelRouteMissing(err error) bool {
	failure, ok := errors.AsType[*opencode.HTTPError](err)
	return ok && (failure.StatusCode == http.StatusNotFound || failure.StatusCode == http.StatusMethodNotAllowed ||
		failure.StatusCode == http.StatusNotImplemented)
}

func modelProbeError(ctx context.Context, err error) error {
	if cause := ctx.Err(); cause != nil {
		return cause
	}
	return modelcatalog.Unavailable(err)
}
