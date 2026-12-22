package replay_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/replay"
)

func TestResolveBehaviorSelection(t *testing.T) {
	stdio, err := replay.ResolveBehavior("codex", "tools.call-external-mcp[stdio]", "")
	require.NoError(t, err)
	require.Equal(t, "调用外部 MCP 工具并在答复中使用结果", stdio.Title)
	require.Equal(t, "tools", stdio.Goal.ID)
	snapshot, err := replay.BehaviorCatalog()
	require.NoError(t, err)
	item := replay.BehaviorAdmissionItem{Provider: stdio.Provider, BehaviorRef: stdio.BehaviorRef}
	require.Equal(t, slices.Contains(snapshot.Admission.Items, item), stdio.Admission)
	require.Equal(t, snapshot.Admission.Version, stdio.AdmissionVersion)
	require.Equal(t, snapshot.Admission.SHA256, stdio.AdmissionSHA256)
	require.Equal(t, "live-selected-path", stdio.Binding.Mode)
	require.Equal(t, "SDK-CASE-046", stdio.Binding.MaterialID)
	require.Equal(t, "official-sdk", stdio.Binding.BaselineMaterial.Qualification.Method)
	http, err := replay.ResolveBehavior("codex", "tools.call-external-mcp", "streamable-http")
	require.NoError(t, err)
	require.Equal(t, "SDK-CASE-047", http.Binding.MaterialID)
	for _, selection := range []replay.BehaviorSelection{stdio, http} {
		for _, id := range []string{"tool-call", "tool-result", "execution-result", "native-lifecycle"} {
			require.NotEmpty(t, selection.Assertions[id], "%s/%s", selection.Variant, id)
		}
	}
	require.NotEqual(t, stdio.Binding.BaselineMaterial.RecordingSHA256, http.Binding.BaselineMaterial.RecordingSHA256)
	for _, scenario := range []struct{ selector, variant, message string }{
		{"tools.call-external-mcp", "", "tools.call-external-mcp[stdio], tools.call-external-mcp[streamable-http]"},
		{"tools.call-external-mcp", "http", "unknown variant"},
		{"tools.call-external-mcp[stdio]", "stdio", "or separately"},
		{"tools.call-external-mcp[stdio", "", "invalid case selector"},
		{"SDK-CASE-045", "", "unknown behavior"},
		{"SDK-CASE-046", "", "unknown behavior"},
	} {
		_, err := replay.ResolveBehavior("codex", scenario.selector, scenario.variant)
		require.ErrorContains(t, err, scenario.message)
	}
}

func TestBehaviorEvidenceRequiresCompleteMatchingExecution(t *testing.T) {
	selected, err := replay.ResolveBehavior("codex", "tools.call-external-mcp[stdio]", "")
	require.NoError(t, err)
	hashes := selected.Binding.BaselineMaterial
	material := replay.BehaviorMaterialIdentity{
		ID: "execution-material", PlanSHA256: hashes.PlanSHA256,
		ManifestSHA256: hashes.ManifestSHA256, RecordingSHA256: hashes.RecordingSHA256,
	}
	revision := strings.Repeat("a", 40)
	current := replay.BehaviorEvidence{
		BehaviorIdentity: selected.BehaviorIdentity,
		SDKRevision:      revision, Material: material, ExecutionID: "actual-execution", Complete: true,
	}
	for id := range selected.Assertions {
		current.Assertions = append(current.Assertions, replay.BehaviorAssertion{
			ID: id, ExecutionID: current.ExecutionID, Observation: "deliveries.jsonl#" + id,
		})
	}
	require.NoError(t, current.Check(selected, revision, material))
	require.ErrorContains(t, current.Check(selected, strings.Repeat("b", 40), material), "different SDK revision")
	wrongMaterial := material
	wrongMaterial.RecordingSHA256 = strings.Repeat("c", 64)
	require.ErrorContains(t, current.Check(selected, revision, wrongMaterial), "material identity differs")
	incomplete := current
	incomplete.Complete = false
	require.ErrorContains(t, incomplete.Check(selected, revision, material), "no complete execution")
	incomplete = current
	incomplete.Assertions = incomplete.Assertions[:len(current.Assertions)-1]
	require.ErrorContains(t, incomplete.Check(selected, revision, material), "lacks required assertions")
	current.Assertions[0].ExecutionID = "other-execution"
	require.ErrorContains(t, current.Check(selected, revision, material), "unrelated assertion")

	var archived replay.BehaviorEvidence
	require.NoError(t, json.Unmarshal([]byte(`{"status":"passed","verification":"passed"}`), &archived))
	require.ErrorContains(t, archived.Check(selected, revision, material), "unverified")
}
