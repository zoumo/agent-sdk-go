package agentclaude

import (
	"context"
	"errors"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/modelcatalog"
	"github.com/zoumo/agent-sdk-go/client/claude"
)

var _ agent.ModelLister = (*Core)(nil)

// ListModels discovers Claude's native picker choices without opening a Session.
func (p *Core) ListModels(ctx context.Context, options agent.ListModelsOptions) (agent.ModelCatalog, error) {
	return modelcatalog.List(ctx, &p.models, p.leases, options, p.listNativeModels)
}

func (p *Core) listNativeModels(ctx context.Context, _ struct{}) (agent.ModelCatalog, error) {
	launch := p.config.Launch
	models, err := claude.ListModels(ctx, claude.Options{
		CLIPath: launch.Executable, Args: launch.Args, WorkDir: launch.Dir, Env: launch.Env,
		InitializeTimeout: p.config.InitializeTimeout,
	})
	if err != nil {
		if ctx.Err() != nil {
			return agent.ModelCatalog{}, ctx.Err()
		}
		if errors.Is(err, claude.ErrUnsupported) {
			return agent.ModelCatalog{}, modelcatalog.Unsupported(err)
		}
		return agent.ModelCatalog{}, modelcatalog.Unavailable(err)
	}
	catalog := agent.ModelCatalog{Models: make([]agent.Model, 0, len(models))}
	for _, entry := range models {
		model := agent.Model{
			ID: entry.Value, Name: entry.DisplayName, Description: entry.Description,
			IsDefault: entry.Value == "default",
		}
		if entry.SupportsEffort {
			for _, effort := range entry.SupportedEffortLevels {
				model.ReasoningEfforts = append(model.ReasoningEfforts, agent.ReasoningEffort{ID: effort})
			}
		}
		catalog.Models = append(catalog.Models, model)
	}
	return catalog, nil
}
