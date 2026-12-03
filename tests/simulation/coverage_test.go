package simulate

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/replay"
)

func TestAdmissionMatrixMatchesSharedPolicy(t *testing.T) {
	cases, err := replay.CaseCatalog()
	require.NoError(t, err)
	var admission []string
	for _, c := range cases {
		require.ElementsMatch(t, []string{"codex", "claude", "pi", "antigravity"}, slices.Collect(maps.Keys(c.Bindings)), c.ID)
		if c.Tier == "admission" {
			admission = append(admission, c.ID)
		}
	}
	require.Equal(t, []string{
		"SDK-CASE-001", "SDK-CASE-005", "SDK-CASE-006", "SDK-CASE-008", "SDK-CASE-009",
		"SDK-CASE-010", "SDK-CASE-011", "SDK-CASE-021", "SDK-CASE-022", "SDK-CASE-023",
		"SDK-CASE-027", "SDK-CASE-030", "SDK-CASE-031", "SDK-CASE-043", "SDK-CASE-044",
		"SDK-CASE-045", "SDK-CASE-046", "SDK-CASE-047",
	}, admission)
	slots := acceptanceSlots(cases)
	report := newCoverageReport(toolIdentity{}, options{}, cases, slots, nil)
	require.Equal(t, 18, report.Matrix.AdmissionCases)
	require.Equal(t, 72, report.Matrix.AdmissionSlots)
	require.Equal(t, (len(cases)-18)*4, report.Matrix.CapabilitySlots)
}

func TestCoverageSeparatesAdmissionAndCapabilityResults(t *testing.T) {
	for _, tc := range []struct {
		name             string
		admissionBinding string
		admissionStatus  string
		changeCapability func(*coverageRow, *runResult)
		capabilityStatus string
	}{
		{name: "admission replay failure", admissionStatus: "failed", capabilityStatus: "supported"},
		{name: "admission planned", admissionBinding: "planned", admissionStatus: "planned", capabilityStatus: "supported"},
		{name: "admission unsupported", admissionBinding: "unsupported", admissionStatus: "unsupported", capabilityStatus: "supported"},
		{name: "admission unverified", admissionStatus: "unverified", capabilityStatus: "supported"},
		{name: "capability unverified", capabilityStatus: "unverified", changeCapability: func(row *coverageRow, _ *runResult) {
			row.Verification, row.Adoption = "unverified", "missing"
			row.MaterialStatus, row.SimulationStatus = materialStatusNotEvaluated, "unverified"
		}},
		{name: "capability planned", capabilityStatus: "planned", changeCapability: func(row *coverageRow, _ *runResult) {
			row.Binding = "planned"
		}},
		{name: "capability unsupported", capabilityStatus: "unsupported", changeCapability: func(row *coverageRow, _ *runResult) {
			row.Binding = "unsupported"
		}},
		{name: "capability official verification failed", capabilityStatus: "failed", changeCapability: func(row *coverageRow, _ *runResult) {
			row.Verification = "failed"
		}},
		{name: "capability material corrupted", capabilityStatus: "failed", changeCapability: func(_ *coverageRow, run *runResult) {
			run.Material.RecordingSHA256 = "drift"
		}},
		{name: "capability replay consumption incomplete", capabilityStatus: "failed", changeCapability: func(row *coverageRow, _ *runResult) {
			row.ProtocolError = "full consumption not proven"
		}},
		{name: "capability cleanup failed", capabilityStatus: "failed", changeCapability: func(row *coverageRow, _ *runResult) {
			row.CleanupError = "resource root remains"
		}},
		{name: "both pass", capabilityStatus: "supported"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report := coverage{}
			for _, tier := range []string{"admission", "capability"} {
				proof, row, run := verifiedReplayEvidence()
				row.Tier = tier
				if tier == "capability" && tc.changeCapability != nil {
					tc.changeCapability(&row, &run)
				}
				if tier == "admission" {
					if tc.admissionBinding != "" {
						row.Binding = tc.admissionBinding
						row.BindingReason = "explicit provider path gap"
					}
					switch tc.admissionStatus {
					case "failed":
						row.SimulationStatus, row.Error = "failed", "SDK business assertion failed"
					case "unverified":
						row.Verification, row.Adoption = "unverified", "missing"
						row.MaterialStatus, row.SimulationStatus = materialStatusNotEvaluated, "unverified"
					}
				}
				qualifyBuiltinReplay(&row, []runResult{run}, proof)
				row.Status = coverageStatus(row)
				report.Cases = append(report.Cases, row)
			}
			summarizeCoverage(&report)
			require.Equal(t, 1, report.CapabilityCounts[tc.capabilityStatus])
			if tc.admissionStatus == "" {
				require.Empty(t, report.Admission.Blockers)
				require.Equal(t, 1, report.Admission.Passed)
			} else {
				require.Len(t, report.Admission.Blockers, 1)
				blocker := report.Admission.Blockers[0]
				require.Equal(t, tc.admissionStatus, blocker.Status)
				require.NotEmpty(t, blocker.Reason)
			}
		})
	}
}

func verifiedReplayEvidence() (replay.BuiltinCaseEvidence, coverageRow, runResult) {
	proof := replay.BuiltinCaseEvidence{
		Verification: "passed", Adoption: "admitted",
		PlanSHA256: "plan", ManifestSHA256: "manifest", RecordingSHA256: "recording",
	}
	row := coverageRow{
		Provider: "codex", CaseID: "SDK-CASE-001", Binding: "live-selected-path",
		Verification: proof.Verification, Adoption: proof.Adoption,
		MaterialStatus: materialStatusAvailable, SimulationStatus: "passed",
	}
	run := runResult{
		MaterialStatus: materialStatusAvailable,
		Source:         coverageSource{Kind: "case", ID: row.CaseID, Provenance: "official"},
		Material: coverageMaterial{
			Kind: "capture", Provider: row.Provider, CaseID: row.CaseID, Provenance: "official",
			PlanSHA256: proof.PlanSHA256, ManifestSHA256: proof.ManifestSHA256, RecordingSHA256: proof.RecordingSHA256,
		},
	}
	return proof, row, run
}

func TestCoverageRequiresExactBuiltinMaterialIdentity(t *testing.T) {
	proof, base, run := verifiedReplayEvidence()
	require.True(t, matchesBuiltinEvidence(base, run, proof))
	legacy := run
	legacy.Material.Kind, legacy.Material.Provenance = "material", "builtin"
	require.True(t, matchesBuiltinEvidence(base, legacy, proof))

	for _, tc := range []struct {
		name   string
		mutate func(*runResult)
	}{
		{name: "external capture", mutate: func(run *runResult) { run.Source.Kind = "recording" }},
		{name: "outside official template", mutate: func(run *runResult) { run.Source.Provenance = "external" }},
		{name: "synthetic material", mutate: func(run *runResult) { run.Material.Provenance = "synthetic" }},
		{name: "consumer material", mutate: func(run *runResult) { run.Material.Provenance = "consumer" }},
		{name: "provider mismatch", mutate: func(run *runResult) { run.Material.Provider = "claude" }},
		{name: "case mismatch", mutate: func(run *runResult) { run.Material.CaseID = "SDK-CASE-002" }},
		{name: "source case mismatch", mutate: func(run *runResult) { run.Source.ID = "SDK-CASE-002" }},
		{name: "plan hash missing", mutate: func(run *runResult) { run.Material.PlanSHA256 = "" }},
		{name: "manifest hash mismatch", mutate: func(run *runResult) { run.Material.ManifestSHA256 = "other" }},
		{name: "raw hash mismatch", mutate: func(run *runResult) { run.Material.RecordingSHA256 = "other" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := run
			tc.mutate(&run)
			require.False(t, matchesBuiltinEvidence(base, run, proof))
		})
	}
}

func TestCodexSessionCloseRequiresCoreStopEvidence(t *testing.T) {
	proof, row, run := verifiedReplayEvidence()
	row.Tier, row.CaseID = "admission", "SDK-CASE-031"
	run.Source.ID, run.Material.CaseID = row.CaseID, row.CaseID
	legacy := row
	run.Business = json.RawMessage(`{"status":"passed"}`)
	qualifyBuiltinReplay(&legacy, []runResult{run}, proof)
	require.Equal(t, "unverified", coverageStatus(legacy))
	require.Contains(t, legacy.MissingReason, "Core Stop")
	run.Business = json.RawMessage(`{"status":"passed","caseContract":"core-stop"}`)
	qualifyBuiltinReplay(&row, []runResult{run}, proof)
	require.Equal(t, "passed", coverageStatus(row))
}

func TestExternalSelectionUsesMatrixAndPreservesProvenance(t *testing.T) {
	cases, err := replay.CaseCatalog()
	require.NoError(t, err)
	slots := acceptanceSlots(cases)
	root := t.TempDir()
	writeJSONTest(t, filepath.Join(root, "plan.json"), map[string]any{
		"provider": "codex", "caseId": "SDK-CASE-001", "provenance": "synthetic",
	})
	selection, err := selectExternalRecording(root, slots)
	require.NoError(t, err)
	require.Equal(t, "codex", selection.slot.Provider)
	require.Equal(t, "SDK-CASE-001", selection.slot.CaseID)
	require.Equal(t, "synthetic", selection.provenance)

	writeJSONTest(t, filepath.Join(root, "plan.json"), map[string]any{
		"provider": "codex", "caseId": "custom-structured", "provenance": "synthetic",
	})
	_, err = selectExternalRecording(root, slots)
	require.ErrorContains(t, err, "absent from the acceptance matrix")

	require.NoError(t, os.WriteFile(filepath.Join(root, "plan.json"), []byte("{"), 0o600))
	_, err = selectExternalRecording(root, slots)
	require.ErrorContains(t, err, "external recording plan")
}

func TestGatePreparedSessionsAreConcurrentAndAlwaysCleaned(t *testing.T) {
	var b []byte
	var runtimeRoot string
	output, err := withSimulationOutput("", t.TempDir(), func(runtimeOutput string) error {
		runtimeRoot = filepath.Dir(runtimeOutput)
		cmd := simulationCommand(t.Context(), "--gate", "--jobs", "4", "--output", runtimeOutput, "--driver", driverBinary)
		var commandErr error
		b, commandErr = cmd.CombinedOutput()
		return commandErr
	})
	var report coverage
	require.NoError(t, readJSON(filepath.Join(output, "coverage.json"), &report))
	require.NoDirExists(t, runtimeRoot)
	cases, catalogErr := replay.CaseCatalog()
	require.NoError(t, catalogErr)
	evidence, catalogErr := replay.BuiltinEvidence()
	require.NoError(t, catalogErr)
	expected := map[string]string{}
	for _, slot := range acceptanceSlots(cases) {
		if slot.Tier != "admission" {
			continue
		}
		key := slot.Provider + "/" + slot.CaseID
		proof := evidence[key]
		switch {
		case slot.Binding == "planned" || slot.Binding == "unsupported":
			expected[key] = slot.Binding
		case proof.Verification == "failed":
			expected[key] = "failed"
		case proof.Verification != "passed" || proof.Adoption != "admitted":
			expected[key] = "unverified"
		case key == "codex/SDK-CASE-031" && coverageRowByKey(t, report, key).CoverageNote != "":
			expected[key] = "unverified"
		}
	}
	if len(expected) > 0 {
		require.Error(t, err, string(b))
	} else {
		require.NoError(t, err, string(b))
	}
	require.Equal(t, coverageSchemaVersion, report.SchemaVersion)
	require.Equal(t, coverageMatrix{
		Cases: len(cases), Slots: len(cases) * 4, AdmissionCases: 18, AdmissionSlots: 72, CapabilitySlots: (len(cases) - 18) * 4,
	}, report.Matrix)
	require.Len(t, report.Cases, report.Matrix.Slots)
	blockers := map[string]string{}
	for _, blocker := range report.Admission.Blockers {
		key := blocker.Provider + "/" + blocker.CaseID
		require.NotContains(t, blockers, key)
		blockers[key] = blocker.Status
		require.NotEmpty(t, blocker.Reason, key)
		require.Contains(t, string(b), blocker.Error())
	}
	require.Equal(t, expected, blockers, string(b))
	require.Equal(t, report.Matrix.AdmissionSlots-len(expected), report.Admission.Passed)
	for _, row := range report.Cases {
		require.Empty(t, row.CleanupError, "%s/%s", row.Provider, row.CaseID)
		if row.MaterialStatus == materialStatusUnavailable {
			require.Equal(t, "unverified", row.SimulationStatus)
			require.False(t, row.CoverageEligible)
			require.NotEmpty(t, row.MissingReason)
		}
		for _, policy := range []string{"preserve", "suppress"} {
			require.NoDirExists(t, filepath.Join(output, row.Provider+"-"+row.CaseID, policy, "session"))
		}
	}
	require.Equal(t, report.Matrix.Slots, report.Counts["passed"]+report.Counts["failed"]+report.Counts["unverified"])
	for _, key := range []string{
		"codex/SDK-CASE-012", "codex/SDK-CASE-037", "codex/SDK-CASE-038",
		"codex/SDK-CASE-039", "codex/SDK-CASE-040", "codex/SDK-CASE-041",
		"claude/SDK-CASE-037", "claude/SDK-CASE-038",
	} {
		row := coverageRowByKey(t, report, key)
		require.Equal(t, "passed", row.SimulationStatus, "%s: %s", key, row.Error)
		require.Equal(t, materialStatusAvailable, row.MaterialStatus, key)
		require.Equal(t, "official", row.Source.Provenance, key)
		require.Equal(t, "official", row.Material.Provenance, key)
		require.True(t, row.CoverageEligible, key)
	}
}

func TestGateSyntheticRecordingLeavesCoverageUnverified(t *testing.T) {
	source := gateRecordingCapture(t)
	output := filepath.Join(t.TempDir(), "gate")
	cmd := simulationCommand(t.Context(),
		"--gate", "--recording", source, "--jobs", "4",
		"--output", output, "--driver", driverBinary)
	b, err := cmd.CombinedOutput()
	require.Error(t, err, string(b))

	var report coverage
	require.NoError(t, readJSON(filepath.Join(output, "coverage.json"), &report))
	require.Len(t, report.Cases, report.Matrix.Slots)
	require.Equal(t, map[string]int{"passed": 1, "unverified": report.Matrix.Slots - 1}, report.Counts)
	require.Len(t, report.Admission.Blockers, 72)
	require.NotNil(t, report.Selection)
	require.Equal(t, "synthetic", report.Selection.Provenance)

	selected := coverageRowByKey(t, report, "codex/SDK-CASE-001")
	require.Equal(t, "passed", selected.SimulationStatus)
	require.False(t, selected.CoverageEligible)
	require.Equal(t, "synthetic", selected.Source.SelectedProvenance)
	require.Equal(t, "external", selected.Source.Provenance)
	require.Equal(t, "external", selected.Material.Provenance)
	require.Empty(t, selected.CleanupError)
	require.Len(t, selected.SessionIDs, 1)
	require.NoDirExists(t, filepath.Join(output, "codex-SDK-CASE-001", "preserve", "session", "root"))

	other := coverageRowByKey(t, report, "claude/SDK-CASE-036")
	require.Equal(t, "unverified", other.SimulationStatus)
	require.Equal(t, materialStatusNotEvaluated, other.MaterialStatus)
	require.False(t, other.CoverageEligible)
}

func TestClaudeRemoteWithoutCurrentMaterialIsUnavailable(t *testing.T) {
	output := filepath.Join(t.TempDir(), "run")
	cmd := simulationCommand(t.Context(),
		"--provider", "claude", "--case", "SDK-CASE-032",
		"--output", output, "--driver", driverBinary)
	b, err := cmd.CombinedOutput()
	require.Error(t, err, string(b))
	require.Contains(t, string(b), "fixture has no current recording")

	var result summary
	require.NoError(t, readJSON(filepath.Join(output, "summary.json"), &result))
	require.Len(t, result.Runs, 1)
	run := result.Runs[0]
	require.Equal(t, materialStatusUnavailable, run.MaterialStatus)
	require.Empty(t, run.MaterialError)
	require.Empty(t, run.CleanupError)
}

func TestGateCancellationCleansSelectedSession(t *testing.T) {
	source := gateRecordingCapture(t)
	output := filepath.Join(t.TempDir(), "gate")
	host := filepath.Join(t.TempDir(), "idle-host")
	hostReady := filepath.Join(t.TempDir(), "host-ready")
	require.NoError(t, os.WriteFile(host,
		[]byte("#!/bin/sh\nprintf ready > "+quote(hostReady)+"\nsleep 60\n"), 0o700))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := simulationCommand(ctx,
		"--gate", "--recording", source, "--output", output, "--driver", host)
	require.NoError(t, cmd.Start())
	require.Eventually(t, func() bool {
		_, err := os.Stat(hostReady)
		return err == nil
	}, 10*time.Second, 10*time.Millisecond)

	prepared, err := readPreparedSession(filepath.Join(output, "codex-SDK-CASE-001", "preserve", "session"))
	require.NoError(t, err)
	require.NoError(t, cmd.Process.Signal(os.Interrupt))
	require.Error(t, cmd.Wait())
	require.NoError(t, ctx.Err())
	require.NoDirExists(t, prepared.ResourceRoot)

	evidence := readSessionEvidence(t, filepath.Join(output, "codex-SDK-CASE-001", "preserve", "evidence.json"))
	require.Equal(t, "abandoned", evidence.Status)

	var report coverage
	require.NoError(t, readJSON(filepath.Join(output, "coverage.json"), &report))
	require.Equal(t, map[string]int{"failed": 1, "unverified": report.Matrix.Slots - 1}, report.Counts)
	selected := coverageRowByKey(t, report, "codex/SDK-CASE-001")
	require.Equal(t, "failed", selected.SimulationStatus)
	require.Empty(t, selected.CleanupError)
}

func gateRecordingCapture(t *testing.T) string {
	t.Helper()
	source := controlledCapture(t)
	var plan map[string]any
	require.NoError(t, readJSON(filepath.Join(source, "plan.json"), &plan))
	plan["caseId"] = "SDK-CASE-001"
	plan["driverProfile"] = "structured-input"
	writeJSONTest(t, filepath.Join(source, "plan.json"), plan)
	refreshSyntheticBinding(t, source)
	return source
}

func coverageRowByKey(t *testing.T, report coverage, key string) coverageRow {
	t.Helper()
	for _, row := range report.Cases {
		if row.Provider+"/"+row.CaseID == key {
			return row
		}
	}
	require.FailNow(t, "coverage row not found", key)
	return coverageRow{}
}

func TestGateRejectsExternalSelectionOutsideMatrixWithoutPreparing(t *testing.T) {
	source := controlledCapture(t)
	output := filepath.Join(t.TempDir(), "gate")
	cmd := simulationCommand(t.Context(),
		"--gate", "--recording", source, "--output", output, "--driver", driverBinary)
	b, err := cmd.CombinedOutput()
	require.Error(t, err, string(b))
	require.Contains(t, string(b), "absent from the acceptance matrix")
	require.NoDirExists(t, filepath.Join(output, "codex-sdk-synthetic-codex"))
}
