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
// Returned IDs are model IDs when Config.Provider is set, or Pi provider/model
// references checked against the available catalog otherwise.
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
	providers := make(map[string]string)
	selectors := make(map[string]string)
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
			providerKey := strings.ToLower(strings.TrimSpace(native.Provider))
			selectorKey := strings.ToLower(strings.TrimSpace(selector))
			if existing, ok := providers[providerKey]; ok && existing != native.Provider {
				return agent.ModelCatalog{}, modelcatalog.Unavailable(errors.New("get_available_models: ambiguous model provider"))
			}
			if _, ok := selectors[selectorKey]; ok {
				return agent.ModelCatalog{}, modelcatalog.Unavailable(errors.New("get_available_models: ambiguous model selector"))
			}
			providers[providerKey] = native.Provider
			selectors[selectorKey] = providerKey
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
	for selector, provider := range selectors {
		for index := range len(selector) - 1 {
			if selector[index] != '/' {
				continue
			}
			prefix := strings.TrimSpace(selector[:index])
			if _, known := providers[prefix]; known && len(prefix) > len(provider) {
				return agent.ModelCatalog{}, modelcatalog.Unavailable(errors.New("get_available_models: model selector has a longer provider prefix"))
			}
		}
	}
	return agent.ModelCatalog{Models: models}, nil
}
