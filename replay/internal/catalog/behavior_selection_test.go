package catalog_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/data"
	"github.com/zoumo/agent-sdk-go/replay/internal/builtin"
	"github.com/zoumo/agent-sdk-go/replay/internal/catalog"
	"github.com/zoumo/agent-sdk-go/replay/internal/lifecycle"
)

func TestRecordedBehaviorAcrossAdmissionVersions(t *testing.T) {
	snapshot, err := lifecycle.EmbeddedBehaviors()
	require.NoError(t, err)
	raw, err := fs.ReadFile(data.Behavior(), "admission-v1.json")
	require.NoError(t, err)
	previous := fmt.Sprintf("%x", sha256.Sum256(raw))

	denial, err := snapshot.Resolve("codex", "decision.deny-command", "")
	require.NoError(t, err)
	old := denial.BehaviorIdentity
	old.AdmissionSHA256 = previous
	require.True(t, denial.MatchesRecordedBehavior(old))

	cancellation, err := snapshot.Resolve("codex", "decision.cancel-command", "")
	require.NoError(t, err)
	require.False(t, cancellation.MatchesRecordedBehavior(old))
	old = cancellation.BehaviorIdentity
	old.AdmissionSHA256 = previous
	require.False(t, cancellation.MatchesRecordedBehavior(old))

	old = denial.BehaviorIdentity
	old.AdmissionSHA256 = fmt.Sprintf("%064d", 0)
	require.False(t, denial.MatchesRecordedBehavior(old))
}

func TestBehaviorMaterialIdentity(t *testing.T) {
	snapshot, err := lifecycle.EmbeddedBehaviors()
	require.NoError(t, err)
	scenarios := data.Scenarios()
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
	require.NoError(t, catalog.CheckBehaviorMaterial(scenarios, selection, read("SDK-CASE-046")))
	require.ErrorContains(t, catalog.CheckBehaviorMaterial(scenarios, selection, read("SDK-CASE-047")), "does not match")

	selection, err = snapshot.Resolve("codex", "config.replace-system-instruction-at-resume", "")
	require.NoError(t, err)
	plan, err := catalog.Load(scenarios, catalog.Selection{Provider: "codex", Case: "SDK-CASE-045"})
	require.NoError(t, err)
	require.ErrorIs(t, catalog.CheckBehaviorMaterial(scenarios, selection, plan), catalog.ErrHistoricalBehaviorMaterial)
	open, err := snapshot.Resolve("codex", "config.append-system-instruction-at-open", "")
	require.NoError(t, err)
	plan["behavior"] = open.BehaviorIdentity
	require.ErrorContains(t, catalog.CheckBehaviorMaterial(scenarios, selection, plan), "material behavior differs")
	plan["behavior"] = selection.BehaviorIdentity
	require.NoError(t, catalog.CheckBehaviorMaterial(scenarios, selection, plan))
	require.NoError(t, catalog.CheckBehaviorMaterial(scenarios, open, plan))

	selection, err = snapshot.Resolve("codex", "decision.accept-elicitation[url]", "")
	require.NoError(t, err)
	plan, err = catalog.Load(scenarios, catalog.Selection{Provider: "codex", Case: "SDK-CASE-042"})
	require.NoError(t, err)
	require.ErrorContains(t, catalog.CheckBehaviorMaterial(scenarios, selection, plan), "does not match")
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
			source, _, err := builtin.Select(tc.provider, selected.LegacyCase)
			require.NoError(t, err)
			var plan tool.Object
			require.NoError(t, json.Unmarshal(source.Plan, &plan))
			hash := tool.Str(source.Files["material.json"])
			scenarios := data.Scenarios()
			require.ErrorContains(t, catalog.CheckBehaviorMaterial(scenarios, selected, plan), "material behavior differs")
			require.NoError(t, catalog.CheckBehaviorCandidate(scenarios, selected, plan, hash))
			require.Error(t, catalog.CheckBehaviorCandidate(scenarios, selected, plan, ""))
			require.Error(t, catalog.CheckBehaviorCandidate(scenarios, selected, plan, fmt.Sprintf("%064d", 0)))

			unadopted := selected
			material := *selected.Binding.BaselineMaterial
			material.Adoption = "pending"
			unadopted.Binding.BaselineMaterial = &material
			require.Error(t, catalog.CheckBehaviorCandidate(scenarios, unadopted, plan, hash))

			identity, err := catalog.PlanBehavior(plan)
			require.NoError(t, err)
			require.NotNil(t, identity)
			wrong := *identity
			wrong.Case = "decision.deny-command"
			plan["behavior"] = wrong
			require.Error(t, catalog.CheckBehaviorCandidate(scenarios, selected, plan, hash))
			wrong = *identity
			wrong.Variant = "url"
			plan["behavior"] = wrong
			require.Error(t, catalog.CheckBehaviorCandidate(scenarios, selected, plan, hash))
			plan["behavior"] = identity
			tool.Obj(plan["scenario"])["recordingConnections"] = []any{"partial"}
			require.Error(t, catalog.CheckBehaviorCandidate(scenarios, selected, plan, hash))
		})
	}
}
