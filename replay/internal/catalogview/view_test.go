package catalogview

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/simulationreport"
	"github.com/zoumo/agent-sdk-go/replay/internal/catalog"
	"github.com/zoumo/agent-sdk-go/replay/internal/lifecycle"
)

func TestCatalogNavigation(t *testing.T) {
	snapshot, err := lifecycle.EmbeddedBehaviors()
	require.NoError(t, err)
	page, err := Render(snapshot, Options{})
	require.NoError(t, err)
	for _, goal := range snapshot.Goals {
		assert.Contains(t, page, "### "+goal.Title)
	}
	assert.Contains(t, page, "继续昨天的工作")
	assert.Contains(t, page, "在返回的 Session 中用 StartOrSteer")
	assert.Regexp(t, `(?s)1\. .*\(#case-history.discover-session-metadata\).*2\. .*\(#case-session.resume-with-context\).*3\. .*\(#case-conversation.follow-up\)`, page)
	assert.Greater(t, strings.Count(page, "(#case-session.resume-with-context)"), 1)
	assert.Equal(t, 1, strings.Count(page, `id="case-session.resume-with-context"`))

	filtered, err := Render(snapshot, Options{Query: "045", Provider: "codex"})
	require.NoError(t, err)
	assert.Contains(t, filtered, "config.append-system-instruction-at-open")
	assert.Contains(t, filtered, "config.replace-system-instruction-at-resume")
	assert.Contains(t, filtered, "`passed` / `admitted`")
	assert.Contains(t, filtered, "| 未验证 |")
	assert.NotContains(t, filtered, "| pi |")

	byName, err := Render(snapshot, Options{Query: "按原生顺序读取已保存的主会话消息"})
	require.NoError(t, err)
	assert.Contains(t, byName, "history.read-main-messages")

	byVariant, err := Render(snapshot, Options{Query: "tools.call-external-mcp[streamable-http]"})
	require.NoError(t, err)
	assert.Contains(t, byVariant, "#case-tools.call-external-mcp--streamable-http")
	assert.NotContains(t, byVariant, "#case-tools.call-external-mcp--stdio")
}

func TestCoverageUsesMatchingVersionAndEvidence(t *testing.T) {
	snapshot, err := lifecycle.EmbeddedBehaviors()
	require.NoError(t, err)
	options := Options{Query: "046", Provider: "codex", SDKRevision: snapshot.BaselineRevision}
	report := coverageReport{SchemaVersion: simulationreport.CoverageSchemaVersion}
	report.Contract = simulationreport.Contract{
		Scope: simulationreport.FullMatrix, SDKRevision: options.SDKRevision,
		ContractVersion: snapshot.ContractVersion, AdmissionVersion: snapshot.Admission.Version,
		AdmissionSHA256: snapshot.Admission.SHA256, MaterialManifestSHA256: snapshot.BaselineMaterialManifestSHA256,
	}
	report.Tool.ModuleRevision = options.SDKRevision
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte("test SDK binaries")))
	report.SDK = simulationreport.BuildIdentity{
		DriverSHA256: hash, RunnerSHA256: hash,
		Build: &debug.BuildInfo{Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: options.SDKRevision}, {Key: "vcs.modified", Value: "false"},
		}},
	}
	executions, err := findExecutions(snapshot, Options{})
	require.NoError(t, err)
	target := 0
	for _, run := range executions {
		for provider := range run.Run.Bindings {
			row := coverageRow{BehaviorRef: run.BehaviorRef, Provider: provider}
			if provider == "codex" && run.Run.LegacyCase == "SDK-CASE-046" {
				target = len(report.Cases)
				row = passingRow(t, run)
			}
			report.Cases = append(report.Cases, row)
		}
	}

	for _, tc := range []struct {
		name   string
		change func(*coverageReport)
		status string
	}{
		{"matching report", func(*coverageReport) {}, "通过"},
		{"other commit", func(r *coverageReport) { r.SDKRevision = strings.Repeat("0", 40) }, "未验证"},
		{"other checklist", func(r *coverageReport) { r.AdmissionSHA256 = hash }, "未验证"},
		{"other material snapshot", func(r *coverageReport) { r.MaterialManifestSHA256 = hash }, "未验证"},
		{"dirty SDK build", func(r *coverageReport) {
			r.SDK.Build = &debug.BuildInfo{Settings: []debug.BuildSetting{
				{Key: "vcs.revision", Value: options.SDKRevision}, {Key: "vcs.modified", Value: "true"},
			}}
		}, "未验证"},
		{"single case", func(r *coverageReport) { r.Scope = "single-case" }, "未验证"},
		{"incomplete matrix", func(r *coverageReport) { r.Cases = r.Cases[:len(r.Cases)-1] }, "未验证"},
		{"wrong recording hash", func(r *coverageReport) { r.Cases[target].Material.RecordingSHA256 = hash }, "未验证"},
		{"missing assertion evidence", func(r *coverageReport) { r.Cases[target].Assertions[0].Observations = nil }, "未验证"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scenario := report
			scenario.Cases = slices.Clone(report.Cases)
			scenario.Cases[target].Assertions = slices.Clone(report.Cases[target].Assertions)
			tc.change(&scenario)
			path := filepath.Join(t.TempDir(), "coverage.json")
			raw, err := json.Marshal(scenario)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(path, raw, 0o600))
			options.CoveragePath = path
			page, err := Render(snapshot, options)
			require.NoError(t, err)
			assert.Contains(t, page, "| "+tc.status+" |")
		})
	}
}

func passingRow(t *testing.T, run execution) coverageRow {
	t.Helper()
	row := coverageRow{
		BehaviorRef: run.BehaviorRef, Provider: "codex", CaseID: run.Run.LegacyCase,
		Tier: "admission", Status: "passed", CoverageEligible: true,
		Artifact: "result", RunIDs: []string{"execution"}, MaterialStatus: "available", SimulationStatus: "passed",
	}
	material := run.Run.Bindings[row.Provider].BaselineMaterial
	require.NotNil(t, material)
	row.Material.BehaviorMaterialIdentity = catalog.BehaviorMaterialIdentity{
		ID: "material", PlanSHA256: material.PlanSHA256,
		ManifestSHA256: material.ManifestSHA256, RecordingSHA256: material.RecordingSHA256,
	}
	row.Material.DescriptorSHA256 = material.DescriptorSHA256
	for _, id := range slices.Sorted(maps.Keys(run.Checks)) {
		row.Assertions = append(row.Assertions, coverageAssertion{
			ID: id, Expected: run.Checks[id], Status: "passed",
			Observations: []catalog.BehaviorAssertion{{ID: id, ExecutionID: "execution", Observation: "event"}},
		})
	}
	return row
}
