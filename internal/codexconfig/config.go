package codexconfig

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/pelletier/go-toml/v2"

	"github.com/zoumo/agent-sdk-go/internal/confighome"
)

const (
	ConfigEnv      = "CODEX_HOME"
	ConfigFile     = "config.toml"
	AuthFile       = "auth.json"
	catalogFile    = "model-catalog.json"
	inlineAuthFile = "inline-auth.private.json"
)

type Targets struct {
	Config, Published, Private string
}

type inlineAuth struct {
	Provider string         `json:"provider"`
	Fields   map[string]any `json:"fields"`
}

func Source() (string, error) { return confighome.Source(ConfigEnv, ".codex") }

func ProcessDefaults(config string) map[string]string { return map[string]string{ConfigEnv: config} }

func Prepare(lookup func(string) (string, bool)) (string, map[string]string, error) {
	var env map[string]string
	home, err := confighome.Prepare("codex-config-", func(home string) error {
		source, err := Source()
		if err != nil {
			return err
		}
		env, err = Import(source, Targets{Config: home, Published: home, Private: home}, lookup)
		return err
	})
	return home, env, err
}

func Import(source string, targets Targets, lookup func(string) (string, bool)) (map[string]string, error) {
	root, err := confighome.OpenSource(source)
	if err != nil {
		return nil, err
	}
	var raw, auth, catalog []byte
	if root != nil {
		defer root.Close()
		raw, err = confighome.ReadOptional(root, ConfigFile)
		if err != nil {
			return nil, err
		}
	}
	config, err := decode(raw)
	if err != nil {
		return nil, err
	}
	filtered := filter(config)
	env, keepAuth, err := selectEnvironment(filtered, lookup)
	if err != nil {
		return nil, err
	}
	if root != nil && keepAuth {
		auth, err = confighome.ReadOptional(root, AuthFile)
		if err != nil {
			return nil, err
		}
	}
	if value, present := filtered["model_catalog_json"]; present {
		reference, ok := value.(string)
		if !ok {
			return nil, errors.New("invalid Codex model catalog path")
		}
		if reference != "" {
			catalog, err = readCatalog(root, source, reference)
			if err != nil {
				return nil, fmt.Errorf("codex model catalog: %w", err)
			}
			filtered["model_catalog_json"] = filepath.Join(targets.Published, catalogFile)
		}
	}
	if err := os.MkdirAll(targets.Config, 0o700); err != nil {
		return nil, err
	}
	if raw != nil || auth != nil {
		filtered["cli_auth_credentials_store"] = "file"
		if targets.Private != targets.Config && hasInlineAuth(filtered) {
			provider, config := activeProvider(filtered)
			private := inlineAuth{Provider: provider, Fields: pick(config, "experimental_bearer_token", "http_headers")}
			if err := confighome.WriteJSON(targets.Private, inlineAuthFile, private); err != nil {
				return nil, err
			}
			stripInlineAuth(filtered)
		}
		if err := writeConfig(targets.Config, filtered); err != nil {
			return nil, err
		}
	}
	if catalog != nil {
		if err := confighome.WriteFile(targets.Config, catalogFile, catalog); err != nil {
			return nil, err
		}
	}
	if auth != nil {
		if err := confighome.WriteFile(targets.Private, AuthFile, auth); err != nil {
			return nil, err
		}
	}
	return env, nil
}

func readCatalog(root *os.Root, source, reference string) ([]byte, error) {
	if filepath.IsAbs(reference) {
		if relative, err := filepath.Rel(source, reference); err == nil && filepath.IsLocal(relative) {
			reference = relative
		}
	}
	if filepath.IsAbs(reference) {
		dir, err := confighome.OpenSource(filepath.Dir(reference))
		if err != nil {
			return nil, err
		}
		if dir == nil {
			return nil, os.ErrNotExist
		}
		defer dir.Close()
		root, reference = dir, filepath.Base(reference)
	} else if !filepath.IsLocal(reference) {
		return nil, errors.New("relative path leaves CODEX_HOME")
	}
	catalog, err := confighome.ReadOptional(root, reference)
	if err != nil {
		return nil, err
	}
	if catalog == nil {
		return nil, os.ErrNotExist
	}
	var document struct {
		Models []json.RawMessage `json:"models"`
	}
	if json.Unmarshal(catalog, &document) != nil || document.Models == nil {
		return nil, errors.New("expected a JSON model catalog with a models array")
	}
	return catalog, nil
}

func decode(data []byte) (map[string]any, error) {
	config := make(map[string]any)
	if data != nil && toml.Unmarshal(data, &config) != nil {
		return nil, errors.New("invalid Codex config.toml")
	}
	return config, nil
}

func writeConfig(dir string, config map[string]any) error {
	data, err := toml.Marshal(config)
	if err != nil {
		return errors.New("could not encode Codex config.toml")
	}
	return confighome.WriteFile(dir, ConfigFile, data)
}

func fields(value any) map[string]any {
	result, _ := value.(map[string]any)
	return result
}

func activeProvider(config map[string]any) (string, map[string]any) {
	provider, _ := config["model_provider"].(string)
	return provider, fields(fields(config["model_providers"])[provider])
}

func pick(source map[string]any, names ...string) map[string]any {
	result := make(map[string]any)
	for _, name := range names {
		if value, ok := source[name]; ok {
			result[name] = value
		}
	}
	return result
}

func filter(source map[string]any) map[string]any {
	selected := pick(source, "model", "model_provider", "model_reasoning_effort", "openai_base_url", "model_catalog_json")
	for _, section := range []struct {
		name string
		keys []string
	}{
		{"agents", []string{"default_subagent_model", "default_subagent_reasoning_effort"}},
		{"memories", []string{"extract_model", "consolidation_model"}},
		{"desktop", []string{"enabled-reasoning-efforts"}},
	} {
		if models := pick(fields(source[section.name]), section.keys...); len(models) > 0 {
			selected[section.name] = models
		}
	}
	if provider, config := activeProvider(source); provider != "" && config != nil {
		selected["model_providers"] = map[string]any{provider: pick(config,
			"name", "base_url", "env_key", "wire_api", "requires_openai_auth",
			"experimental_bearer_token", "http_headers", "env_http_headers",
			"supports_websockets", "capabilities")}
	}
	return selected
}

func hasInlineAuth(config map[string]any) bool {
	_, provider := activeProvider(config)
	return provider["experimental_bearer_token"] != nil || provider["http_headers"] != nil
}

func stripInlineAuth(config map[string]any) {
	_, provider := activeProvider(config)
	delete(provider, "experimental_bearer_token")
	delete(provider, "http_headers")
}

func RestorePrivateConfig(source, target string) error {
	var private inlineAuth
	if err := confighome.ReadPrivateJSON(source, inlineAuthFile, &private); err != nil || len(private.Fields) == 0 {
		return err
	}
	root, err := confighome.OpenSource(target)
	if err != nil {
		return err
	}
	if root == nil {
		return os.ErrNotExist
	}
	defer root.Close()
	data, err := confighome.ReadOptional(root, ConfigFile)
	if err != nil {
		return err
	}
	config, err := decode(data)
	if err != nil {
		return err
	}
	provider, active := activeProvider(config)
	if active == nil || provider != private.Provider {
		return errors.New("codex private credentials do not match the configured provider")
	}
	maps.Copy(active, pick(private.Fields, "experimental_bearer_token", "http_headers"))
	data, err = toml.Marshal(config)
	if err != nil {
		return errors.New("could not encode Codex config.toml")
	}
	return replaceConfig(target, data)
}

func CopyPrivateAuth(source, target string) error {
	var auth json.RawMessage
	if err := confighome.ReadPrivateJSON(source, AuthFile, &auth); err != nil || auth == nil {
		return err
	}
	return confighome.WriteFile(target, AuthFile, auth)
}

func ScrubInlineAuth(dir string) error {
	root, err := confighome.OpenSource(dir)
	if err != nil || root == nil {
		return err
	}
	defer root.Close()
	data, err := confighome.ReadOptional(root, ConfigFile)
	if err != nil || data == nil {
		return err
	}
	config, err := decode(data)
	if err != nil {
		return errors.Join(err, root.Remove(ConfigFile))
	}
	if !hasInlineAuth(config) {
		return nil
	}
	stripInlineAuth(config)
	redacted, err := toml.Marshal(config)
	if err != nil {
		return errors.Join(errors.New("could not redact Codex config.toml"), root.Remove(ConfigFile))
	}
	return replaceConfig(dir, redacted)
}

func replaceConfig(dir string, data []byte) error {
	root, err := confighome.OpenSource(dir)
	if err != nil {
		return err
	}
	if root != nil {
		defer root.Close()
		if err := root.Remove(ConfigFile); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return confighome.WriteFile(dir, ConfigFile, data)
}

// Credentials describes the active provider's authentication values and named headers.
type Credentials struct {
	Values            []string
	Headers           map[string][]string
	HeaderEnvironment []string
}

func CredentialValues(data []byte, env map[string]string) (Credentials, error) {
	config, err := decode(data)
	if err != nil {
		return Credentials{}, err
	}
	_, provider := activeProvider(config)
	values := inlineValues(provider)
	key, _ := provider["env_key"].(string)
	if value := env[key]; key != "" && value != "" {
		values.Values = append(values.Values, value)
	}
	for header, reference := range fields(provider["env_http_headers"]) {
		name, _ := reference.(string)
		if value := env[name]; name != "" && value != "" {
			values.Headers[header] = append(values.Headers[header], value)
			if name != key && !slices.Contains(defaultKeys, name) {
				values.HeaderEnvironment = append(values.HeaderEnvironment, name)
			}
		}
	}
	return values, nil
}

func PrivateCredentialValues(dir string) (Credentials, error) {
	var private inlineAuth
	if err := confighome.ReadPrivateJSON(dir, inlineAuthFile, &private); err != nil {
		return Credentials{}, err
	}
	return inlineValues(private.Fields), nil
}

func inlineValues(provider map[string]any) Credentials {
	values := Credentials{Headers: make(map[string][]string)}
	if token, ok := provider["experimental_bearer_token"].(string); ok && token != "" {
		values.Values = append(values.Values, token)
	}
	for name, item := range fields(provider["http_headers"]) {
		if value, ok := item.(string); ok && value != "" {
			values.Headers[name] = append(values.Headers[name], value)
		}
	}
	return values
}
