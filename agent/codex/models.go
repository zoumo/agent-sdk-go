package agentcodex

import (
	"context"
	"errors"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/modelcatalog"
	"github.com/zoumo/agent-sdk-go/client/codex"
)

var _ agent.ModelLister = (*Core)(nil)

// ListModels enumerates the existing app-server connection's visible models.
func (p *Core) ListModels(ctx context.Context, options agent.ListModelsOptions) (agent.ModelCatalog, error) {
	return modelcatalog.List(ctx, &p.models, p.leases, options, listNativeModels)
}

type modelListParams struct {
	Cursor        string `json:"cursor,omitempty"`
	Limit         int    `json:"limit"`
	IncludeHidden bool   `json:"includeHidden"`
}

type modelListPage struct {
	Data       []nativeModel `json:"data"`
	NextCursor *string       `json:"nextCursor"`
}

type nativeModel struct {
	Model                     string              `json:"model"`
	DisplayName               string              `json:"displayName"`
	Description               string              `json:"description"`
	Hidden                    bool                `json:"hidden"`
	IsDefault                 bool                `json:"isDefault"`
	DefaultReasoningEffort    string              `json:"defaultReasoningEffort"`
	SupportedReasoningEfforts []nativeModelEffort `json:"supportedReasoningEfforts"`
}

type nativeModelEffort struct {
	ReasoningEffort string `json:"reasoningEffort"`
	Description     string `json:"description"`
}

func listNativeModels(ctx context.Context, client *codex.Client) (agent.ModelCatalog, error) {
	const maxPages = 20
	params := modelListParams{Limit: 100}
	cursors := make(map[string]struct{})
	modelIDs := make(map[string]struct{})
	var catalog agent.ModelCatalog
	for range maxPages {
		var page modelListPage
		if err := client.Call(ctx, "model/list", params, &page); err != nil {
			return agent.ModelCatalog{}, modelListError(ctx, err, params.Cursor == "")
		}
		if page.Data == nil {
			return agent.ModelCatalog{}, modelcatalog.Unavailable(errors.New("model/list: missing model array"))
		}
		for _, entry := range page.Data {
			if entry.Hidden {
				continue
			}
			model, err := entry.toModel()
			if err != nil {
				return agent.ModelCatalog{}, modelcatalog.Unavailable(err)
			}
			if _, seen := modelIDs[model.ID]; !seen {
				modelIDs[model.ID] = struct{}{}
				catalog.Models = append(catalog.Models, model)
			}
		}
		if page.NextCursor == nil {
			return catalog, nil
		}
		cursor := *page.NextCursor
		if _, seen := cursors[cursor]; seen || strings.TrimSpace(cursor) == "" {
			return agent.ModelCatalog{}, modelcatalog.Unavailable(errors.New("model/list: invalid or repeated cursor"))
		}
		cursors[cursor] = struct{}{}
		params.Cursor = cursor
	}
	return agent.ModelCatalog{}, modelcatalog.Unavailable(errors.New("model/list: page limit exceeded"))
}

func (entry nativeModel) toModel() (agent.Model, error) {
	if strings.TrimSpace(entry.Model) == "" {
		return agent.Model{}, errors.New("model/list: missing native model ID")
	}
	model := agent.Model{
		ID: entry.Model, Name: entry.DisplayName, Description: entry.Description,
		IsDefault: entry.IsDefault, DefaultReasoningEffort: entry.DefaultReasoningEffort,
	}
	for _, effort := range entry.SupportedReasoningEfforts {
		if strings.TrimSpace(effort.ReasoningEffort) == "" {
			return agent.Model{}, errors.New("model/list: missing native reasoning effort")
		}
		model.ReasoningEfforts = append(model.ReasoningEfforts, agent.ReasoningEffort{
			ID: effort.ReasoningEffort, Description: effort.Description,
		})
	}
	return model, nil
}

func modelListError(ctx context.Context, err error, firstPage bool) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if rpc, ok := errors.AsType[*codex.RPCError](err); firstPage && ok && (rpc.Code == -32601 ||
		rpc.Code == -32600 && strings.HasPrefix(rpc.Message, "Invalid request: unknown variant `model/list`, expected ")) {
		return modelcatalog.Unsupported(err)
	}
	return modelcatalog.Unavailable(err)
}
