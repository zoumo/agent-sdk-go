package catalog

import (
	"encoding/json"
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

func TestRevisedAcceptancePlansUseCurrentScopeAndStillVerifyFrozenMaterials(t *testing.T) {
	for _, id := range []string{"SDK-CASE-005", "SDK-CASE-027", "SDK-CASE-031", "SDK-CASE-033", "SDK-CASE-041"} {
		t.Run(id, func(t *testing.T) {
			material, _, err := builtin.Select("codex", id)
			require.NoError(t, err)
			var recorded tool.Object
			require.NoError(t, json.Unmarshal(material.Plan, &recorded))
			selection := Selection{Provider: material.Provider, Case: material.CaseID, Model: tool.Str(recorded["model"])}
			current, err := Load(data.Scenarios(), selection)
			require.NoError(t, err)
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
			if id == "SDK-CASE-033" {
				require.Equal(t, "metadata", tool.Obj(tool.Obj(current["scenario"])["parameters"])["historyTarget"])
				require.Equal(t, "messages", tool.Obj(tool.Obj(bound["scenario"])["parameters"])["historyTarget"])
			}
		})
	}
}

func TestVerifierRejectsOtherMismatchesWithLegacyScope(t *testing.T) {
	const id = "SDK-CASE-033"
	material, _, err := builtin.Select("codex", id)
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
			require.NoError(t, json.Unmarshal(material.Plan, &recorded))
			selection := Selection{Provider: "codex", Case: id, Model: tool.Str(recorded["model"])}
			change(recorded)
			_, err := ResolveVerifierPlan(data.Scenarios(), selection, recorded)
			require.ErrorContains(t, err, "differs from official case binding")
		})
	}
}
