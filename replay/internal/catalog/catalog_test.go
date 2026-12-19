package catalog

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/data"
	"github.com/zoumo/agent-sdk-go/replay/internal/builtin"
)

func TestUnavailableVerifierReportsCapabilityAndReason(t *testing.T) {
	for _, mode := range []string{"unsupported", "planned"} {
		t.Run(mode, func(t *testing.T) {
			bound := tool.Object{"scenario": tool.Object{
				"mode": mode, "reason": "document input is unavailable on this path",
			}}
			err := CheckVerifierPlan(bound, bound)
			require.EqualError(t, err, "official case binding is "+mode+": document input is unavailable on this path")
		})
	}
}

const legacyCodexMetadataPlan = "../../data/codex/SDK-US-008/SDK-CASE-033/a52a948d1d6b813a81105151/plan.json"

func TestRevisedAcceptancePlansUseCurrentScopeAndStillVerifyFrozenMaterials(t *testing.T) {
	for _, tc := range []struct{ id, historicalPlan string }{
		{"SDK-CASE-005", "../../data/codex/SDK-US-001/SDK-CASE-005/4fd05024053f0e85d7d1a51c/plan.json"},
		{"SDK-CASE-027", "../../data/codex/SDK-US-006/SDK-CASE-027/c5fafc4bbfa4e2856228b8b6/plan.json"},
		{"SDK-CASE-031", "../../data/codex/SDK-US-007/SDK-CASE-031/9d9a35995fa09d234d37061b/plan.json"},
		{"SDK-CASE-033", legacyCodexMetadataPlan},
		{"SDK-CASE-041", "../../data/codex/SDK-US-003/SDK-CASE-041/852d407131d81b78e76dbc16/plan.json"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			material, _, err := builtin.Select("codex", tc.id)
			require.NoError(t, err)
			frozenPlan, err := os.ReadFile(tc.historicalPlan)
			require.NoError(t, err)
			var recorded tool.Object
			require.NoError(t, json.Unmarshal(frozenPlan, &recorded))
			selection := Selection{Provider: material.Provider, Case: material.CaseID, Model: tool.Str(recorded["model"])}
			current, err := Load(data.Scenarios(), selection)
			require.NoError(t, err)
			var adopted tool.Object
			require.NoError(t, json.Unmarshal(material.Plan, &adopted))
			require.NoError(t, CheckVerifierPlan(adopted, current))
			require.NotEqual(t, tool.Obj(recorded["case"])["scope"], tool.Obj(current["case"])["scope"])
			require.Equal(t, current["case"], tool.Obj(current["scenario"])["case"])
			require.ErrorContains(t, CheckVerifierPlan(recorded, current), "recording case differs")

			bound, err := ResolveVerifierPlan(data.Scenarios(), selection, current)
			require.NoError(t, err)
			require.Equal(t, current, bound)

			bound, err = ResolveVerifierPlan(data.Scenarios(), selection, recorded)
			require.NoError(t, err)
			require.Equal(t, recorded["case"], bound["case"])
			require.NoError(t, CheckVerifierPlan(recorded, bound))
			if tc.id == "SDK-CASE-033" {
				require.Equal(t, "metadata", tool.Obj(tool.Obj(current["scenario"])["parameters"])["historyTarget"])
				require.Equal(t, "messages", tool.Obj(tool.Obj(bound["scenario"])["parameters"])["historyTarget"])
			}
		})
	}
}

func TestVerifierRejectsOtherMismatchesWithLegacyScope(t *testing.T) {
	const id = "SDK-CASE-033"
	frozenPlan, err := os.ReadFile(legacyCodexMetadataPlan)
	require.NoError(t, err)
	for field, change := range map[string]func(tool.Object){
		"provider": func(plan tool.Object) { plan["provider"] = "claude" },
		"story":    func(plan tool.Object) { plan["storyId"] = "SDK-US-001" },
		"profile":  func(plan tool.Object) { plan["driverProfile"] = "another-profile" },
		"scope":    func(plan tool.Object) { tool.Obj(tool.Obj(plan["scenario"])["case"])["scope"] = "changed" },
		"prompts":  func(plan tool.Object) { plan["prompts"] = []any{"different prompt"} },
		"files":    func(plan tool.Object) { tool.Obj(plan["scenario"])["files"] = tool.Object{"extra.txt": "different"} },
		"parameters": func(plan tool.Object) {
			tool.Obj(tool.Obj(plan["scenario"])["parameters"])["historyTarget"] = "metadata"
		},
	} {
		t.Run(field, func(t *testing.T) {
			var recorded tool.Object
			require.NoError(t, json.Unmarshal(frozenPlan, &recorded))
			selection := Selection{Provider: "codex", Case: id, Model: tool.Str(recorded["model"])}
			change(recorded)
			_, err := ResolveVerifierPlan(data.Scenarios(), selection, recorded)
			require.ErrorContains(t, err, "differs from official case binding")
		})
	}
}

func TestClaudeActiveInputFreezesItsVerificationBoundary(t *testing.T) {
	const id = "SDK-CASE-005"
	frozenPlan, err := os.ReadFile("../../data/claude/SDK-US-001/SDK-CASE-005/e3ad25e581dc982700c751af/plan.json")
	require.NoError(t, err)
	var recorded tool.Object
	require.NoError(t, json.Unmarshal(frozenPlan, &recorded))
	selection := Selection{Provider: "claude", Case: id, Model: tool.Str(recorded["model"])}
	current, err := Load(data.Scenarios(), selection)
	require.NoError(t, err)
	require.Equal(t, "write", tool.Obj(tool.Obj(current["scenario"])["parameters"])["activeInputBoundary"])
	frozen, err := ResolveVerifierPlan(data.Scenarios(), selection, recorded)
	require.NoError(t, err)
	require.NoError(t, CheckVerifierPlan(recorded, frozen))
	require.NotContains(t, tool.Obj(tool.Obj(frozen["scenario"])["parameters"]), "activeInputBoundary")
}

func TestSplitCapabilityCasesPreserveFrozenVerifierPlans(t *testing.T) {
	for _, tc := range []struct {
		provider, id, historicalPlan string
	}{
		{"codex", "SDK-CASE-004", "../../data/codex/SDK-US-001/SDK-CASE-004/800f5996dd13f6f4e4cb1de1/plan.json"},
		{"claude", "SDK-CASE-004", "../../data/claude/SDK-US-001/SDK-CASE-004/1bbd8afa1ed796829c8963e0/plan.json"},
		{"antigravity", "SDK-CASE-004", "../../data/antigravity/SDK-US-001/SDK-CASE-004/69c030231dbaa3785d8ca141/plan.json"},
		{"codex", "SDK-CASE-042", "../../data/codex/SDK-US-004/SDK-CASE-042/b1d8f963fe5a0b529fb4f77d/plan.json"},
		{"claude", "SDK-CASE-042", "../../data/claude/SDK-US-004/SDK-CASE-042/e8bce9846c51167668ca0f6f/plan.json"},
	} {
		t.Run(tc.provider+"/"+tc.id, func(t *testing.T) {
			frozenPlan, err := os.ReadFile(tc.historicalPlan)
			require.NoError(t, err)
			var recorded tool.Object
			require.NoError(t, json.Unmarshal(frozenPlan, &recorded))
			selection := Selection{Provider: tc.provider, Case: tc.id, Model: tool.Str(recorded["model"])}
			current, err := Load(data.Scenarios(), selection)
			require.NoError(t, err)
			require.ErrorContains(t, CheckVerifierPlan(recorded, current), "recording case differs")
			frozen, err := ResolveVerifierPlan(data.Scenarios(), selection, recorded)
			require.NoError(t, err)
			require.NoError(t, CheckVerifierPlan(recorded, frozen))

			currentParams := tool.Obj(tool.Obj(current["scenario"])["parameters"])
			frozenParams := tool.Obj(tool.Obj(frozen["scenario"])["parameters"])
			switch {
			case tc.id == "SDK-CASE-042":
				require.Equal(t, "form", currentParams["elicitationMode"])
				require.NotContains(t, frozenParams, "elicitationMode")
			case tc.provider == "antigravity":
				for _, example := range []struct {
					params tool.Object
					types  []string
				}{
					{currentParams, []string{"image", "text"}},
					{frozenParams, []string{"image", "resource", "text"}},
				} {
					var types []string
					for _, attachment := range tool.Array(example.params["antigravityPromptAttachments"]) {
						types = append(types, tool.Str(tool.Obj(attachment)["type"]))
					}
					require.Equal(t, example.types, types)
				}
			}
		})
	}
}
