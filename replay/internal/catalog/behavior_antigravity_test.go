package catalog_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/data"
	"github.com/zoumo/agent-sdk-go/replay/internal/builtin"
	"github.com/zoumo/agent-sdk-go/replay/internal/catalog"
	"github.com/zoumo/agent-sdk-go/replay/internal/lifecycle"
)

func TestAntigravityHistoricalBehaviorMaterial(t *testing.T) {
	snapshot, err := lifecycle.EmbeddedBehaviors()
	require.NoError(t, err)
	for _, key := range []string{
		"conversation.append-during-execution", "config.select-effort-at-open", "config.switch-effort-between-turns",
		"session.close-and-release", "session.stop-core", "config.append-system-instruction-at-open",
		"config.replace-system-instruction-at-resume",
	} {
		t.Run(key, func(t *testing.T) {
			selection, err := snapshot.Resolve("antigravity", key, "")
			require.NoError(t, err)
			material, _, err := builtin.Select(selection.Provider, selection.LegacyCase)
			require.NoError(t, err)
			var plan tool.Object
			require.NoError(t, json.Unmarshal(material.Plan, &plan))
			require.NoError(t, catalog.CheckBehaviorMaterial(data.Scenarios(), selection, plan))

			plan["prompts"] = tool.Array(plan["prompts"])[:1]
			tool.Obj(plan["scenario"])["prompts"] = plan["prompts"]
			if key == "session.close-and-release" || key == "session.stop-core" {
				plan["prompts"] = []any{"different close task"}
			}
			require.ErrorIs(t, catalog.CheckBehaviorMaterial(data.Scenarios(), selection, plan), catalog.ErrHistoricalBehaviorMaterial)
		})
	}
}
