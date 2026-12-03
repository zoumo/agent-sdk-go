package builtin

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuiltinCatalogCoverage(t *testing.T) {
	manifest, _, err := Read()
	require.NoError(t, err)
	require.Len(t, manifest.Coverage, 227)
	codexRequirements := map[string]string{"SDK-CASE-012": "required", "SDK-CASE-042": "optional"}
	availableCore := 0
	unverifiedAdmission := map[string]int{}
	backlog := map[string]int{}
	var availablePi, availableAntigravity []string
	for _, row := range manifest.Coverage {
		caseID, _ := row["caseId"].(string)
		assert.Contains(t, []string{"required", "optional"}, row["requirement"])
		if row["available"] == true {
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
			assert.Equal(t, "optional", row["requirement"])
			assert.Equal(t, "unsupported", row["verification"])
			assert.Equal(t, false, row["available"])
		}
		switch caseID {
		case "SDK-CASE-043", "SDK-CASE-044", "SDK-CASE-045", "SDK-CASE-046", "SDK-CASE-047":
			unverifiedAdmission[caseID]++
			assert.Equal(t, "required", row["requirement"])
			assert.Equal(t, "missing", row["adoption"])
			assert.Equal(t, "unverified", row["verification"])
			assert.Equal(t, false, row["available"])
			assert.NotContains(t, row, "materials")
		}
		if "SDK-CASE-048" <= caseID && caseID <= "SDK-CASE-061" {
			backlog[caseID]++
			assert.Equal(t, "optional", row["requirement"])
			assert.Equal(t, "missing", row["adoption"])
			assert.Contains(t, []string{"unverified", "unsupported"}, row["verification"])
			assert.Equal(t, false, row["available"])
			assert.NotContains(t, row, "materials")
		}
		if requirement, ok := codexRequirements[caseID]; row["provider"] == "codex" && ok {
			assert.Equal(t, requirement, row["requirement"])
			assert.Equal(t, "admitted", row["adoption"])
			assert.Equal(t, "passed", row["verification"])
			assert.Equal(t, true, row["available"])
		}
	}
	assert.Equal(t, map[string]int{
		"SDK-CASE-043": 4, "SDK-CASE-044": 4, "SDK-CASE-045": 4, "SDK-CASE-046": 4, "SDK-CASE-047": 4,
	}, unverifiedAdmission)
	assert.Len(t, backlog, 14)
	for caseID, count := range backlog {
		assert.Equal(t, 4, count, caseID)
	}
	assert.Equal(t, 74, availableCore)
	assert.ElementsMatch(t, []string{
		"SDK-CASE-001", "SDK-CASE-002", "SDK-CASE-003", "SDK-CASE-004", "SDK-CASE-005",
		"SDK-CASE-006", "SDK-CASE-007", "SDK-CASE-008", "SDK-CASE-009", "SDK-CASE-010",
		"SDK-CASE-011", "SDK-CASE-012", "SDK-CASE-013", "SDK-CASE-014", "SDK-CASE-015",
		"SDK-CASE-021", "SDK-CASE-022", "SDK-CASE-023", "SDK-CASE-024", "SDK-CASE-027",
		"SDK-CASE-030", "SDK-CASE-031", "SDK-CASE-039", "SDK-CASE-040",
	}, availableAntigravity)
	assert.ElementsMatch(t, []string{
		"SDK-CASE-001", "SDK-CASE-002", "SDK-CASE-005", "SDK-CASE-013", "SDK-CASE-014",
		"SDK-CASE-021", "SDK-CASE-022", "SDK-CASE-023", "SDK-CASE-024", "SDK-CASE-027",
		"SDK-CASE-030", "SDK-CASE-031", "SDK-CASE-033", "SDK-CASE-036", "SDK-CASE-037",
		"SDK-CASE-038",
	}, availablePi)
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
