package native

import (
	"maps"
	"os"
	"path/filepath"

	"github.com/zoumo/agent-sdk-go/internal/claudeconfig"
	"github.com/zoumo/agent-sdk-go/internal/codexconfig"
	"github.com/zoumo/agent-sdk-go/internal/confighome"
	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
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

func nativeEnvironment(o Options, plan tool.Object) ([]string, error) {
	env := map[string]string{}
	if len(o.RuntimeEnv) > 0 {
		maps.Copy(env, o.RuntimeEnv)
	} else {
		env = map[string]string{"PATH": os.Getenv("PATH"), "HOME": tool.Str(plan["home"]), "TMPDIR": filepath.Join(tool.Str(plan["root"]), "tmp"), "LANG": "C.UTF-8"}
		if tool.Str(plan["provider"]) == "codex" {
			maps.Copy(env, codexconfig.ProcessDefaults(tool.Str(plan["config"])))
		} else if plan["provider"] == "pi" {
			env["PI_CODING_AGENT_DIR"] = tool.Str(plan["config"])
		} else if plan["provider"] == "claude" {
			maps.Copy(env, claudeconfig.ProcessDefaults(tool.Str(plan["config"])))
		}
		var selected map[string]string
		if err := confighome.ReadPrivateJSON(tool.Str(plan["root"]), "native.env.private.json", &selected); err != nil {
			return nil, err
		}
		for name, value := range selected {
			if IsRecordingProxyEnvironmentName(name) ||
				(plan["provider"] == "claude" && !claudeconfig.IsEnvironmentName(name)) ||
				(plan["provider"] == "codex" && !codexconfig.AllowedEnvironmentName(name)) {
				continue
			}
			env[name] = value
		}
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
