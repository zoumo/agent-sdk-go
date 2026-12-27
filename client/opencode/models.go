package opencode

import (
	"context"
	"encoding/json"
	"errors"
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

func (c *Client) ListModels(ctx context.Context) ([]ModelInfo, error) {
	models, _, err := c.listModels(ctx)
	return models, err
}

// ListModelsWithDefault reads the enabled chat models and their same-directory
// default. An empty list or an unsupported default endpoint needs no default.
func (c *Client) ListModelsWithDefault(ctx context.Context) ([]ModelInfo, *ModelRef, error) {
	models, directory, err := c.listModels(ctx)
	if err != nil || len(models) == 0 {
		return models, nil, err
	}
	model, err := c.defaultModel(ctx, directory)
	if err != nil {
		if failure, ok := errors.AsType[*HTTPError](err); ok &&
			(failure.StatusCode == http.StatusMethodNotAllowed || failure.StatusCode == http.StatusNotImplemented) {
			return models, nil, nil
		}
		return nil, nil, err
	}
	return models, model, nil
}

func (c *Client) listModels(ctx context.Context) ([]ModelInfo, string, error) {
	var response struct {
		Location LocationPublicRef `json:"location"`
		Data     []struct {
			ModelInfo
			Enabled *bool  `json:"enabled"`
			Type    string `json:"type"`
		} `json:"data"`
	}
	err := c.call(ctx, &response, func(ctx context.Context) (*http.Response, error) {
		return c.api.ModelList(ctx, nil)
	})
	if err != nil {
		return nil, "", err
	}
	if response.Location.Directory == "" || response.Data == nil {
		return nil, "", ErrProtocol
	}
	models := make([]ModelInfo, 0, len(response.Data))
	for _, model := range response.Data {
		if model.Enabled == nil || !validModelIdentity(model.ProviderID, model.ID) {
			return nil, "", ErrProtocol
		}
		if !*model.Enabled || (model.Type != "" && model.Type != "chat") {
			continue
		}
		for _, variant := range model.Variants {
			if strings.TrimSpace(variant.ID) == "" {
				return nil, "", ErrProtocol
			}
		}
		models = append(models, model.ModelInfo)
	}
	return models, response.Location.Directory, nil
}

func (c *Client) DefaultModel(ctx context.Context) (*ModelRef, error) {
	return c.defaultModel(ctx, "")
}

func (c *Client) defaultModel(ctx context.Context, expectedDirectory string) (*ModelRef, error) {
	var response struct {
		Location LocationPublicRef `json:"location"`
		Data     json.RawMessage   `json:"data"`
	}
	err := c.call(ctx, &response, func(ctx context.Context) (*http.Response, error) {
		return c.api.ModelDefault(ctx, nil)
	})
	if err != nil {
		return nil, err
	}
	var model *ModelRef
	if response.Location.Directory == "" || (expectedDirectory != "" && response.Location.Directory != expectedDirectory) ||
		json.Unmarshal(response.Data, &model) != nil ||
		(model != nil && !validModelIdentity(model.ProviderID, model.ID)) {
		return nil, ErrProtocol
	}
	return model, nil
}

func validModelIdentity(providerID, modelID string) bool {
	return strings.TrimSpace(providerID) != "" && !strings.ContainsAny(providerID, "/#") &&
		strings.TrimSpace(modelID) != "" && !strings.Contains(modelID, "#")
}
