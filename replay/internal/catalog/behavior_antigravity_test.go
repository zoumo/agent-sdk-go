package catalog_test

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/data"
	"github.com/zoumo/agent-sdk-go/replay/internal/catalog"
	"github.com/zoumo/agent-sdk-go/replay/internal/lifecycle"
)

func TestAntigravityHistoricalBehaviorMaterial(t *testing.T) {
	plans := map[string]string{
		"SDK-CASE-005": "../../data/antigravity/SDK-US-001/SDK-CASE-005/1550da59266ecb5eae6e6ffd/plan.json",
		"SDK-CASE-027": "../../data/antigravity/SDK-US-006/SDK-CASE-027/cb953b05414e5dba410b0c78/plan.json",
		"SDK-CASE-031": "../../data/antigravity/SDK-US-007/SDK-CASE-031/f3cb969b7ac2d97dbf3ff04a/plan.json",
		"SDK-CASE-045": "../../data/antigravity/SDK-US-006/SDK-CASE-045/2e35e19c8f44f31e48edc257/plan.json",
	}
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
			frozenPlan, err := os.ReadFile(plans[selection.Binding.MaterialID])
			require.NoError(t, err)
			var plan tool.Object
			require.NoError(t, json.Unmarshal(frozenPlan, &plan))
			require.NoError(t, catalog.CheckBehaviorMaterial(data.Behavior(), selection, plan))

			plan["prompts"] = tool.Array(plan["prompts"])[:1]
			tool.Obj(plan["scenario"])["prompts"] = plan["prompts"]
			if key == "session.close-and-release" || key == "session.stop-core" {
				plan["prompts"] = []any{"different close task"}
			}
			require.ErrorIs(t, catalog.CheckBehaviorMaterial(data.Behavior(), selection, plan), catalog.ErrHistoricalBehaviorMaterial)
		})
	}
}
