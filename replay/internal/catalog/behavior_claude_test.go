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

func TestClaudeBehaviorReusesIntactInstructionCapture(t *testing.T) {
	snapshot, err := lifecycle.EmbeddedBehaviors()
	require.NoError(t, err)
	source, _, err := builtin.Select("claude", "SDK-CASE-045")
	require.NoError(t, err)
	var plan tool.Object
	require.NoError(t, json.Unmarshal(source.Plan, &plan))
	hash := tool.Str(source.Files["material.json"])

	for _, selector := range []string{"config.append-system-instruction-at-open", "config.replace-system-instruction-at-resume"} {
		t.Run(selector, func(t *testing.T) {
			selected, err := snapshot.Resolve("claude", selector, "")
			require.NoError(t, err)
			require.NoError(t, catalog.CheckBehaviorCandidate(data.Scenarios(), selected, plan, hash))
			require.ErrorIs(t, catalog.CheckBehaviorCandidate(data.Scenarios(), selected, plan, "wrong-digest"),
				catalog.ErrHistoricalBehaviorMaterial)
			partial := tool.Object{}
			require.NoError(t, json.Unmarshal(source.Plan, &partial))
			tool.Obj(partial["scenario"])["recordingConnections"] = []any{"main"}
			require.Error(t, catalog.CheckBehaviorCandidate(data.Scenarios(), selected, partial, hash))
		})
	}
}
