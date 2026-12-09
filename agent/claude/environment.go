package agentclaude

import (
	"maps"
	"slices"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
)

const claudeSessionStateEnv = "CLAUDE_CODE_SDK_READS_SESSION_STATE"

func (p *Core) effectiveProcessEnvironment(cwd string, overlay map[string]string) ([]string, error) {
	entries := make([]string, 0, len(overlay))
	for _, key := range slices.Sorted(maps.Keys(overlay)) {
		entries = append(entries, key+"="+overlay[key])
	}
	snapshot, err := p.config.Env.WithOverrides(entries...).ResolveForDir(cwd)
	if err != nil {
		return nil, &agent.Error{Code: agent.ErrorInvalidArgument, Reason: "process_environment_invalid", Message: err.Error()}
	}
	env := snapshot.Entries()
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		if strings.EqualFold(name, claudeSessionStateEnv) {
			return env, nil
		}
	}
	return append(env, claudeSessionStateEnv+"=1"), nil
}
