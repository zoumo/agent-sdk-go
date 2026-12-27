package opencode

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/zoumo/agent-sdk-go/internal/confighome"
)

// PrepareIndependentConfigHome creates a private HOME for a local OpenCode
// server. It imports selected model and authentication settings without
// changing the process environment. The caller owns cleanup with os.RemoveAll.
func PrepareIndependentConfigHome() (string, error) {
	return confighome.Prepare("opencode-config-", func(home string) error {
		cfg, err := readModelConfig()
		if err != nil {
			return err
		}
		if cfg.Model != nil || len(cfg.Providers) != 0 {
			data, err := json.MarshalIndent(cfg, "", "  ")
			if err != nil {
				return err
			}
			data = []byte(strings.NewReplacer("{env:", `\u007benv:`, "{file:", `\u007bfile:`).Replace(string(data)))
			if err := confighome.WriteFile(filepath.Join(home, ".config", "opencode"), "opencode.json", append(data, '\n')); err != nil {
				return err
			}
		}
		return importLegacyKeys(home, cfg.Providers)
	})
}

type homeConfig struct {
	Model     json.RawMessage         `json:"model,omitempty"`
	Providers map[string]homeProvider `json:"providers,omitempty"`
}

type homeProvider struct {
	Name        string               `json:"name,omitempty"`
	Package     *string              `json:"package,omitempty"`
	Settings    *homeSettings        `json:"settings,omitempty"`
	Headers     map[string]string    `json:"headers,omitempty"`
	Models      map[string]homeModel `json:"models,omitempty"`
	Env         []string             `json:"env,omitempty"`
	Identity    *string              `json:"identity,omitempty"`
	Canonical   *string              `json:"canonical,omitempty"`
	unsafeRoute bool
}

type homeSettings struct {
	BaseURL     *string         `json:"baseURL,omitempty"`
	APIKey      json.RawMessage `json:"apiKey,omitempty"`
	unsupported bool
}

func (settings *homeSettings) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := jsonv2.Unmarshal(data, &fields); err != nil {
		return err
	}
	for key, raw := range fields {
		switch key {
		case "baseURL":
			if err := json.Unmarshal(raw, &settings.BaseURL); err != nil {
				return err
			}
			if settings.BaseURL == nil {
				settings.unsupported = true
			}
		case "apiKey":
			settings.APIKey = raw
		default:
			settings.unsupported = true
		}
	}
	return nil
}

type homeModel struct {
	Name         string          `json:"name,omitempty"`
	ModelID      string          `json:"modelID,omitempty"`
	Capabilities json.RawMessage `json:"capabilities,omitempty"`
	Limit        json.RawMessage `json:"limit,omitempty"`
	Disabled     *bool           `json:"disabled,omitempty"`
	Package      json.RawMessage `json:"package,omitempty"`
	Settings     json.RawMessage `json:"settings,omitempty"`
	Variants     json.RawMessage `json:"variants,omitempty"`
	Headers      json.RawMessage `json:"headers,omitempty"`
}

func readModelConfig() (homeConfig, error) {
	cfg := homeConfig{Providers: make(map[string]homeProvider)}
	root, err := openHomeSource("OPENCODE_CONFIG_DIR", "XDG_CONFIG_HOME", ".config")
	if err != nil {
		return homeConfig{}, err
	}
	if root != nil {
		defer root.Close()
		for _, name := range []string{"opencode.json", "opencode.jsonc"} {
			if err := cfg.read(root, name); err != nil {
				return homeConfig{}, err
			}
		}
	}
	if file := os.Getenv("OPENCODE_CONFIG"); file != "" {
		if !filepath.IsAbs(file) {
			return homeConfig{}, errors.New("OPENCODE_CONFIG must be absolute")
		}
		dir, name := filepath.Split(filepath.Clean(file))
		explicit, err := confighome.OpenSource(dir)
		if err != nil {
			return homeConfig{}, err
		}
		if explicit != nil {
			defer explicit.Close()
			if err := cfg.read(explicit, name); err != nil {
				return homeConfig{}, err
			}
		}
	}
	if content := os.Getenv("OPENCODE_CONFIG_CONTENT"); content != "" {
		if err := cfg.overlay([]byte(content), "OPENCODE_CONFIG_CONTENT"); err != nil {
			return homeConfig{}, err
		}
	}
	for id, provider := range cfg.Providers {
		if provider.unsafeRoute || ((provider.Settings == nil || provider.Settings.BaseURL == nil) &&
			(provider.Package != nil || !knownLegacyProvider(id))) {
			provider.clearAuth()
		} else if provider.Settings == nil || provider.Settings.APIKey == nil {
			for _, name := range provider.Env {
				secret := os.Getenv(name)
				if secret == "" {
					continue
				}
				encoded, err := json.Marshal(secret)
				if err != nil {
					return homeConfig{}, err
				}
				if provider.Settings == nil {
					provider.Settings = &homeSettings{}
				}
				provider.Settings.APIKey = encoded
				break
			}
		}
		provider.Env, provider.Identity, provider.Canonical = nil, nil, nil
		cfg.Providers[id] = provider
	}
	return cfg, nil
}

func (cfg *homeConfig) read(root *os.Root, name string) error {
	data, err := confighome.ReadOptional(root, name)
	if err != nil || data == nil {
		return err
	}
	return cfg.overlay(data, name)
}

func (cfg *homeConfig) overlay(data []byte, source string) error {
	var layer homeConfig
	if err := jsonv2.Unmarshal(stripJSONC(data), &layer); err != nil {
		return fmt.Errorf("invalid OpenCode model configuration in %s", source)
	}
	if layer.Model != nil {
		cfg.Model = layer.Model
	}
	for id, next := range layer.Providers {
		current := cfg.Providers[id]
		if err := current.overlay(next); err != nil {
			return fmt.Errorf("invalid OpenCode provider configuration in %s: %w", source, err)
		}
		cfg.Providers[id] = current
	}
	return nil
}

func (current *homeProvider) overlay(next homeProvider) error {
	if (next.Settings != nil && next.Settings.APIKey != nil) || next.Env != nil || next.Headers != nil {
		current.clearAuth()
	}
	if next.Name != "" {
		current.Name = next.Name
	}
	if next.Identity != nil || next.Canonical != nil {
		current.unsafeRoute = true
	}
	if next.Package != nil {
		if !safeProviderPackage(*next.Package) {
			current.unsafeRoute = true
			current.Package = nil
		} else {
			if current.Package == nil || *current.Package != *next.Package {
				current.clearAuth()
			}
			current.Package = next.Package
		}
	}
	if next.Settings != nil {
		current.unsafeRoute = current.unsafeRoute || next.Settings.unsupported
		if current.Settings == nil {
			current.Settings = &homeSettings{}
		}
		if next.Settings.BaseURL != nil {
			endpoint := expandConfigEnv(*next.Settings.BaseURL)
			parsed, err := url.Parse(endpoint)
			if err != nil || parsed.Hostname() == "" || parsed.User != nil || parsed.Fragment != "" ||
				strings.ContainsAny(endpoint, "{}") ||
				(parsed.Scheme != "http" && parsed.Scheme != "https") {
				return errors.New("baseURL must be an absolute HTTP(S) URL without user information or fragments")
			}
			if current.Settings.BaseURL == nil || *current.Settings.BaseURL != endpoint {
				current.clearAuth()
			}
			current.Settings.BaseURL = &endpoint
		}
		if next.Settings.APIKey != nil {
			var key string
			if err := json.Unmarshal(next.Settings.APIKey, &key); err != nil {
				if string(next.Settings.APIKey) != "false" {
					return errors.New("apiKey must be a string, false, or null")
				}
				current.Settings.APIKey = next.Settings.APIKey
			} else {
				encoded, err := json.Marshal(expandConfigEnv(key))
				if err != nil {
					return err
				}
				current.Settings.APIKey = encoded
			}
		}
	}
	if next.Env != nil {
		current.Env = next.Env
	}
	if len(next.Headers) > 0 {
		if current.Headers == nil {
			current.Headers = make(map[string]string)
		}
		for name, value := range next.Headers {
			value = expandConfigEnv(value)
			if strings.EqualFold(name, "Host") || strings.EqualFold(name, "Proxy-Authorization") {
				current.unsafeRoute = true
				continue
			}
			name = strings.ToLower(name)
			if _, duplicate := current.Headers[name]; duplicate {
				return errors.New("duplicate provider header")
			}
			current.Headers[name] = value
		}
	}
	for id, model := range next.Models {
		if model.Package != nil || model.Settings != nil || model.Variants != nil || model.Headers != nil {
			current.unsafeRoute = true
			model.Package, model.Settings, model.Variants, model.Headers = nil, nil, nil, nil
		}
		next.Models[id] = model
	}
	if len(next.Models) > 0 && current.Models == nil {
		current.Models = make(map[string]homeModel)
	}
	maps.Copy(current.Models, next.Models)
	return nil
}

func (current *homeProvider) clearAuth() {
	if current.Settings != nil {
		current.Settings.APIKey = nil
	}
	current.Env, current.Headers = nil, nil
}

var configEnvRef = regexp.MustCompile(`\{env:([a-zA-Z_][a-zA-Z_0-9]*)\}`)

func expandConfigEnv(value string) string {
	return configEnvRef.ReplaceAllStringFunc(value, func(ref string) string {
		return os.Getenv(ref[len("{env:") : len(ref)-1])
	})
}

func safeProviderPackage(name string) bool {
	switch name {
	case "@ai-sdk/openai", "@ai-sdk/openai-compatible", "@ai-sdk/anthropic", "@ai-sdk/google",
		"@opencode/ai/providers/openai", "@opencode/ai/providers/openai-compatible", "@opencode/ai/providers/anthropic",
		"@opencode/ai/providers/anthropic-compatible", "@opencode/ai/providers/google":
		return true
	}
	return false
}

type legacyKey struct {
	Type string `json:"type"`
	Key  string `json:"key"`
}

func knownLegacyProvider(id string) bool {
	switch id {
	case "anthropic", "google", "openai", "openrouter":
		return true
	}
	return false
}

func importLegacyKeys(home string, providers map[string]homeProvider) error {
	if os.Getenv("OPENCODE_DB") != "" {
		return nil
	}
	root, err := openHomeSource("", "XDG_DATA_HOME", ".local/share")
	if err != nil || root == nil {
		return err
	}
	defer root.Close()
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(2)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if len(entries) != 1 || entries[0].Name() != "auth.json" {
		return nil
	}
	data, err := confighome.ReadOptional(root, "auth.json")
	if err != nil || data == nil {
		return err
	}
	var source map[string]json.RawMessage
	if err := jsonv2.Unmarshal(data, &source); err != nil {
		return errors.New("invalid OpenCode legacy auth.json")
	}
	selected := make(map[string]legacyKey)
	for id, entry := range source {
		if !knownLegacyProvider(id) {
			continue
		}
		provider := providers[id]
		if provider.unsafeRoute || provider.Package != nil || len(provider.Headers) != 0 ||
			(provider.Settings != nil && (provider.Settings.BaseURL != nil || provider.Settings.APIKey != nil)) {
			continue
		}
		var key legacyKey
		if jsonv2.Unmarshal(entry, &key) == nil && key.Type == "api" && key.Key != "" {
			selected[id] = key
		}
	}
	if len(selected) == 0 {
		return nil
	}
	return confighome.WriteJSON(filepath.Join(home, ".local", "share", "opencode"), "auth.json", selected)
}

func openHomeSource(override, xdg, fallback string) (*os.Root, error) {
	if override != "" && os.Getenv(override) != "" {
		dir, err := confighome.Source(override, "")
		if err != nil {
			return nil, err
		}
		return confighome.OpenSource(dir)
	}
	source := xdg
	if os.Getenv(xdg) == "" {
		source = ""
	}
	dir, err := confighome.Source(source, "")
	if err != nil {
		return nil, err
	}
	names := []string{"opencode"}
	if source == "" {
		names = append(strings.Split(fallback, "/"), names...)
	}
	root, err := confighome.OpenSource(dir)
	for _, name := range names {
		if root == nil || err != nil {
			break
		}
		parent := root
		root, err = openHomeChild(parent, name)
		_ = parent.Close()
	}
	return root, err
}

func openHomeChild(parent *os.Root, name string) (*os.Root, error) {
	info, err := parent.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("OpenCode source %s must be an unlinked directory", name)
	}
	root, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		_ = root.Close()
		return nil, fmt.Errorf("OpenCode source %s changed while opening", name)
	}
	return root, nil
}
