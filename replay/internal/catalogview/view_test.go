package catalogview

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/simulationreport"
	"github.com/zoumo/agent-sdk-go/replay/data"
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
	report.Matrix = expectedCoverageMatrix(snapshot)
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
			if provider == "codex" && run.Run.MaterialID == "SDK-CASE-046" {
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
		{"orphan waiver", func(r *coverageReport) {
			r.Cases[target].Assertions[0].Waiver = json.RawMessage(mustJSON(t, snapshot.Admission.Waivers[0]))
		}, "未验证"},
		{"cleanup error", func(r *coverageReport) { r.Cases[target].CleanupError = "failed" }, "未验证"},
		{"execution error", func(r *coverageReport) { r.Cases[target].Error = "failed" }, "未验证"},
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

func TestCatalogShowsVersionedAdmissionWaiver(t *testing.T) {
	snapshot, err := lifecycle.EmbeddedBehaviors()
	require.NoError(t, err)
	page, err := Render(snapshot, Options{Query: "065", Provider: "antigravity"})
	require.NoError(t, err)
	assert.Contains(t, page, "### 已知问题豁免")
	assert.Contains(t, page, "b463cf9b")
	assert.Contains(t, page, "升级或变更 ACP 路径时重验")
	assert.Contains(t, page, "| 未验证 |")
	assert.NotContains(t, page, "| 已豁免 |")
	assert.NotContains(t, page, "| 通过 |")

	options := Options{Query: "065", Provider: "antigravity", SDKRevision: snapshot.BaselineRevision}
	path := writeCoverageReport(t, waivedCoverageReport(t, snapshot, options.SDKRevision, nil))
	options.CoveragePath = path
	page, err = Render(snapshot, options)
	require.NoError(t, err)
	assert.Contains(t, page, "| 已豁免 |")
	assert.Contains(t, page, "antigravity 1.6.1 已知问题；未产生当前 SDK 执行证据")
	assert.NotContains(t, page, "| 通过 |")

	for _, tc := range []struct {
		name string
		edit func(*coverageRow)
	}{
		{"replay verified", func(row *coverageRow) { row.ReplayVerified = true }},
		{"coverage eligible", func(row *coverageRow) { row.CoverageEligible = true }},
		{"simulation passed", func(row *coverageRow) { row.SimulationStatus = "passed" }},
		{"material available", func(row *coverageRow) { row.MaterialStatus = "available" }},
		{"artifact", func(row *coverageRow) { row.Artifact = "result" }},
		{"run id", func(row *coverageRow) { row.RunIDs = []string{"run"} }},
		{"session id", func(row *coverageRow) { row.SessionIDs = []string{"session"} }},
		{"observation", func(row *coverageRow) {
			row.Assertions[0].Observations = []catalog.BehaviorAssertion{{ID: "execution-failure", ExecutionID: "run", Observation: "failure"}}
		}},
		{"error", func(row *coverageRow) { row.Error = "failure" }},
		{"source", func(row *coverageRow) { row.Source = json.RawMessage(`{"kind":"fixture"}`) }},
		{"coverage note", func(row *coverageRow) { row.CoverageNote = "external recording" }},
		{"official material", func(row *coverageRow) { row.OfficialMaterial = json.RawMessage(`{"id":"material"}`) }},
		{"material identity", func(row *coverageRow) { row.Material.ID = "candidate" }},
		{"material kind", func(row *coverageRow) { row.Material.Kind = "recording" }},
		{"material action", func(row *coverageRow) { row.Material.Action = "candidate" }},
		{"material provider", func(row *coverageRow) { row.Material.Provider = "antigravity" }},
		{"material case", func(row *coverageRow) { row.Material.CaseID = "SDK-CASE-065" }},
		{"material provenance", func(row *coverageRow) { row.Material.Provenance = "local" }},
		{"material connection", func(row *coverageRow) { row.Material.Connections = []string{"main"} }},
		{"verification passed", func(row *coverageRow) { row.Verification = "passed" }},
		{"wrong waiver version", func(row *coverageRow) {
			var waiver catalog.AdmissionWaiver
			require.NoError(t, json.Unmarshal(row.Assertions[0].Waiver, &waiver))
			waiver.AgentVersion = "1.6.2"
			row.Assertions[0].Waiver = json.RawMessage(mustJSON(t, waiver))
		}},
		{"unknown waiver field", func(row *coverageRow) {
			var fields map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(row.Assertions[0].Waiver, &fields))
			fields["unexpected"] = json.RawMessage(`true`)
			row.Assertions[0].Waiver = json.RawMessage(mustJSON(t, fields))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeCoverageReport(t, waivedCoverageReport(t, snapshot, options.SDKRevision, tc.edit))
			options.CoveragePath = path
			page, err := Render(snapshot, options)
			require.NoError(t, err)
			assert.Contains(t, page, "| 未验证 |")
			assert.NotContains(t, page, "| 已豁免 |")
			assert.NotContains(t, page, "| 通过 |")
		})
	}
	t.Run("summary counts do not authorize an invalid waiver", func(t *testing.T) {
		report := waivedCoverageReport(t, snapshot, options.SDKRevision, func(row *coverageRow) {
			row.SimulationStatus = "passed"
		})
		raw := mustJSON(t, report)
		var document map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(raw, &document))
		document["admission"] = json.RawMessage(`{"status":"passed","waived":1,"assertionsWaived":1}`)
		path := filepath.Join(t.TempDir(), "coverage.json")
		require.NoError(t, os.WriteFile(path, mustJSON(t, document), 0o600))
		options.CoveragePath = path
		page, err := Render(snapshot, options)
		require.NoError(t, err)
		assert.Contains(t, page, "| 未验证 |")
		assert.NotContains(t, page, "| 已豁免 |")
		assert.NotContains(t, page, "| 通过 |")
	})
	t.Run("required assertion count mismatch", func(t *testing.T) {
		report := waivedCoverageReport(t, snapshot, options.SDKRevision, nil)
		report.Matrix.AdmissionAssertions--
		options.CoveragePath = writeCoverageReport(t, report)
		page, err := Render(snapshot, options)
		require.NoError(t, err)
		assert.Contains(t, page, "报告的矩阵计数与当前目录不匹配")
		assert.Contains(t, page, "| 未验证 |")
		assert.NotContains(t, page, "| 已豁免 |")
		assert.NotContains(t, page, "| 通过 |")
	})

	t.Run("removed policy", func(t *testing.T) {
		withoutWaiver := *snapshot
		withoutWaiver.Admission = snapshot.Admission
		withoutWaiver.Admission.Waivers = nil
		policyOptions := options
		policyOptions.CoveragePath = writeCoverageReport(t, waivedCoverageReport(t, snapshot, options.SDKRevision, nil))
		page, err := Render(&withoutWaiver, policyOptions)
		require.NoError(t, err)
		assert.Contains(t, page, "| 未验证 |")
		assert.NotContains(t, page, "| 已豁免 |")
		assert.NotContains(t, page, "| 通过 |")
	})
}

func TestCatalogShowsMaterialBackedAssertionWaiverOnlyWithReplay(t *testing.T) {
	snapshot := partialWaiverSnapshot(t)
	waiver := partialWaiverFor(t, snapshot)
	options := Options{Query: "044", Provider: "antigravity", SDKRevision: snapshot.BaselineRevision}

	report := partialWaivedCoverageReport(t, snapshot, options.SDKRevision, nil)
	options.CoveragePath = writeCoverageReport(t, report)
	page, err := Render(snapshot, options)
	require.NoError(t, err)
	assert.Contains(t, page, "| 已豁免 |")
	assert.Contains(t, page, "其余 8 个断言由当前严格回放通过")
	assert.NotContains(t, page, "| 通过 |")

	for _, tc := range []struct {
		name string
		edit func(*coverageRow)
	}{
		{"missing replay", func(row *coverageRow) {
			row.ReplayVerified = false
			row.Verification = "unverified"
			row.Adoption = "missing"
			row.SimulationStatus = "unverified"
			row.MaterialStatus = "not-evaluated"
			row.Artifact = ""
			row.Output = ""
			row.RunIDs = nil
			row.SessionIDs = nil
			row.Source = nil
			row.Material = coverageMaterial{}
		}},
		{"missing artifact", func(row *coverageRow) { row.Artifact = "" }},
		{"missing run", func(row *coverageRow) { row.RunIDs = nil }},
		{"coverage marked complete", func(row *coverageRow) { row.CoverageEligible = true }},
		{"changed material", func(row *coverageRow) { row.Material.RecordingSHA256 = strings.Repeat("0", 64) }},
		{"changed descriptor", func(row *coverageRow) { row.Material.DescriptorSHA256 = strings.Repeat("0", 64) }},
		{"missing passed observation", func(row *coverageRow) {
			row.Assertions[0].Observations = nil
		}},
		{"observation from another execution", func(row *coverageRow) {
			row.Assertions[0].Observations[0].ExecutionID = "other"
		}},
		{"waived assertion passed", func(row *coverageRow) {
			target := coverageAssertionFor(row, "resume-effort")
			require.NotNil(t, target)
			target.Status = "passed"
		}},
		{"waived assertion observation", func(row *coverageRow) {
			target := coverageAssertionFor(row, "resume-effort")
			require.NotNil(t, target)
			target.Observations = []catalog.BehaviorAssertion{{
				ID: "resume-effort", ExecutionID: "execution", Observation: "invented",
			}}
		}},
		{"orphan passing waiver", func(row *coverageRow) {
			target := coverageAssertionFor(row, "resume-effort")
			require.NotNil(t, target)
			row.Assertions[0].Waiver = target.Waiver
		}},
		{"wrong waiver version", func(row *coverageRow) {
			target := coverageAssertionFor(row, "resume-effort")
			require.NotNil(t, target)
			changed := waiver
			changed.AgentVersion = "1.6.2"
			target.Waiver = json.RawMessage(mustJSON(t, changed))
		}},
		{"simulation error", func(row *coverageRow) { row.Error = "failed" }},
		{"material error", func(row *coverageRow) { row.MaterialError = "failed" }},
		{"protocol error", func(row *coverageRow) { row.ProtocolError = "failed" }},
		{"bridge error", func(row *coverageRow) { row.BridgeError = "failed" }},
		{"cleanup error", func(row *coverageRow) { row.CleanupError = "failed" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeCoverageReport(t, partialWaivedCoverageReport(t, snapshot, options.SDKRevision, tc.edit))
			options.CoveragePath = path
			page, err := Render(snapshot, options)
			require.NoError(t, err)
			assert.Contains(t, page, "| 未验证 |")
			assert.NotContains(t, page, "| 已豁免 |")
			assert.NotContains(t, page, "| 通过 |")
		})
	}
}

func TestCatalogRejectsMutatedPinnedWaiverMaterial(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*catalog.BehaviorMaterial)
	}{
		{"path", func(material *catalog.BehaviorMaterial) {
			material.Path = "antigravity/SDK-US-001/SDK-CASE-044/replacement"
		}},
		{"descriptor", func(material *catalog.BehaviorMaterial) {
			material.DescriptorSHA256 = strings.Repeat("a", 64)
		}},
		{"plan", func(material *catalog.BehaviorMaterial) {
			material.PlanSHA256 = strings.Repeat("b", 64)
		}},
		{"manifest", func(material *catalog.BehaviorMaterial) {
			material.ManifestSHA256 = strings.Repeat("c", 64)
		}},
		{"recording", func(material *catalog.BehaviorMaterial) {
			material.RecordingSHA256 = strings.Repeat("d", 64)
		}},
		{"qualification", func(material *catalog.BehaviorMaterial) {
			material.Qualification.QualifiedAt = "2026-12-20T09:08:42.643648Z"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot := partialWaiverSnapshot(t)
			mutation := false
			for i := range snapshot.Cases {
				for j := range snapshot.Cases[i].Executions {
					execution := &snapshot.Cases[i].Executions[j]
					binding, ok := execution.Bindings["antigravity"]
					if execution.MaterialID != "SDK-CASE-044" || !ok || binding.BaselineMaterial == nil {
						continue
					}
					material := *binding.BaselineMaterial
					tc.edit(&material)
					binding.BaselineMaterial = &material
					execution.Bindings["antigravity"] = binding
					mutation = true
				}
			}
			require.True(t, mutation)

			options := Options{Query: "044", Provider: "antigravity", SDKRevision: snapshot.BaselineRevision}
			options.CoveragePath = writeCoverageReport(t, partialWaivedCoverageReport(t, snapshot, options.SDKRevision, nil))
			page, err := Render(snapshot, options)
			require.NoError(t, err)
			assert.Contains(t, page, "| 未验证 |")
			assert.NotContains(t, page, "| 已豁免 |")
			assert.NotContains(t, page, "| 通过 |")
		})
	}
}

func partialWaivedCoverageReport(t *testing.T, snapshot *catalog.BehaviorSnapshot, revision string, edit func(*coverageRow)) coverageReport {
	t.Helper()
	report := coverageReport{SchemaVersion: simulationreport.CoverageSchemaVersion}
	report.Matrix = expectedCoverageMatrix(snapshot)
	report.Contract = simulationreport.Contract{
		Scope: simulationreport.FullMatrix, SDKRevision: revision,
		ContractVersion: snapshot.ContractVersion, AdmissionVersion: snapshot.Admission.Version,
		AdmissionSHA256: snapshot.Admission.SHA256, MaterialManifestSHA256: snapshot.BaselineMaterialManifestSHA256,
	}
	report.Tool.ModuleRevision = revision
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte("test SDK binaries")))
	report.SDK = simulationreport.BuildIdentity{
		DriverSHA256: hash, RunnerSHA256: hash,
		Build: &debug.BuildInfo{Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: revision}, {Key: "vcs.modified", Value: "false"},
		}},
	}
	executions, err := findExecutions(snapshot, Options{})
	require.NoError(t, err)
	for _, run := range executions {
		for provider := range run.Run.Bindings {
			row := coverageRow{BehaviorRef: run.BehaviorRef, Provider: provider}
			if provider == "antigravity" && run.Run.MaterialID == "SDK-CASE-044" {
				row = partialWaivedRow(t, run, partialWaiverFor(t, snapshot))
				if edit != nil {
					edit(&row)
				}
			}
			report.Cases = append(report.Cases, row)
		}
	}
	return report
}

func partialWaiverFor(t *testing.T, snapshot *catalog.BehaviorSnapshot) catalog.AdmissionWaiver {
	t.Helper()
	for _, waiver := range snapshot.Admission.Waivers {
		if waiver.Provider == "antigravity" && waiver.Case == "session.resume-with-context" && waiver.Assertion == "resume-effort" {
			return waiver
		}
	}
	require.FailNow(t, "partial waiver not found")
	return catalog.AdmissionWaiver{}
}

type admissionOverlayFS struct {
	fs.FS
	data []byte
}

func (f admissionOverlayFS) Open(name string) (fs.File, error) {
	if name == catalog.AdmissionFile {
		return fstest.MapFS{catalog.AdmissionFile: {Data: f.data}}.Open(name)
	}
	return f.FS.Open(name)
}

func partialWaiverSnapshot(t *testing.T) *catalog.BehaviorSnapshot {
	t.Helper()
	current, err := lifecycle.EmbeddedBehaviors()
	require.NoError(t, err)
	selected, err := current.Resolve("antigravity", "session.resume-with-context", "")
	require.NoError(t, err)
	material := selected.Binding.BaselineMaterial
	require.NotNil(t, material)

	raw, err := fs.ReadFile(data.Behavior(), catalog.AdmissionFile)
	require.NoError(t, err)
	var manifest map[string]any
	require.NoError(t, json.Unmarshal(raw, &manifest))
	manifest["waivers"] = append(manifest["waivers"].([]any), map[string]any{
		"provider": "antigravity", "case": "session.resume-with-context", "variant": "",
		"assertion": "resume-effort", "agentVersion": "1.6.1",
		"reason":     "current SDK evidence does not yet prove the material-backed resume effort receipt",
		"evidence":   "strict siblings pass while the retained material omits the resume-effort observation",
		"revokeWhen": "adopt material with a qualified resume-effort receipt",
	})
	manifest["waiverMaterials"] = append(manifest["waiverMaterials"].([]any), map[string]any{
		"provider": "antigravity", "case": "session.resume-with-context", "variant": "", "assertion": "resume-effort",
		"material": map[string]any{
			"materialId": material.MaterialID, "path": material.Path,
			"descriptorSHA256": material.DescriptorSHA256, "planSHA256": material.PlanSHA256,
			"manifestSHA256": material.ManifestSHA256, "recordingSHA256": material.RecordingSHA256,
			"verification": material.Verification, "adoption": material.Adoption,
			"qualification": map[string]any{
				"method": material.Qualification.Method, "qualifiedAt": material.Qualification.QualifiedAt,
			},
		},
	})
	encoded, err := json.Marshal(manifest)
	require.NoError(t, err)
	snapshot, err := catalog.ReadBehaviors(admissionOverlayFS{FS: data.Behavior(), data: encoded}, []string{"codex", "claude", "pi", "antigravity"}, []catalog.BehaviorMaterial{*material})
	require.NoError(t, err)
	return snapshot
}

func partialWaivedRow(t *testing.T, run execution, waiver catalog.AdmissionWaiver) coverageRow {
	t.Helper()
	binding := run.Run.Bindings["antigravity"]
	require.NotNil(t, binding.BaselineMaterial)
	material := binding.BaselineMaterial
	row := coverageRow{
		BehaviorRef: run.BehaviorRef, Provider: "antigravity", CaseID: run.Run.MaterialID,
		Tier: "admission", Committed: true, Binding: binding.Mode, Status: "waived",
		ReplayVerified: true, Verification: "passed", Adoption: "admitted",
		SimulationStatus: "passed", MaterialStatus: "available",
		Artifact: "result", Output: "result", RunIDs: []string{"execution"}, SessionIDs: []string{"session"},
		Material: coverageMaterial{
			BehaviorMaterialIdentity: catalog.BehaviorMaterialIdentity{
				ID: material.MaterialID, PlanSHA256: material.PlanSHA256,
				ManifestSHA256: material.ManifestSHA256, RecordingSHA256: material.RecordingSHA256,
			},
			DescriptorSHA256: material.DescriptorSHA256,
		},
	}
	for _, id := range slices.Sorted(maps.Keys(run.Checks)) {
		assertion := coverageAssertion{ID: id, Expected: run.Checks[id], Status: "passed"}
		if id == waiver.Assertion {
			assertion.Status = "waived"
			assertion.Reason = waiver.Reason
			assertion.Waiver = json.RawMessage(mustJSON(t, waiver))
		} else {
			assertion.Observations = []catalog.BehaviorAssertion{{ID: id, ExecutionID: "execution", Observation: "event"}}
		}
		row.Assertions = append(row.Assertions, assertion)
	}
	return row
}

func coverageAssertionFor(row *coverageRow, id string) *coverageAssertion {
	for i := range row.Assertions {
		if row.Assertions[i].ID == id {
			return &row.Assertions[i]
		}
	}
	return nil
}

func waivedCoverageReport(t *testing.T, snapshot *catalog.BehaviorSnapshot, revision string, edit func(*coverageRow)) coverageReport {
	t.Helper()
	report := coverageReport{SchemaVersion: simulationreport.CoverageSchemaVersion}
	report.Matrix = expectedCoverageMatrix(snapshot)
	report.Contract = simulationreport.Contract{
		Scope: simulationreport.FullMatrix, SDKRevision: revision,
		ContractVersion: snapshot.ContractVersion, AdmissionVersion: snapshot.Admission.Version,
		AdmissionSHA256: snapshot.Admission.SHA256, MaterialManifestSHA256: snapshot.BaselineMaterialManifestSHA256,
	}
	report.Tool.ModuleRevision = revision
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte("test SDK binaries")))
	report.SDK = simulationreport.BuildIdentity{
		DriverSHA256: hash, RunnerSHA256: hash,
		Build: &debug.BuildInfo{Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: revision}, {Key: "vcs.modified", Value: "false"},
		}},
	}
	executions, err := findExecutions(snapshot, Options{})
	require.NoError(t, err)
	for _, run := range executions {
		for provider := range run.Run.Bindings {
			row := coverageRow{BehaviorRef: run.BehaviorRef, Provider: provider}
			if provider == "antigravity" && run.Run.MaterialID == "SDK-CASE-065" {
				row = waivedRow(t, run)
				if edit != nil {
					edit(&row)
				}
			}
			report.Cases = append(report.Cases, row)
		}
	}
	return report
}

func waivedRow(t *testing.T, run execution) coverageRow {
	t.Helper()
	waiver := catalog.AdmissionWaiver{
		Provider: "antigravity", BehaviorRef: catalog.BehaviorRef{Case: "session.execution-failure"},
		Assertion: "execution-failure", AgentVersion: "1.6.1",
		Reason:     "agy ACP 将已启动主轮的上游模型错误作为普通文本返回，最终响应为 end_turn，SDK 未收到结构化错误。",
		Evidence:   "agy 1.6.1 ACP，SDK b463cf9b。主轮 read_file 完成后上游 HTTP 400，原生 end_turn、SDK idle 且 Error=nil，同连接 ListSessions 成功。成功对照可复述相同警告。",
		RevokeWhen: "升级或变更 ACP 路径时重验。可交付同一主轮的原生明确失败、SDK 错误和结束时移除此条，恢复严格实证验收。",
	}
	return coverageRow{
		BehaviorRef: run.BehaviorRef, Provider: "antigravity", CaseID: run.Run.MaterialID,
		Tier: "admission", Committed: true, Binding: "planned", Status: "waived",
		Verification: "unverified", Adoption: "missing", SimulationStatus: "unverified",
		MaterialStatus: "not-evaluated", Source: json.RawMessage(`{}`),
		Assertions: []coverageAssertion{{
			ID: "execution-failure", Expected: run.Checks["execution-failure"], Status: "waived",
			Waiver: json.RawMessage(mustJSON(t, waiver)),
		}},
	}
}

func writeCoverageReport(t *testing.T, report coverageReport) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "coverage.json")
	require.NoError(t, os.WriteFile(path, mustJSON(t, report), 0o600))
	return path
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	require.NoError(t, err)
	return raw
}

func passingRow(t *testing.T, run execution) coverageRow {
	t.Helper()
	row := coverageRow{
		BehaviorRef: run.BehaviorRef, Provider: "codex", CaseID: run.Run.MaterialID,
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
