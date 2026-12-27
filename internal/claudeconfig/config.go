package claudeconfig

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"

	"github.com/zoumo/agent-sdk-go/internal/confighome"
)

const (
	ConfigEnv        = "CLAUDE_CONFIG_DIR"
	CredentialsFile  = ".credentials.json"
	CustomHeadersEnv = "ANTHROPIC_CUSTOM_HEADERS"
	baseURL          = "ANTHROPIC_BASE_URL"
)

var credentialNames = []string{
	"ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY", CustomHeadersEnv, "CLAUDE_CODE_OAUTH_TOKEN",
}

var environmentNames = func() []string {
	names := append(slices.Clone(credentialNames), baseURL, "SSL_CERT_FILE", "SSL_CERT_DIR",
		"ANTHROPIC_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL",
		"ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_HAIKU_MODEL",
		"ANTHROPIC_DEFAULT_FABLE_MODEL", "ANTHROPIC_SMALL_FAST_MODEL",
		"CLAUDE_CODE_SUBAGENT_MODEL", "CLAUDE_CODE_AUTO_MODE_MODEL",
		"CLAUDE_CODE_EFFORT_LEVEL", "CLAUDE_CODE_MAX_CONTEXT_TOKENS",
		"CLAUDE_CODE_AUTO_COMPACT_WINDOW", "CLAUDE_CODE_MAX_OUTPUT_TOKENS",
		"CLAUDE_CODE_MODEL_CAPABILITIES", "CLAUDE_CODE_AUTO_MODE_SERVER",
		"CLAUDE_CODE_DISABLE_EXPLORE_INHERIT_CAP", "ENABLE_TOOL_SEARCH",
	)
	for _, tier := range []string{"OPUS", "SONNET", "HAIKU", "FABLE"} {
		for _, suffix := range []string{"_NAME", "_DESCRIPTION", "_SUPPORTED_CAPABILITIES"} {
			names = append(names, "ANTHROPIC_DEFAULT_"+tier+"_MODEL"+suffix)
		}
	}
	return names
}()

func EnvironmentNames() []string { return slices.Clone(environmentNames) }

func IsEnvironmentName(name string) bool { return slices.Contains(environmentNames, name) }

func Source() (string, error) { return confighome.Source(ConfigEnv, ".claude") }

type Policy uint8

const (
	DiskOnly Policy = iota
	ParentFirst
	SettingsFirst
)

type Targets struct {
	Config  string
	Private string
}

func ProcessDefaults(config string) map[string]string {
	return map[string]string{
		ConfigEnv:                               config,
		"CLAUDE_CODE_EMIT_SESSION_STATE_EVENTS": "1",
		"DISABLE_AUTOUPDATER":                   "1",
	}
}

func Prepare(policy Policy) (string, map[string]string, error) {
	var env map[string]string
	dir, err := confighome.Prepare("claude-config-", func(dir string) error {
		source, err := Source()
		if err != nil {
			return err
		}
		var parent map[string]string
		if policy != DiskOnly {
			parent = confighome.Select(environmentNames, os.LookupEnv)
		}
		env, err = Import(source, Targets{Config: dir, Private: dir}, parent, policy)
		return err
	})
	return dir, env, err
}

func Import(source string, targets Targets, parent map[string]string, policy Policy) (map[string]string, error) {
	parent = confighome.Select(environmentNames, func(name string) (string, bool) {
		value, ok := parent[name]
		return value, ok
	})
	root, err := confighome.OpenSource(source)
	if err != nil {
		return nil, err
	}
	if root == nil {
		return resolveEnvironment(parent, nil, policy), nil
	}
	defer root.Close()

	raw, err := confighome.ReadOptional(root, "settings.json")
	if err != nil {
		return nil, err
	}
	var settings map[string]json.RawMessage
	if raw != nil {
		if err := json.Unmarshal(raw, &settings); err != nil || settings == nil {
			return nil, errors.New("invalid Claude settings: expected a JSON object")
		}
	}
	var settingsEnv map[string]json.RawMessage
	if rawEnv := settings["env"]; rawEnv != nil {
		if err := json.Unmarshal(rawEnv, &settingsEnv); err != nil {
			return nil, errors.New("invalid Claude settings env: expected a JSON object")
		}
	}
	fromSettings := confighome.Select(environmentNames, func(name string) (string, bool) {
		var value *string
		if json.Unmarshal(settingsEnv[name], &value) != nil || value == nil {
			return "", false
		}
		return *value, true
	})
	for _, values := range []map[string]string{parent, fromSettings} {
		for _, value := range values {
			if strings.ContainsRune(value, 0) {
				return nil, errors.New("invalid value in Claude environment")
			}
		}
	}
	env := resolveEnvironment(parent, fromSettings, policy)
	keepCredentials := policy == DiskOnly || env[baseURL] == fromSettings[baseURL]
	var credentials []byte
	if keepCredentials {
		credentials, err = confighome.ReadOptional(root, CredentialsFile)
		if err != nil {
			return nil, err
		}
	}
	if raw != nil {
		filtered := make(map[string]json.RawMessage)
		for _, key := range []string{"model", "effortLevel", "modelSettings", "ultracode", "autoCompactWindow"} {
			if value, ok := settings[key]; ok {
				filtered[key] = value
			}
		}
		if policy == DiskOnly && len(fromSettings) != 0 {
			filtered["env"], err = json.Marshal(fromSettings)
			if err != nil {
				return nil, err
			}
		}
		if err := confighome.WriteJSON(targets.Config, "settings.json", filtered); err != nil {
			return nil, err
		}
	}
	if credentials != nil {
		if err := confighome.WriteFile(targets.Private, CredentialsFile, credentials); err != nil {
			return nil, err
		}
	}
	return env, nil
}

func resolveEnvironment(parent, settings map[string]string, policy Policy) map[string]string {
	if policy == DiskOnly {
		return nil
	}
	low, high := parent, settings
	if policy == ParentFirst {
		low, high = settings, parent
	}
	selected := high[baseURL]
	if selected == "" {
		selected = low[baseURL]
	}
	env := make(map[string]string)
	for index, source := range []map[string]string{low, high} {
		for name, value := range source {
			if name != baseURL && !slices.Contains(credentialNames, name) {
				env[name] = value
			}
		}
		if source[baseURL] != selected || (index == 0 && policy == SettingsFirst && settings[baseURL] != "") {
			continue
		}
		for _, name := range credentialNames {
			if value, ok := source[name]; ok {
				env[name] = value
			}
		}
	}
	if selected != "" {
		env[baseURL] = selected
	}
	return env
}
