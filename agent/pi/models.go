package agentpi

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/modelcatalog"
	"github.com/zoumo/agent-sdk-go/client/pi"
)

var _ agent.ModelLister = (*Core)(nil)

// ListModels discovers Pi's configured models without opening a business Session.
// Returned IDs can be passed to OpenOptions.Config.Model as-is: a model ID
// when Config.Provider is set, or a Pi provider/model reference otherwise.
func (p *Core) ListModels(ctx context.Context, options agent.ListModelsOptions) (agent.ModelCatalog, error) {
	return modelcatalog.List(ctx, &p.models, p.leases, options, p.probeModels)
}

type nativeModel struct {
	Provider         string             `json:"provider"`
	ID               string             `json:"id"`
	Name             string             `json:"name"`
	Label            string             `json:"label"`
	Reasoning        bool               `json:"reasoning"`
	ThinkingLevelMap map[string]*string `json:"thinkingLevelMap"`
}

func (p *Core) probeModels(ctx context.Context, _ struct{}) (agent.ModelCatalog, error) {
	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	launch := p.config.Launch
	rows, err := pi.ProbeAvailableModels(probeCtx, pi.Options{
		Command: launch.Executable, Args: launch.Args, Cwd: launch.Dir, Env: launch.Env,
	})
	if err := ctx.Err(); err != nil {
		return agent.ModelCatalog{}, err
	}
	if err != nil {
		if native, ok := errors.AsType[*pi.CommandError](err); ok && native.Message == "Unknown command: get_available_models" {
			return agent.ModelCatalog{}, modelcatalog.Unsupported(err)
		}
		return agent.ModelCatalog{}, modelcatalog.Unavailable(err)
	}
	models := make([]agent.Model, 0, len(rows))
	for _, row := range rows {
		var native nativeModel
		if err := json.Unmarshal(row, &native); err != nil {
			return agent.ModelCatalog{}, modelcatalog.Unavailable(err)
		}
		if strings.TrimSpace(native.ID) == "" {
			return agent.ModelCatalog{}, modelcatalog.Unavailable(errors.New("get_available_models: missing native model ID"))
		}
		if strings.TrimSpace(native.Provider) == "" {
			return agent.ModelCatalog{}, modelcatalog.Unavailable(errors.New("get_available_models: missing native model provider"))
		}
		if p.config.Provider != "" && !strings.EqualFold(p.config.Provider, native.Provider) {
			continue
		}
		selector := native.ID
		if p.config.Provider == "" {
			selector = native.Provider + "/" + native.ID
		}
		model := agent.Model{ID: selector, Name: native.Name, Description: native.Label}
		if native.Reasoning {
			for _, level := range slices.Sorted(maps.Keys(native.ThinkingLevelMap)) {
				if level != "" && native.ThinkingLevelMap[level] != nil {
					model.ReasoningEfforts = append(model.ReasoningEfforts, agent.ReasoningEffort{ID: level})
				}
			}
		}
		models = append(models, model)
	}
	return agent.ModelCatalog{Models: models}, nil
}
