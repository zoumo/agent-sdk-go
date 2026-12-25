package opencode

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
)

type ModelInfo struct {
	ID         string `json:"id"`
	ProviderID string `json:"providerID"`
	Name       string `json:"name"`
	Variants   []struct {
		ID string `json:"id"`
	} `json:"variants"`
	Experimental struct {
		DefaultVariant string `json:"defaultVariant"`
	} `json:"experimental"`
}

func (client *Client) ListModels(ctx context.Context) ([]ModelInfo, error) {
	var response struct {
		Location LocationPublicRef `json:"location"`
		Data     []struct {
			ModelInfo
			Enabled *bool  `json:"enabled"`
			Type    string `json:"type"`
		} `json:"data"`
	}
	err := client.call(ctx, &response, func(ctx context.Context) (*http.Response, error) {
		return client.api.ModelList(ctx, nil)
	})
	if err != nil {
		return nil, err
	}
	if response.Location.Directory == "" || response.Data == nil {
		return nil, ErrProtocol
	}
	models := make([]ModelInfo, 0, len(response.Data))
	for _, model := range response.Data {
		if model.Enabled == nil || !validModelIdentity(model.ProviderID, model.ID) {
			return nil, ErrProtocol
		}
		if !*model.Enabled || (model.Type != "" && model.Type != "chat") {
			continue
		}
		for _, variant := range model.Variants {
			if strings.TrimSpace(variant.ID) == "" {
				return nil, ErrProtocol
			}
		}
		models = append(models, model.ModelInfo)
	}
	return models, nil
}

func (client *Client) DefaultModel(ctx context.Context) (*ModelRef, error) {
	var response struct {
		Location LocationPublicRef `json:"location"`
		Data     json.RawMessage   `json:"data"`
	}
	err := client.call(ctx, &response, func(ctx context.Context) (*http.Response, error) {
		return client.api.ModelDefault(ctx, nil)
	})
	if err != nil {
		return nil, err
	}
	var model *ModelRef
	if response.Location.Directory == "" || json.Unmarshal(response.Data, &model) != nil ||
		(model != nil && !validModelIdentity(model.ProviderID, model.ID)) {
		return nil, ErrProtocol
	}
	return model, nil
}

func validModelIdentity(providerID, modelID string) bool {
	return strings.TrimSpace(providerID) != "" && !strings.ContainsAny(providerID, "/#") &&
		strings.TrimSpace(modelID) != "" && !strings.Contains(modelID, "#")
}
