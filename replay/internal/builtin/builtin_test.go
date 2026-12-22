package builtin

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/data"
	"github.com/zoumo/agent-sdk-go/replay/internal/catalog"
)

func TestBuiltinCatalogCoverage(t *testing.T) {
	manifest, _, err := Read()
	require.NoError(t, err)
	snapshot, err := catalog.ReadBehaviors(data.Behavior(), []string{"codex", "claude", "pi", "antigravity"}, nil)
	require.NoError(t, err)
	var expected, actual []string
	seen := map[string]bool{}
	for _, behavior := range snapshot.Cases {
		for _, run := range behavior.Executions {
			for provider := range run.Bindings {
				key := provider + "/" + run.MaterialID
				if !seen[key] {
					expected = append(expected, key)
					seen[key] = true
				}
			}
		}
	}
	materialSlots := make(map[string]bool, len(manifest.Materials))
	for _, material := range manifest.Materials {
		key := material.Provider + "/" + material.CaseID
		require.NotContains(t, materialSlots, key)
		materialSlots[key] = true
	}
	availableCore := 0
	var availablePi, availableAntigravity []string
	for _, row := range manifest.Coverage {
		caseID := tool.Str(row["caseId"])
		key := tool.Str(row["provider"]) + "/" + caseID
		actual = append(actual, key)
		qualified := row["adoption"] == "admitted" && row["verification"] == "passed"
		assert.Equal(t, qualified, row["available"], key)
		assert.Equal(t, qualified, materialSlots[key], key)
		if qualified {
			switch row["provider"] {
			case "antigravity":
				availableAntigravity = append(availableAntigravity, caseID)
				assert.Equal(t, "admitted", row["adoption"])
				assert.Equal(t, "passed", row["verification"])
			case "pi":
				availablePi = append(availablePi, caseID)
				assert.Equal(t, "admitted", row["adoption"])
				assert.Equal(t, "passed", row["verification"])
			default:
				availableCore++
			}
		} else {
			assert.NotEmpty(t, row["missingReason"])
		}
		if (caseID == "SDK-CASE-003" && row["provider"] != "antigravity") || caseID == "SDK-CASE-026" {
			assert.Equal(t, "unsupported", row["verification"])
			assert.Equal(t, false, row["available"])
		}
	}
	require.ElementsMatch(t, expected, actual)
	assert.GreaterOrEqual(t, availableCore, 74)
	assert.Subset(t, availableAntigravity, []string{
		"SDK-CASE-001", "SDK-CASE-002", "SDK-CASE-003", "SDK-CASE-004", "SDK-CASE-005",
		"SDK-CASE-006", "SDK-CASE-007", "SDK-CASE-008", "SDK-CASE-009", "SDK-CASE-010",
		"SDK-CASE-011", "SDK-CASE-012", "SDK-CASE-013", "SDK-CASE-014", "SDK-CASE-015",
		"SDK-CASE-021", "SDK-CASE-022", "SDK-CASE-023", "SDK-CASE-024", "SDK-CASE-027",
		"SDK-CASE-030", "SDK-CASE-031", "SDK-CASE-039", "SDK-CASE-040",
	})
	assert.Subset(t, availablePi, []string{
		"SDK-CASE-001", "SDK-CASE-002", "SDK-CASE-005", "SDK-CASE-013", "SDK-CASE-014",
		"SDK-CASE-021", "SDK-CASE-022", "SDK-CASE-023", "SDK-CASE-024", "SDK-CASE-027",
		"SDK-CASE-030", "SDK-CASE-031", "SDK-CASE-033", "SDK-CASE-036", "SDK-CASE-037",
		"SDK-CASE-038",
	})
}

func TestBuiltinContainsOnlyPublishedReplayCores(t *testing.T) {
	manifest, _, err := Read()
	require.NoError(t, err)
	for _, material := range manifest.Materials {
		t.Run(material.Provider+"/"+material.CaseID, func(t *testing.T) {
			require.Contains(t, material.Files, "material.json")
			require.Contains(t, material.Files, "raw/raw.jsonl")
			for name := range material.Files {
				for _, prefix := range []string{"executions/", "record/", "verify/", "material/"} {
					assert.False(t, strings.HasPrefix(name, prefix), name)
				}
				assert.NotContains(t, []string{"review.json", "adoption.json"}, name)
			}
		})
	}
}
