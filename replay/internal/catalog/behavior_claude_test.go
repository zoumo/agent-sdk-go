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

// Keep the adopted Claude identities from replay/data/index.json at 75908118.
// The current builtin snapshot advances independently of these legacy plans.
func historicalClaudePlan(t *testing.T, selected *catalog.BehaviorSelection) (tool.Object, string) {
	t.Helper()
	sources := map[string]struct{ path, digest string }{
		"SDK-CASE-043": {
			"claude/SDK-US-008/SDK-CASE-043/cf9ad10383c2656eb2a05a5a",
			"fe2b03dbd3475c5c027991d1bffdb05c731a22be56dbbfd182ec5e0717aeaac6",
		},
		"SDK-CASE-044": {
			"claude/SDK-US-001/SDK-CASE-044/3bddfe4e7085c7e9ab21bd74",
			"f67970a2234cd6743d9dc738c6938d5600767e0bf8866650a7121ff4751465bc",
		},
		"SDK-CASE-045": {
			"claude/SDK-US-006/SDK-CASE-045/27c6cc6bd458d22ca5cfb377",
			"2b48af4a7ac1e60e27eef31126b1f192dbb3542df8026352f6e92e8bc4a9c540",
		},
		"SDK-CASE-046": {
			"claude/SDK-US-002/SDK-CASE-046/d529331f82ab3e5491368bfe",
			"52c2b075e9f49bf891c79b304ce7a804e173fba9acf39568cb5dc8f8be26aa75",
		},
		"SDK-CASE-047": {
			"claude/SDK-US-002/SDK-CASE-047/7e0e44babbcac470495316a7",
			"6cdf98e345dd8166df366e8b25097e87474d277d791b1def2ff02abefed0c2f6",
		},
	}
	source, ok := sources[selected.Binding.MaterialID]
	require.True(t, ok, "missing historical capture for %s", selected.Binding.MaterialID)
	root := "../../data/" + source.path
	descriptor, err := os.ReadFile(root + "/material.json")
	require.NoError(t, err)
	digest := tool.DigestBytes(descriptor)
	require.Equal(t, source.digest, digest)
	var material catalog.BehaviorMaterial
	require.NoError(t, json.Unmarshal(descriptor, &material))
	material.Provider = "claude"
	material.MaterialID = selected.Binding.MaterialID
	material.Path = source.path
	material.DescriptorSHA256 = source.digest
	material.Adoption = "admitted"
	material.Verification = "passed"
	selected.Binding.BaselineMaterial = &material

	raw, err := os.ReadFile(root + "/plan.json")
	require.NoError(t, err)
	require.Equal(t, material.PlanSHA256, tool.DigestBytes(raw))
	var plan tool.Object
	require.NoError(t, json.Unmarshal(raw, &plan))
	return plan, digest
}

func TestClaudeBehaviorReusesIntactInstructionCapture(t *testing.T) {
	snapshot, err := lifecycle.EmbeddedBehaviors()
	require.NoError(t, err)
	for _, selector := range []string{"config.append-system-instruction-at-open", "config.replace-system-instruction-at-resume"} {
		t.Run(selector, func(t *testing.T) {
			selected, err := snapshot.Resolve("claude", selector, "")
			require.NoError(t, err)
			require.Equal(t, "SDK-CASE-045", selected.Binding.MaterialID)
			plan, hash := historicalClaudePlan(t, &selected)
			require.NoError(t, catalog.CheckBehaviorCandidate(data.Behavior(), selected, plan, hash))
			require.ErrorIs(t, catalog.CheckBehaviorCandidate(data.Behavior(), selected, plan, "wrong-digest"),
				catalog.ErrHistoricalBehaviorMaterial)
			tool.Obj(plan["scenario"])["recordingConnections"] = []any{"main"}
			require.Error(t, catalog.CheckBehaviorCandidate(data.Behavior(), selected, plan, hash))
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
			plan, hash := historicalClaudePlan(t, &selected)

			reason := tool.Str(tool.Obj(plan["scenario"])["reason"])
			require.NotContains(t, selected.Binding.Reason, "缺少已验证并采用的官方录制")
			require.NotEqual(t, selected.Binding.Reason, reason)
			require.ErrorIs(t, catalog.CheckBehaviorMaterial(data.Behavior(), selected, plan), catalog.ErrHistoricalBehaviorMaterial)
			require.NoError(t, catalog.CheckBehaviorCandidate(data.Behavior(), selected, plan, hash))
		})
	}
}

func TestClaudeCombinedElicitationCannotSupplyFormBehavior(t *testing.T) {
	selected, err := lifecycle.ResolveBehavior("claude", "decision.accept-elicitation[form]", "")
	require.NoError(t, err)
	const root = "../../data/claude/SDK-US-004/SDK-CASE-042/e8bce9846c51167668ca0f6f"
	var plan tool.Object
	require.NoError(t, tool.ReadJSON(root+"/plan.json", &plan))
	digest, err := tool.FileDigest(root + "/material.json")
	require.NoError(t, err)
	require.ErrorIs(t, catalog.CheckBehaviorCandidate(data.Behavior(), selected, plan, digest), catalog.ErrHistoricalBehaviorMaterial)
}
