package codexconfig

import (
	"errors"
	"slices"
	"strings"

	"github.com/zoumo/agent-sdk-go/internal/confighome"
)

const openAIBaseURL = "OPENAI_BASE_URL"

var defaultKeys = []string{"OPENAI_API_KEY", "CODEX_API_KEY"}

func credentialNames(provider map[string]any) []any {
	var names []any
	if name, ok := provider["env_key"]; ok {
		names = append(names, name)
	}
	for _, name := range fields(provider["env_http_headers"]) {
		names = append(names, name)
	}
	return names
}

func selectEnvironment(config map[string]any, lookup func(string) (string, bool)) (map[string]string, bool, error) {
	provider, active := activeProvider(config)
	if headers, ok := active["env_http_headers"]; ok && fields(headers) == nil {
		return nil, false, errors.New("invalid Codex env_http_headers")
	}
	var names []string
	for _, ref := range credentialNames(active) {
		name, ok := ref.(string)
		if !ok || name == "" || strings.ContainsAny(name, "=\x00") {
			return nil, false, errors.New("invalid Codex credential environment name")
		}
		if !AllowedEnvironmentName(name) || strings.EqualFold(name, openAIBaseURL) ||
			strings.EqualFold(name, "SSL_CERT_FILE") || strings.EqualFold(name, "SSL_CERT_DIR") {
			return nil, false, errors.New("codex recording isolation: reserved credential environment")
		}
		names = append(names, name)
	}
	if lookup == nil {
		return nil, true, nil
	}
	names = append(names, "SSL_CERT_FILE", "SSL_CERT_DIR")
	parentEndpoint, _ := lookup(openAIBaseURL)
	sourceEndpoint, _ := config["openai_base_url"].(string)
	keepAuth := true
	env := make(map[string]string)
	if provider == "" || provider == "openai" {
		switch {
		case sourceEndpoint == "":
			if parentEndpoint != "" {
				env[openAIBaseURL] = parentEndpoint
				keepAuth = false
			}
			names = append(names, defaultKeys...)
		case parentEndpoint == "" || endpointMatches(sourceEndpoint, parentEndpoint):
			names = append(names, defaultKeys...)
		}
	} else if endpoint, _ := active["base_url"].(string); parentEndpoint != "" && !endpointMatches(endpoint, parentEndpoint) {
		names = slices.DeleteFunc(names, func(name string) bool {
			return slices.Contains(defaultKeys, name)
		})
	}
	for _, name := range names {
		if value, found := lookup(name); found {
			env[name] = value
		}
	}
	return env, keepAuth, nil
}

func AllowedEnvironmentName(name string) bool {
	if name == "" || strings.ContainsAny(name, "=\x00") {
		return false
	}
	upper := strings.ToUpper(name)
	if upper == "CODEX_API_KEY" {
		return name == upper
	}
	if confighome.IsProxy(name) || confighome.IsProxy(upper) {
		return false
	}
	switch upper {
	case "HOME", "USERPROFILE", "HOMEDRIVE", "HOMEPATH", "APPDATA", "LOCALAPPDATA", "PROGRAMDATA",
		"PATH", "PATHEXT", "PWD", "OLDPWD", "TMP", "TEMP", "TMPDIR",
		"SHELL", "COMSPEC", "SYSTEMROOT", "SYSTEMDRIVE", "WINDIR",
		"ENV", "BASH_ENV", "BASHOPTS", "SHELLOPTS", "ZDOTDIR", "FPATH", "CDPATH", "IFS", "PS4", "PROMPT_COMMAND",
		"LANG", "LANGUAGE", "LOCPATH", "GCONV_PATH", "TERMINFO", "TERMINFO_DIRS":
		return false
	}
	for _, prefix := range []string{"CODEX_", "CLAUDE_", "XDG_", "AGENT_SDK_", "AGENT_REPLAY_", "LD_", "DYLD_", "LC_", "NODE_", "NPM_", "PYTHON", "RUBY", "GEM_", "PERL", "GIT_"} {
		if strings.HasPrefix(upper, prefix) {
			return false
		}
	}
	return true
}

func endpointMatches(left, right string) bool {
	return strings.TrimRight(left, "/") == strings.TrimRight(right, "/")
}
