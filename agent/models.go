package agent

import "context"

// ModelLister is an optional capability of a started Core. It discovers models
// without creating a business Session or sending a prompt.
type ModelLister interface {
	ListModels(context.Context, ListModelsOptions) (ModelCatalog, error)
}

type ListModelsOptions struct {
	// Refresh bypasses the successful snapshot. A failed refresh leaves it intact.
	Refresh bool `json:"refresh,omitempty"`
}

// ModelCatalog is a detached snapshot of the native listing. A successful empty
// listing has a non-nil, empty Models slice.
type ModelCatalog struct {
	Models []Model `json:"models"`
}

// Model describes an ID accepted by the native runtime and metadata it advertises.
type Model struct {
	ID                     string            `json:"id"`
	Name                   string            `json:"name,omitempty"`
	Description            string            `json:"description,omitempty"`
	IsDefault              bool              `json:"isDefault,omitempty"`
	ReasoningEfforts       []ReasoningEffort `json:"reasoningEfforts,omitempty"`
	DefaultReasoningEffort string            `json:"defaultReasoningEffort,omitempty"`
}

type ReasoningEffort struct {
	ID          string `json:"id"`
	Description string `json:"description,omitempty"`
}

const (
	ErrorReasonListModelsUnsupported = "list_models_unsupported"
	ErrorReasonListModelsUnavailable = "list_models_unavailable"
)
