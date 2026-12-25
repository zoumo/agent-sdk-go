package native

import (
	"maps"
	"os"
	"path/filepath"

	"github.com/zoumo/agent-sdk-go/internal/antigravityconfig"
	"github.com/zoumo/agent-sdk-go/internal/claudeconfig"
	"github.com/zoumo/agent-sdk-go/internal/codexconfig"
	"github.com/zoumo/agent-sdk-go/internal/confighome"
	"github.com/zoumo/agent-sdk-go/internal/piconfig"
	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/corpus"
)

func claudeProcessEnvironment(root string) map[string]string {
	env := claudeconfig.ProcessDefaults(filepath.Join(root, "config"))
	env["PATH"] = os.Getenv("PATH")
	env["HOME"] = filepath.Join(root, "home")
	env["TMPDIR"] = filepath.Join(root, "tmp")
	env["LANG"] = "C.UTF-8"
	return env
}

func codexProcessEnvironment(root string) map[string]string {
	env := codexconfig.ProcessDefaults(filepath.Join(root, "config"))
	env["PATH"] = os.Getenv("PATH")
	env["HOME"] = filepath.Join(root, "home")
	env["TMPDIR"] = filepath.Join(root, "tmp")
	env["LANG"] = "C.UTF-8"
	return env
}

func piAntigravityProcessDefaults(plan tool.Object, root string) map[string]string {
	home := tool.Str(plan["home"])
	if home == "" {
		home = filepath.Join(root, "home")
	}
	tmp := filepath.Join(root, "tmp")
	env := map[string]string{
		"PATH": os.Getenv("PATH"), "HOME": home, "LANG": "C.UTF-8",
		"TMPDIR": tmp, "TMP": tmp, "TEMP": tmp,
		"XDG_CONFIG_HOME": filepath.Join(home, ".config"),
		"XDG_CACHE_HOME":  filepath.Join(home, ".cache"),
		"XDG_DATA_HOME":   filepath.Join(home, ".local", "share"),
	}
	if plan["provider"] == "pi" {
		config := tool.Str(plan["config"])
		if config == "" {
			config = filepath.Join(root, "config")
		}
		env[piconfig.ConfigEnv] = config
	}
	return env
}

func nativeEnvironment(o Options, plan tool.Object) ([]string, error) {
	env := map[string]string{}
	if len(o.RuntimeEnv) > 0 {
		maps.Copy(env, o.RuntimeEnv)
	} else {
		env = map[string]string{"PATH": os.Getenv("PATH"), "HOME": tool.Str(plan["home"]), "TMPDIR": filepath.Join(tool.Str(plan["root"]), "tmp"), "LANG": "C.UTF-8"}
		if tool.Str(plan["provider"]) == "codex" {
			maps.Copy(env, codexconfig.ProcessDefaults(tool.Str(plan["config"])))
		} else if plan["provider"] == "pi" || plan["provider"] == "antigravity" {
			env = piAntigravityProcessDefaults(plan, tool.Str(plan["root"]))
		} else if plan["provider"] == "claude" {
			maps.Copy(env, claudeconfig.ProcessDefaults(tool.Str(plan["config"])))
		}
		var selected map[string]string
		if err := confighome.ReadPrivateJSON(tool.Str(plan["root"]), "native.env.private.json", &selected); err != nil {
			return nil, err
		}
		for name, value := range selected {
			if IsRecordingProxyEnvironmentName(name) {
				continue
			}
			switch plan["provider"] {
			case "claude":
				if !claudeconfig.IsEnvironmentName(name) {
					continue
				}
			case "codex":
				if !codexconfig.AllowedEnvironmentName(name) {
					continue
				}
			case "pi":
				if !piconfig.IsEnvironmentName(name) {
					continue
				}
			case "antigravity":
				if !antigravityconfig.IsEnvironmentName(name) {
					continue
				}
			}
			env[name] = value
		}
	}
	if corpus.AntigravityOfficialLogin(plan) {
		env = antigravityconfig.WithoutGeminiAuthentication(env)
	}
	for _, name := range recordingProxyEnvironmentNames {
		if _, selected := env[name]; selected {
			continue
		}
		if value, ok := os.LookupEnv(name); ok {
			env[name] = value
		}
	}
	return confighome.Entries(env), nil
}
