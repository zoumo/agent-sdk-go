package native

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/corpus"
)

func TestCopyNativeConfigKeepsCodexMagpieRoutingAndCatalog(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source", ".codex")
	require.NoError(t, os.MkdirAll(source, 0o700))
	catalog := []byte(`{"models":[{"slug":"synthetic/model"}]}`)
	require.NoError(t, os.WriteFile(filepath.Join(source, "magpie-desktop-models.json"), catalog, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(source, "auth.json"), []byte(`{"syntheticToken":true}`), 0o600))
	config := `model = "synthetic/model"
model_provider = "magpie"
model_reasoning_effort = "max"
openai_base_url = "http://127.0.0.1:3425/backend-api/codex"
model_catalog_json = "magpie-desktop-models.json"

[model_providers.magpie]
name = "magpie"
base_url = "http://127.0.0.1:3425/v1"
wire_api = "responses"
experimental_bearer_token = "magpie"
requires_openai_auth = true
http_headers = { x-openai-actor-authorization = "magpie" }
capabilities = { synthetic = true }

[agents]
default_subagent_model = "synthetic/subagent"
default_subagent_reasoning_effort = "low"
max_depth = 3

[memories]
extract_model = "synthetic/memory-extract"
consolidation_model = "synthetic/memory-consolidate"
generate_memories = true

[desktop]
enabled-reasoning-efforts = ["low", "medium", "max"]
localeOverride = "zh-CN"

[mcp_servers.private]
command = "must-not-run"

[projects.private]
trust_level = "trusted"
`
	require.NoError(t, os.WriteFile(filepath.Join(source, "config.toml"), []byte(config), 0o600))
	t.Setenv("CODEX_HOME", source)

	destination := filepath.Join(root, "session", "config")
	private := filepath.Join(root, "session", "private-config")
	env := map[string]string{}
	err := CopyNativeConfig("codex", destination, destination, private, env)
	require.NoError(t, err)

	var copied tool.Object
	data, err := os.ReadFile(filepath.Join(destination, "config.toml"))
	require.NoError(t, err)
	require.NoError(t, toml.Unmarshal(data, &copied))
	require.Equal(t, "synthetic/model", copied["model"])
	require.Equal(t, "magpie", copied["model_provider"])
	require.Equal(t, "max", copied["model_reasoning_effort"])
	require.Equal(t, "http://127.0.0.1:3425/backend-api/codex", copied["openai_base_url"])
	require.Equal(t, filepath.Join(destination, "model-catalog.json"), copied["model_catalog_json"])
	provider := tool.Obj(tool.Obj(copied["model_providers"])["magpie"])
	require.Equal(t, "magpie", provider["experimental_bearer_token"])
	require.Equal(t, "magpie", tool.Obj(provider["http_headers"])["x-openai-actor-authorization"])
	require.Equal(t, true, tool.Obj(provider["capabilities"])["synthetic"])
	require.Equal(t, "synthetic/subagent", tool.Obj(copied["agents"])["default_subagent_model"])
	require.Equal(t, "low", tool.Obj(copied["agents"])["default_subagent_reasoning_effort"])
	require.NotContains(t, tool.Obj(copied["agents"]), "max_depth")
	require.Equal(t, "synthetic/memory-extract", tool.Obj(copied["memories"])["extract_model"])
	require.Equal(t, "synthetic/memory-consolidate", tool.Obj(copied["memories"])["consolidation_model"])
	require.NotContains(t, tool.Obj(copied["memories"]), "generate_memories")
	require.Equal(t, []any{"low", "medium", "max"}, tool.Obj(copied["desktop"])["enabled-reasoning-efforts"])
	require.NotContains(t, tool.Obj(copied["desktop"]), "localeOverride")
	require.NotContains(t, copied, "mcp_servers")
	require.NotContains(t, copied, "projects")
	require.Equal(t, catalog, mustReadFile(t, filepath.Join(destination, "model-catalog.json")))
	require.FileExists(t, filepath.Join(private, "auth.json"))
	require.Equal(t, config, string(mustReadFile(t, filepath.Join(source, "config.toml"))))
}

func TestCopyNativeConfigRejectsMissingCodexCatalog(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source", ".codex")
	require.NoError(t, os.MkdirAll(source, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(source, "config.toml"), []byte(`model_catalog_json = "missing.json"`), 0o600))
	t.Setenv("CODEX_HOME", source)

	err := CopyNativeConfig("codex", filepath.Join(root, "session", "config"), filepath.Join(root, "session", "config"), filepath.Join(root, "session", "private-config"), map[string]string{})
	require.ErrorContains(t, err, "codex model catalog")
}

func TestCopyNativeConfigKeepsClaudeRoutingSettings(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source", ".claude")
	require.NoError(t, os.MkdirAll(source, 0o700))
	settings := tool.Object{
		"model":             "theta/DeepSeek-V4.1-Flash-1017[1m]",
		"effortLevel":       "medium",
		"autoCompactWindow": 240000,
		"modelSettings": tool.Object{
			"claude-opus-5-5": tool.Object{"effortLevel": "xhigh"},
		},
		"ultracode": true,
		"env": tool.Object{
			"ANTHROPIC_BASE_URL":                                  "http://127.0.0.1:3425",
			"ANTHROPIC_AUTH_TOKEN":                                "synthetic-token",
			"HTTPS_PROXY":                                         "http://configured-proxy.invalid",
			"ANTHROPIC_DEFAULT_FABLE_MODEL":                       "theta/GLM-5.3[1M][1m]",
			"ANTHROPIC_SMALL_FAST_MODEL":                          "theta/GLM-5.3[1m]",
			"CLAUDE_CODE_SUBAGENT_MODEL":                          "theta/GLM-5.3[1m]",
			"CLAUDE_CODE_AUTO_MODE_MODEL":                         "theta/GLM-5.3[1m]",
			"CLAUDE_CODE_EFFORT_LEVEL":                            "max",
			"CLAUDE_CODE_MAX_CONTEXT_TOKENS":                      "1000000",
			"CLAUDE_CODE_AUTO_COMPACT_WINDOW":                     "900000",
			"CLAUDE_CODE_MAX_OUTPUT_TOKENS":                       "32000",
			"CLAUDE_CODE_MODEL_CAPABILITIES":                      "synthetic/model=effort,max_effort",
			"CLAUDE_CODE_AUTO_MODE_SERVER":                        "0",
			"CLAUDE_CODE_DISABLE_EXPLORE_INHERIT_CAP":             "1",
			"ENABLE_TOOL_SEARCH":                                  "true",
			"ANTHROPIC_DEFAULT_OPUS_MODEL_NAME":                   "Opus via magpie",
			"ANTHROPIC_DEFAULT_OPUS_MODEL_DESCRIPTION":            "synthetic description",
			"ANTHROPIC_DEFAULT_OPUS_MODEL_SUPPORTED_CAPABILITIES": "effort,xhigh_effort",
			"HOME":                    "/personal",
			"CLAUDE_CODE_PLUGIN_PATH": "/personal/plugins",
		},
		"hooks":          tool.Object{"private": true},
		"enabledPlugins": tool.Object{"private": true},
		"modelPicker":    tool.Object{"options": []any{}},
	}
	require.NoError(t, tool.WriteJSON(filepath.Join(source, "settings.json"), settings))
	require.NoError(t, tool.WriteJSON(filepath.Join(source, ".credentials.json"), tool.Object{"syntheticToken": true}))
	t.Setenv("CLAUDE_CONFIG_DIR", source)

	destination := filepath.Join(root, "session", "config")
	private := filepath.Join(root, "session", "private-config")
	env := map[string]string{}
	err := CopyNativeConfig("claude", destination, destination, private, env)
	require.NoError(t, err)

	var copied tool.Object
	require.NoError(t, tool.ReadJSON(filepath.Join(destination, "settings.json"), &copied))
	require.Equal(t, "theta/DeepSeek-V4.1-Flash-1017[1m]", copied["model"])
	require.Equal(t, "medium", copied["effortLevel"])
	require.Equal(t, true, copied["ultracode"])
	require.InDelta(t, 240000, copied["autoCompactWindow"], 0)
	require.Equal(t, tool.Obj(settings["modelSettings"]), copied["modelSettings"])
	require.NotContains(t, copied, "env")
	require.NotContains(t, copied, "hooks")
	require.NotContains(t, copied, "enabledPlugins")
	require.NotContains(t, copied, "modelPicker")

	for key, want := range tool.Obj(settings["env"]) {
		if key == "HOME" || key == "CLAUDE_CODE_PLUGIN_PATH" {
			require.NotContains(t, env, key)
			continue
		}
		if key == "HTTPS_PROXY" {
			require.NotContains(t, env, key)
			continue
		}
		require.Equal(t, want, env[key])
	}
	require.FileExists(t, filepath.Join(private, ".credentials.json"))
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return data
}

func TestOrdinaryResumeLaunchOptions(t *testing.T) {
	for _, tc := range []struct{ provider, model, flag, effort string }{
		{"claude", "group/free-worker", "--effort", "medium"},
		{"pi", "magpie/group/free-worker", "--thinking", "max"},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			root := t.TempDir()
			cli := filepath.Join(root, tc.provider)
			require.NoError(t, os.WriteFile(cli, []byte("#!/bin/sh\necho test\n"), 0o700))
			plan := tool.Object{
				"provider": tc.provider, "caseId": "SDK-CASE-044", "driverProfile": "ordinary-resume",
				"model": tc.model, "project": root, "scenario": tool.Object{},
			}
			require.NoError(t, PrepareNative(t.Context(), &Options{CLI: cli}, plan, root))
			args := tool.Strings(plan["args"])
			for flag, value := range map[string]string{"--model": tc.model, tc.flag: tc.effort} {
				index := slices.Index(args, flag)
				require.NotEqual(t, -1, index)
				require.Less(t, index+1, len(args))
				require.Equal(t, value, args[index+1])
				require.NotContains(t, args[index+1:], flag)
			}
		})
	}
}

func TestAntigravityResumeEffortIsSealedForReplay(t *testing.T) {
	cli := filepath.Join(t.TempDir(), "agy")
	require.NoError(t, os.WriteFile(cli, []byte("#!/bin/sh\necho synthetic-agy\n"), 0o700))
	for _, tc := range []struct {
		caseID  string
		profile string
		effort  any
	}{
		{"SDK-CASE-044", "ordinary-resume", "medium"},
		{"SDK-CASE-045", "additional-system-prompt", nil},
	} {
		t.Run(tc.caseID, func(t *testing.T) {
			root := t.TempDir()
			source := []byte(`{"provider":"antigravity","caseId":"` + tc.caseID + `","scenario":{"parameters":{}}}`)
			plan := tool.Object{
				"provider": "antigravity", "caseId": tc.caseID, "driverProfile": tc.profile,
				"model": "gemini-4-neon", "project": root,
			}
			require.NoError(t, PrepareNative(t.Context(), &Options{CLI: cli}, plan, root))
			sealed, err := corpus.MaterialPlanBytes(source, plan)
			require.NoError(t, err)
			var material tool.Object
			require.NoError(t, json.Unmarshal(sealed, &material))
			require.Equal(t, tc.effort, material["reasoningEffort"])
			require.Equal(t, tool.Object{"parameters": tool.Object{}}, tool.Obj(material["scenario"]))
		})
	}
}

func TestPiAndAntigravityVersionProbesUseIsolatedHome(t *testing.T) {
	for _, provider := range []string{"pi", "antigravity"} {
		t.Run(provider, func(t *testing.T) {
			host := t.TempDir()
			t.Setenv("HOME", host)
			t.Setenv("XDG_CONFIG_HOME", host)
			t.Setenv("PI_CODING_AGENT_DIR", host)
			t.Setenv("GEMINI_API_KEY", "synthetic-host-key")
			t.Setenv("GOOGLE_GEMINI_BASE_URL", "https://probe.invalid")
			t.Setenv("OPENAI_API_KEY", "synthetic-openai-key")
			root := t.TempDir()
			for _, dir := range []string{"home", "config"} {
				require.NoError(t, os.Mkdir(filepath.Join(root, dir), 0o700))
			}
			cli := filepath.Join(root, "synthetic")
			require.NoError(t, os.WriteFile(cli, []byte(`#!/bin/sh
set -eu
test "$1" = --version
test "$HOME" -ef "$PWD/home"
test "$XDG_CONFIG_HOME" = "$HOME/.config"
test -z "${GEMINI_API_KEY+x}${OPENAI_API_KEY+x}"
if [ -n "${PI_CODING_AGENT_DIR+x}" ]; then test "$PI_CODING_AGENT_DIR" -ef "$PWD/config"; fi
printf '%s\n' isolated-version
`), 0o700))
			plan := tool.Object{"provider": provider}
			require.NoError(t, PrepareNative(t.Context(), &Options{CLI: cli}, plan, root))
			require.Equal(t, "isolated-version", plan["cliVersion"])
		})
	}
}

func TestPrepareNativeOfficialLoginVersionProbeUsesIsolatedEnvironment(t *testing.T) {
	root := t.TempDir()
	isolatedHome := filepath.Join(root, "isolated-home")
	isolatedTmp := filepath.Join(root, "isolated-tmp")
	require.NoError(t, os.MkdirAll(isolatedHome, 0o700))
	require.NoError(t, os.MkdirAll(isolatedTmp, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(isolatedHome, "isolated-marker"), nil, 0o600))

	callerHome := filepath.Join(root, "caller-home")
	require.NoError(t, os.MkdirAll(callerHome, 0o700))
	t.Setenv("HOME", callerHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(callerHome, ".config"))
	t.Setenv("TMPDIR", filepath.Join(root, "caller-tmp"))
	t.Setenv("GEMINI_API_KEY", "synthetic-test-value")
	t.Setenv("GOOGLE_GEMINI_BASE_URL", "http://fixture.invalid")

	cli := filepath.Join(root, "fixture-agy")
	require.NoError(t, os.WriteFile(cli, []byte(`#!/bin/sh
if [ -n "${GEMINI_API_KEY+x}" ] || [ -n "${GOOGLE_GEMINI_BASE_URL+x}" ] || [ -n "${XDG_CONFIG_HOME+x}" ]; then
  printf 'inherited-environment\n'
  exit 42
fi
if [ ! -f "$HOME/isolated-marker" ]; then
  printf 'caller-home\n'
  exit 43
fi
printf 'fixture-agy 1.0\n'
`), 0o700))
	plan := tool.Object{
		"provider": "antigravity", "caseId": "SDK-CASE-044", "driverProfile": "ordinary-resume",
		"model": "gemini-helium", "authMode": corpus.AntigravityAuthOfficialLogin,
		"project": root, "scenario": tool.Object{"parameters": tool.Object{}},
	}
	runtimeEnv := map[string]string{
		"PATH":   os.Getenv("PATH"),
		"HOME":   isolatedHome,
		"TMPDIR": isolatedTmp,
	}
	require.NoError(t, PrepareNative(t.Context(), &Options{CLI: cli, RuntimeEnv: runtimeEnv}, plan, root))
	require.Equal(t, "fixture-agy 1.0", plan["cliVersion"])
}

func TestPrepareNativeDoesNotPersistRecordingProxyEnvironment(t *testing.T) {
	root := t.TempDir()
	cli := filepath.Join(root, "agy")
	require.NoError(t, os.WriteFile(cli, []byte("#!/bin/sh\necho fixture-agy 1.0\n"), 0o700))
	plan := tool.Object{
		"provider": "antigravity", "caseId": "SDK-CASE-001",
		"model": "gemini-helium", "project": root,
		"scenario": tool.Object{"parameters": tool.Object{}},
	}
	runtimeEnv := map[string]string{
		"PATH":              os.Getenv("PATH"),
		"HOME":              filepath.Join(root, "home"),
		"TMPDIR":            filepath.Join(root, "tmp"),
		"HTTP_PROXY":        "http://synthetic-http.invalid",
		"https_proxy":       "http://synthetic-https.invalid",
		"ALL_PROXY":         "socks5://synthetic-all.invalid",
		"no_proxy":          ".synthetic.invalid",
		"SYNTHETIC_KEEP_ME": "kept",
	}
	require.NoError(t, PrepareNative(t.Context(), &Options{CLI: cli, RuntimeEnv: runtimeEnv}, plan, root))
	var persisted map[string]string
	require.NoError(t, tool.ReadJSON(filepath.Join(root, "native.env.private.json"), &persisted))
	for _, name := range recordingProxyEnvironmentNames {
		require.NotContains(t, persisted, name)
	}
	require.Equal(t, "kept", persisted["SYNTHETIC_KEEP_ME"])
	require.Equal(t, runtimeEnv["HOME"], persisted["HOME"])
}

func TestNativeEnvironmentAddsAmbientProxyAndIgnoresPersistedProxyAtLaunch(t *testing.T) {
	root := t.TempDir()
	plan := tool.Object{
		"provider": "antigravity",
		"root":     root,
		"home":     filepath.Join(root, "home"),
		"config":   filepath.Join(root, "config"),
	}
	t.Setenv("HTTPS_PROXY", "http://ambient-proxy.invalid")

	values, err := nativeEnvironment(Options{}, plan)
	require.NoError(t, err)
	env := map[string]string{}
	for _, value := range values {
		name, content, ok := strings.Cut(value, "=")
		require.True(t, ok)
		env[name] = content
	}
	require.Equal(t, "http://ambient-proxy.invalid", env["HTTPS_PROXY"])

	require.NoError(t, tool.WriteJSON(filepath.Join(root, "native.env.private.json"), map[string]string{
		"HTTPS_PROXY": "http://selected-proxy.invalid",
	}))
	values, err = nativeEnvironment(Options{}, plan)
	require.NoError(t, err)
	selected := ""
	for _, value := range values {
		if name, content, ok := strings.Cut(value, "="); ok && name == "HTTPS_PROXY" {
			selected = content
		}
	}
	require.Equal(t, "http://ambient-proxy.invalid", selected)
}

func TestNativeEnvironmentKeepsExplicitRuntimeEnvironmentOverPrivateAndAmbientValues(t *testing.T) {
	root := t.TempDir()
	plan := tool.Object{
		"provider": "antigravity",
		"root":     root,
		"home":     filepath.Join(root, "home"),
		"config":   filepath.Join(root, "config"),
	}
	require.NoError(t, tool.WriteJSON(filepath.Join(root, "native.env.private.json"), map[string]string{
		"ANTHROPIC_API_KEY": "private-key",
		"HTTPS_PROXY":       "http://private-proxy.invalid",
	}))
	t.Setenv("HTTPS_PROXY", "http://ambient-https.invalid")
	t.Setenv("ALL_PROXY", "socks5://ambient-all.invalid")

	values, err := nativeEnvironment(Options{RuntimeEnv: map[string]string{
		"ANTHROPIC_API_KEY": "explicit-key",
		"HTTPS_PROXY":       "http://explicit-proxy.invalid",
	}}, plan)
	require.NoError(t, err)
	env := map[string]string{}
	for _, value := range values {
		name, content, ok := strings.Cut(value, "=")
		require.True(t, ok)
		env[name] = content
	}
	require.Equal(t, "explicit-key", env["ANTHROPIC_API_KEY"])
	require.Equal(t, "http://explicit-proxy.invalid", env["HTTPS_PROXY"])
	require.Equal(t, "socks5://ambient-all.invalid", env["ALL_PROXY"])
}
