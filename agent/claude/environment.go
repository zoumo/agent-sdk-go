package agentclaude

import (
	"cmp"
	"maps"
	"slices"
	"strings"
)

const claudeSessionStateEnv = "CLAUDE_CODE_SDK_READS_SESSION_STATE"

func (p *Core) effectiveProcessEnvironment(cwd string, overlay map[string]string) ([]string, error) {
	entries := make([]string, 0, len(overlay))
	for _, key := range slices.Sorted(maps.Keys(overlay)) {
		entries = append(entries, key+"="+overlay[key])
	}
	snapshot, err := p.config.Launch.Env.WithOverrides(entries...).ResolveForDir(cmp.Or(p.config.Launch.Dir, cwd))
	if err != nil {
		return nil, nativeOperationError("resolve_environment", err)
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
