package catalog_test

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/data"
	"github.com/zoumo/agent-sdk-go/replay/internal/builtin"
	"github.com/zoumo/agent-sdk-go/replay/internal/catalog"
	"github.com/zoumo/agent-sdk-go/replay/internal/lifecycle"
)

func TestBehaviorMaterialIdentity(t *testing.T) {
	snapshot, err := lifecycle.EmbeddedBehaviors()
	require.NoError(t, err)
	drivers := data.Behavior()
	read := func(id string) tool.Object {
		t.Helper()
		source, _, err := builtin.Select("codex", id)
		require.NoError(t, err)
		var plan tool.Object
		require.NoError(t, json.Unmarshal(source.Plan, &plan))
		return plan
	}
	selection, err := snapshot.Resolve("codex", "tools.call-external-mcp[stdio]", "")
	require.NoError(t, err)
	require.NoError(t, catalog.CheckBehaviorMaterial(drivers, selection, read("SDK-CASE-046")))
	require.ErrorContains(t, catalog.CheckBehaviorMaterial(drivers, selection, read("SDK-CASE-047")), "does not match")

	selection, err = snapshot.Resolve("codex", "config.replace-system-instruction-at-resume", "")
	require.NoError(t, err)
	plan, err := catalog.Load(drivers, catalog.Selection{Provider: "codex", Case: "SDK-CASE-045"})
	require.NoError(t, err)
	require.ErrorIs(t, catalog.CheckBehaviorMaterial(drivers, selection, plan), catalog.ErrHistoricalBehaviorMaterial)
	open, err := snapshot.Resolve("codex", "config.append-system-instruction-at-open", "")
	require.NoError(t, err)
	plan["behavior"] = open.BehaviorIdentity
	require.ErrorContains(t, catalog.CheckBehaviorMaterial(drivers, selection, plan), "material behavior differs")
	plan["behavior"] = selection.BehaviorIdentity
	require.NoError(t, catalog.CheckBehaviorMaterial(drivers, selection, plan))
	require.NoError(t, catalog.CheckBehaviorMaterial(drivers, open, plan))

	selection, err = snapshot.Resolve("codex", "decision.accept-elicitation[url]", "")
	require.NoError(t, err)
	plan, err = catalog.Load(drivers, catalog.Selection{Provider: "codex", Case: "SDK-CASE-042"})
	require.NoError(t, err)
	require.ErrorContains(t, catalog.CheckBehaviorMaterial(drivers, selection, plan), "does not match")
}

func TestAdoptedSiblingRequiresExactFlow(t *testing.T) {
	snapshot, err := lifecycle.EmbeddedBehaviors()
	require.NoError(t, err)
	for _, tc := range []struct{ provider, selector string }{
		{"pi", "config.switch-effort-between-turns"},
		{"antigravity", "session.close-and-release"},
		{"codex", "config.replace-system-instruction-at-resume"},
		{"claude", "decision.decline-elicitation[form]"},
		{"claude", "decision.cancel-elicitation[form]"},
	} {
		t.Run(tc.provider+"/"+tc.selector, func(t *testing.T) {
			selected, err := snapshot.Resolve(tc.provider, tc.selector, "")
			require.NoError(t, err)
			source, _, err := builtin.Select(tc.provider, selected.Binding.MaterialID)
			require.NoError(t, err)
			var plan tool.Object
			require.NoError(t, json.Unmarshal(source.Plan, &plan))
			hash := tool.Str(source.Files["material.json"])
			drivers := data.Behavior()
			require.ErrorContains(t, catalog.CheckBehaviorMaterial(drivers, selected, plan), "material behavior differs")
			require.NoError(t, catalog.CheckBehaviorCandidate(drivers, selected, plan, hash))
			require.Error(t, catalog.CheckBehaviorCandidate(drivers, selected, plan, ""))
			require.Error(t, catalog.CheckBehaviorCandidate(drivers, selected, plan, fmt.Sprintf("%064d", 0)))

			unadopted := selected
			material := *selected.Binding.BaselineMaterial
			material.Adoption = "pending"
			unadopted.Binding.BaselineMaterial = &material
			require.Error(t, catalog.CheckBehaviorCandidate(drivers, unadopted, plan, hash))

			identity, err := catalog.PlanBehavior(plan)
			require.NoError(t, err)
			require.NotNil(t, identity)
			wrong := *identity
			wrong.Case = "decision.deny-command"
			plan["behavior"] = wrong
			require.Error(t, catalog.CheckBehaviorCandidate(drivers, selected, plan, hash))
			wrong = *identity
			wrong.Variant = "url"
			plan["behavior"] = wrong
			require.Error(t, catalog.CheckBehaviorCandidate(drivers, selected, plan, hash))
			plan["behavior"] = identity
			tool.Obj(plan["scenario"])["recordingConnections"] = []any{"partial"}
			require.Error(t, catalog.CheckBehaviorCandidate(drivers, selected, plan, hash))
		})
	}
}
