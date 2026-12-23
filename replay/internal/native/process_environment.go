package native

import (
	"maps"
	"os"
	"path/filepath"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
)

func nativeEnvironment(o Options, plan tool.Object) ([]string, error) {
	env := map[string]string{}
	if len(o.RuntimeEnv) > 0 {
		maps.Copy(env, o.RuntimeEnv)
	} else {
		env = map[string]string{"PATH": os.Getenv("PATH"), "HOME": tool.Str(plan["home"]), "TMPDIR": filepath.Join(tool.Str(plan["root"]), "tmp"), "LANG": "C.UTF-8"}
		if tool.Str(plan["provider"]) == "codex" {
			env["CODEX_HOME"] = tool.Str(plan["config"])
		} else if plan["provider"] == "pi" {
			env["PI_CODING_AGENT_DIR"] = tool.Str(plan["config"])
		} else if plan["provider"] == "claude" {
			env["CLAUDE_CONFIG_DIR"] = tool.Str(plan["config"])
			env["CLAUDE_CODE_EMIT_SESSION_STATE_EVENTS"] = "1"
			env["DISABLE_AUTOUPDATER"] = "1"
		}
		if _, err := os.Stat(filepath.Join(tool.Str(plan["root"]), "native.env.private.json")); err == nil {
			var selected map[string]string
			if err := tool.ReadJSON(filepath.Join(tool.Str(plan["root"]), "native.env.private.json"), &selected); err != nil {
				return nil, err
			}
			for name, value := range selected {
				if !IsRecordingProxyEnvironmentName(name) {
					env[name] = value
				}
			}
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
	var out []string
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	return out, nil
}
