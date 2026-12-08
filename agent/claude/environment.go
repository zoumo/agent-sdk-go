package agentclaude

import (
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
)

const claudeSessionStateEnv = "CLAUDE_CODE_SDK_READS_SESSION_STATE"

func (p *Core) effectiveProcessEnvironment(overlay map[string]string) ([]string, error) {
	env := slices.Clone(p.config.Env)
	if env == nil {
		env = os.Environ()
	}
	if !p.config.Environment.Empty() {
		snapshot, err := p.config.Environment.Resolve(env)
		if err != nil {
			return nil, &agent.Error{Code: agent.ErrorInvalidArgument, Reason: "process_environment_invalid", Message: err.Error()}
		}
		env = snapshot.Entries()
	}
	for _, key := range slices.Sorted(maps.Keys(overlay)) {
		env = append(env, key+"="+overlay[key])
	}
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		if strings.EqualFold(name, claudeSessionStateEnv) {
			return env, nil
		}
	}
	return append(env, claudeSessionStateEnv+"=1"), nil
}
