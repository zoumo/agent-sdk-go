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

func TestClaudePublishedBindingsPreserveFrozenPlans(t *testing.T) {
	snapshot, err := lifecycle.EmbeddedBehaviors()
	require.NoError(t, err)
	for _, selector := range []string{
		"history.read-main-messages", "session.resume-with-context",
		"config.append-system-instruction-at-open", "config.replace-system-instruction-at-resume",
		"tools.call-external-mcp[stdio]", "tools.call-external-mcp[streamable-http]",
	} {
		t.Run(selector, func(t *testing.T) {
			selected, err := snapshot.Resolve("claude", selector, "")
			require.NoError(t, err)
			source, _, err := builtin.Select("claude", selected.LegacyCase)
			require.NoError(t, err)
			var plan tool.Object
			require.NoError(t, json.Unmarshal(source.Plan, &plan))

			reason := tool.Str(tool.Obj(plan["scenario"])["reason"])
			require.NotContains(t, selected.Binding.Reason, "缺少已验证并采用的官方录制")
			require.NotEqual(t, selected.Binding.Reason, reason)
			require.ErrorIs(t, catalog.CheckBehaviorMaterial(data.Scenarios(), selected, plan), catalog.ErrHistoricalBehaviorMaterial)
			require.NoError(t, catalog.CheckBehaviorCandidate(data.Scenarios(), selected, plan, tool.Str(source.Files["material.json"])))
		})
	}
}
