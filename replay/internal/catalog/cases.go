package catalog

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
)

type Case struct {
	ID       string
	Tier     string
	Bindings map[string]Binding
}

type Binding struct {
	Mode   string `json:"mode"`
	Reason string `json:"reason"`
}

// Cases reads the shared tiers and the effective provider bindings. Each
// provider must explicitly declare a binding even when it inherits execution.
func Cases(source fs.FS, providers []string) ([]Case, error) {
	var index struct {
		Stories []string `json:"stories"`
	}
	if err := readCatalogJSON(source, "index.json", &index); err != nil {
		return nil, err
	}
	if len(index.Stories) == 0 {
		return nil, errors.New("case catalog has no stories")
	}
	cases := []Case{}
	execution := map[string]Binding{}
	for _, storyID := range index.Stories {
		var story struct {
			ID    string `json:"id"`
			Cases []struct {
				ID        string  `json:"id"`
				Tier      string  `json:"tier"`
				Execution Binding `json:"execution"`
			} `json:"cases"`
		}
		if err := readCatalogJSON(source, storyID+".json", &story); err != nil {
			return nil, err
		}
		if story.ID != storyID || len(story.Cases) == 0 {
			return nil, fmt.Errorf("case catalog has invalid story %q", storyID)
		}
		for _, definition := range story.Cases {
			id := definition.ID
			if _, seen := execution[id]; seen || !strings.HasPrefix(id, "SDK-CASE-") {
				return nil, fmt.Errorf("case catalog has invalid or duplicate case %q", id)
			}
			if definition.Tier != "admission" && definition.Tier != "capability" {
				return nil, fmt.Errorf("case catalog %s has unknown tier %q", id, definition.Tier)
			}
			execution[id] = definition.Execution
			cases = append(cases, Case{ID: id, Tier: definition.Tier, Bindings: make(map[string]Binding, len(providers))})
		}
	}
	slices.SortFunc(cases, func(a, b Case) int { return strings.Compare(a.ID, b.ID) })
	for _, provider := range providers {
		var bindings struct {
			Provider string `json:"provider"`
			Cases    map[string]*struct {
				Execution *Binding `json:"execution"`
			} `json:"cases"`
		}
		if err := readCatalogJSON(source, "bindings/"+provider+".json", &bindings); err != nil {
			return nil, err
		}
		if bindings.Provider != provider {
			return nil, fmt.Errorf("case catalog expected provider %q, found %q", provider, bindings.Provider)
		}
		for id := range bindings.Cases {
			if _, ok := execution[id]; !ok {
				return nil, fmt.Errorf("case catalog %s/%s binds an unknown case", provider, id)
			}
		}
		for _, c := range cases {
			override := bindings.Cases[c.ID]
			if override == nil {
				return nil, fmt.Errorf("case catalog %s/%s has no provider binding", provider, c.ID)
			}
			binding := execution[c.ID]
			if override.Execution != nil {
				binding = *override.Execution
			}
			switch binding.Mode {
			case "live-selected-path", "planned", "unsupported":
			default:
				return nil, fmt.Errorf("case catalog %s/%s has unknown binding mode %q", provider, c.ID, binding.Mode)
			}
			c.Bindings[provider] = binding
		}
	}
	return cases, nil
}

func readCatalogJSON(source fs.FS, path string, target any) error {
	raw, err := fs.ReadFile(source, path)
	if err == nil {
		err = json.Unmarshal(raw, target)
	}
	if err != nil {
		return fmt.Errorf("case catalog %s: %w", path, err)
	}
	return nil
}
