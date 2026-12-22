package replay_test

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/replay"
)

func TestMatchesRecordedBehavior(t *testing.T) {
	denial, err := replay.ResolveBehavior("codex", "decision.deny-command", "")
	require.NoError(t, err)
	recorded := denial.BehaviorIdentity
	raw, err := json.Marshal(recorded)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "admissionSHA256")
	require.NotContains(t, string(raw), "legacyCase")
	denial.AdmissionSHA256 = "another policy"
	require.True(t, replay.MatchesRecordedBehavior(denial, recorded))
	recorded.ContractVersion = "0.1.0"
	require.False(t, replay.MatchesRecordedBehavior(denial, recorded))
	recorded = denial.BehaviorIdentity
	recorded.Provider = "claude"
	require.False(t, replay.MatchesRecordedBehavior(denial, recorded))
}

func TestBehaviorCatalog(t *testing.T) {
	snapshot, err := replay.BehaviorCatalog()
	require.NoError(t, err)
	assert.Len(t, snapshot.Cases, 62)
	assert.Len(t, snapshot.Goals, 7)
	require.Len(t, snapshot.Journeys, 1)
	assert.Equal(t, []replay.BehaviorRef{
		{Case: "history.discover-session-metadata"},
		{Case: "session.resume-with-context"},
		{Case: "conversation.follow-up"},
	}, snapshot.Journeys[0].Cases)
	assert.Len(t, snapshot.Admission.SHA256, 64)
	assert.Len(t, snapshot.BaselineMaterialManifestSHA256, 64)

	baseline, err := replay.CaseCatalog()
	require.NoError(t, err)
	evidence, err := replay.BuiltinEvidence()
	require.NoError(t, err)
	baselineByID := make(map[string]replay.CatalogCase)
	for _, c := range baseline {
		baselineByID[c.ID] = c
	}
	legacy := map[string][]replay.BehaviorRef{}
	cases := map[replay.BehaviorRef]replay.BehaviorExecution{}
	for _, behavior := range snapshot.Cases {
		for _, execution := range behavior.Executions {
			ref := replay.BehaviorRef{Case: behavior.Key, Variant: execution.Variant}
			cases[ref] = execution
			legacy[execution.LegacyCase] = append(legacy[execution.LegacyCase], ref)
			assert.Len(t, execution.Bindings, 4, "%s", ref)
			for provider, binding := range execution.Bindings {
				assert.Equal(t, baselineByID[execution.LegacyCase].Bindings[provider], binding.Binding, "%s/%s", provider, ref)
				old := evidence[provider+"/"+execution.LegacyCase]
				if old.PlanSHA256 == "" {
					assert.Nil(t, binding.BaselineMaterial, "%s/%s", provider, ref)
					continue
				}
				material := binding.BaselineMaterial
				require.NotNil(t, material, "%s/%s", provider, ref)
				assert.Equal(t, execution.LegacyCase, material.LegacyCase)
				assert.Equal(t, old.PlanSHA256, material.PlanSHA256)
				assert.Equal(t, old.ManifestSHA256, material.ManifestSHA256)
				assert.Equal(t, old.RecordingSHA256, material.RecordingSHA256)
			}
		}
	}
	assert.Len(t, legacy, 64)
	assert.Len(t, cases, 78)
	for id, keys := range map[string][]replay.BehaviorRef{
		"SDK-CASE-027": {{Case: "config.select-effort-at-open"}, {Case: "config.switch-effort-between-turns"}},
		"SDK-CASE-031": {{Case: "session.close-and-release"}, {Case: "session.stop-core"}},
		"SDK-CASE-045": {{Case: "config.append-system-instruction-at-open"}, {Case: "config.replace-system-instruction-at-resume"}},
		"SDK-CASE-046": {{Case: "tools.call-external-mcp", Variant: "stdio"}},
		"SDK-CASE-047": {{Case: "tools.call-external-mcp", Variant: "streamable-http"}},
		"SDK-CASE-063": {{Case: "conversation.read-attachment", Variant: "pdf"}},
		"SDK-CASE-064": {{Case: "conversation.read-attachment", Variant: "video"}},
	} {
		assert.Equal(t, keys, legacy[id], "%s", id)
	}
	raw, err := os.ReadFile("data/behavior/admission-v1.1.json")
	require.NoError(t, err)
	var policy struct {
		Requirements []struct {
			Providers []string
			Items     []replay.BehaviorRef
		}
	}
	require.NoError(t, json.Unmarshal(raw, &policy))
	var expected []replay.BehaviorAdmissionItem
	for _, group := range policy.Requirements {
		for _, provider := range group.Providers {
			for _, ref := range group.Items {
				assert.Contains(t, cases, ref)
				expected = append(expected, replay.BehaviorAdmissionItem{Provider: provider, BehaviorRef: ref})
			}
		}
	}
	assert.ElementsMatch(t, expected, snapshot.Admission.Items)

	stdio := cases[legacy["SDK-CASE-046"][0]]
	http := cases[legacy["SDK-CASE-047"][0]]
	for provider, binding := range stdio.Bindings {
		require.NotNil(t, binding.BaselineMaterial, "%s", provider)
		require.NotNil(t, http.Bindings[provider].BaselineMaterial, "%s", provider)
		assert.NotEqual(t, binding.BaselineMaterial.Path, http.Bindings[provider].BaselineMaterial.Path, "%s", provider)
		assert.NotEqual(t, binding.BaselineMaterial.RecordingSHA256, http.Bindings[provider].BaselineMaterial.RecordingSHA256, "%s", provider)
	}
}

func TestBuiltinBehaviorEvidence(t *testing.T) {
	ref := replay.BehaviorRef{Case: "tools.call-external-mcp", Variant: "stdio"}
	proof, err := replay.BuiltinBehaviorEvidence("codex", ref)
	require.NoError(t, err)
	require.Equal(t, "SDK-CASE-046", proof.MaterialID)
	require.Len(t, proof.RecordingSHA256, 64)
	ref.Variant = "streamable-http"
	other, err := replay.BuiltinBehaviorEvidence("codex", ref)
	require.NoError(t, err)
	require.NotEqual(t, proof.RecordingSHA256, other.RecordingSHA256)
	ref.Variant = ""
	_, err = replay.BuiltinBehaviorEvidence("codex", ref)
	require.Error(t, err)
	_, err = replay.BuiltinBehaviorEvidence("codex", replay.BehaviorRef{Case: proof.MaterialID})
	require.Error(t, err)
}
