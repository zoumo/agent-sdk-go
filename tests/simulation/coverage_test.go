package simulate

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/replay"
)

func TestAdmissionMatrixMatchesSharedPolicy(t *testing.T) {
	catalog, err := replay.BehaviorCatalog()
	require.NoError(t, err)
	slots, err := acceptanceSlots(catalog)
	require.NoError(t, err)
	report := newCoverageReport(toolIdentity{}, options{}, catalog, slots, nil)
	require.Positive(t, report.Matrix.AdmissionCases)
	require.Equal(t, len(catalog.Admission.Items), report.Matrix.AdmissionSlots)
	require.Greater(t, report.Matrix.AdmissionAssertions, report.Matrix.AdmissionSlots)
	require.Positive(t, report.Matrix.CapabilitySlots)
	require.Equal(t, catalog.Admission.Version, report.AdmissionVersion)
	require.Equal(t, catalog.Admission.SHA256, report.AdmissionSHA256)
	for i, item := range catalog.Admission.Items {
		require.Equal(t, item.Provider, slots[i].Provider)
		require.Equal(t, item.BehaviorRef, slots[i].BehaviorRef)
		require.NotEmpty(t, slots[i].Assertions)
	}
	catalog.Admission.Items = append(catalog.Admission.Items, catalog.Admission.Items[0])
	_, err = acceptanceSlots(catalog)
	require.ErrorContains(t, err, "duplicate admission item")
}

func TestCoverageSeparatesAdmissionAndCapabilityResults(t *testing.T) {
	report := coverage{
		reportContract: reportContract{Scope: scopeFullMatrix},
		Matrix:         coverageMatrix{AdmissionSlots: 1, AdmissionAssertions: 2},
		Cases: []coverageRow{
			{Tier: "admission", Status: "unverified", Assertions: []coverageAssertion{
				{ID: "tool-call", Status: "passed"}, {ID: "tool-result", Status: "unverified", Reason: "missing observation"},
			}},
			{Tier: "capability", Status: "supported", Assertions: []coverageAssertion{{ID: "example", Status: "passed"}}},
		},
	}
	summarizeCoverage(&report)
	require.Equal(t, "blocked", report.Admission.Status)
	require.Zero(t, report.Admission.Passed)
	require.Equal(t, 1, report.Admission.AssertionsPassed)
	require.Equal(t, 1, report.CapabilityCounts["supported"])
	require.Len(t, report.Admission.Blockers, 1)
	require.Equal(t, "tool-result", report.Admission.Blockers[0].Assertion)

	report.Cases[0].Status = "passed"
	report.Cases[0].Assertions[1].Status = "passed"
	summarizeCoverage(&report)
	require.Equal(t, "passed", report.Admission.Status)
	require.Equal(t, 1, report.Admission.Passed)
	require.Equal(t, 2, report.Admission.AssertionsPassed)
	require.Empty(t, report.Admission.Blockers)
}

func TestCoverageRequiresExactBuiltinMaterialIdentity(t *testing.T) {
	catalog, err := replay.BehaviorCatalog()
	require.NoError(t, err)
	selected, err := catalog.Resolve("codex", "tools.call-external-mcp", "stdio")
	require.NoError(t, err)
	proof, err := replay.BuiltinBehaviorEvidence(selected.Provider, selected.BehaviorRef)
	require.NoError(t, err)
	slot := coverageSlot{BehaviorSelection: selected, Tier: "admission"}
	run := runResult{
		MaterialStatus: materialStatusAvailable,
		Source: coverageSource{
			Kind: "case", ID: slot.Binding.MaterialID, SHA256: digest([]byte("official source")),
			Provenance: "official", DriverProfile: slot.Binding.DriverProfile,
		},
		Material: coverageMaterial{
			ID: digest([]byte("executed material")), Kind: "capture", Provider: slot.Provider,
			CaseID: slot.Binding.MaterialID, Provenance: "official",
			Connections:      append([]string(nil), slot.Binding.Connections...),
			DescriptorSHA256: selected.Binding.BaselineMaterial.DescriptorSHA256,
			PlanSHA256:       proof.PlanSHA256, ManifestSHA256: proof.ManifestSHA256, RecordingSHA256: proof.RecordingSHA256,
		},
	}
	require.True(t, matchesBuiltinEvidence(slot, run, proof))
	legacy := run
	legacy.Material.Kind, legacy.Material.Provenance = "material", "builtin"
	require.True(t, matchesBuiltinEvidence(slot, legacy, proof))
	other, err := catalog.Resolve("codex", "tools.call-external-mcp", "streamable-http")
	require.NoError(t, err)
	require.False(t, matchesBuiltinEvidence(coverageSlot{BehaviorSelection: other}, run, proof))
	for _, tc := range []struct {
		name   string
		mutate func(*runResult)
	}{
		{name: "external capture", mutate: func(run *runResult) { run.Source.Kind = "recording" }},
		{name: "outside official template", mutate: func(run *runResult) { run.Source.Provenance = "external" }},
		{name: "synthetic material", mutate: func(run *runResult) { run.Material.Provenance = "synthetic" }},
		{name: "consumer material", mutate: func(run *runResult) { run.Material.Provenance = "consumer" }},
		{name: "provider mismatch", mutate: func(run *runResult) { run.Material.Provider = "claude" }},
		{name: "case mismatch", mutate: func(run *runResult) { run.Material.CaseID = "SDK-CASE-047" }},
		{name: "source case mismatch", mutate: func(run *runResult) { run.Source.ID = "SDK-CASE-047" }},
		{name: "descriptor hash mismatch", mutate: func(run *runResult) { run.Material.DescriptorSHA256 = "other" }},
		{name: "plan hash missing", mutate: func(run *runResult) { run.Material.PlanSHA256 = "" }},
		{name: "manifest hash mismatch", mutate: func(run *runResult) { run.Material.ManifestSHA256 = "other" }},
		{name: "raw hash mismatch", mutate: func(run *runResult) { run.Material.RecordingSHA256 = "other" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := run
			tc.mutate(&run)
			require.False(t, matchesBuiltinEvidence(slot, run, proof))
		})
	}
}

func TestGateSettlesAssertionsFromOneExecution(t *testing.T) {
	snapshot, err := replay.BehaviorCatalog()
	require.NoError(t, err)
	selected, err := snapshot.Resolve("codex", "tools.call-external-mcp", "stdio")
	require.NoError(t, err)
	slot := coverageSlot{BehaviorSelection: selected, Tier: "admission"}
	proof, err := replay.BuiltinBehaviorEvidence(selected.Provider, selected.BehaviorRef)
	require.NoError(t, err)
	tool, err := discoverTool()
	require.NoError(t, err)
	sdk := sdkIdentity(driverBinary)
	expected := newReportContract(snapshot, tool.ModuleRevision, scopeSingleCase)
	output := filepath.Join(t.TempDir(), "replay")
	cmd := simulationCommand(t.Context(), "--provider", "codex", "--case", selected.Case, "--variant", selected.Variant,
		"--output", output, "--driver", driverBinary)
	log, err := cmd.CombinedOutput()
	require.NoError(t, err, string(log))
	var archived summary
	require.NoError(t, readJSON(filepath.Join(output, "summary.json"), &archived))
	require.Len(t, archived.Runs, 1)
	require.NotNil(t, archived.Runs[0].Behavior)
	require.Equal(t, "passed", archived.Runs[0].BehaviorStatus, archived.Runs[0].BehaviorError)

	check := func(result summary) coverageRow {
		row := coverageRow{
			BehaviorRef: selected.BehaviorRef, Provider: selected.Provider, CaseID: selected.Binding.MaterialID,
			Tier: slot.Tier, Binding: selected.Binding.Mode, Verification: "passed", Adoption: "admitted",
			Assertions: requiredCoverageAssertions(slot),
		}
		completeCoverageRow(&row, result, nil)
		qualifyBuiltinReplay(&row, result, slot, proof, expected, sdk, false)
		row.Status = coverageStatus(row)
		return row
	}
	passed := check(archived)
	require.Equal(t, "passed", passed.Status, passed.blockerReason())
	require.Len(t, passed.Assertions, len(slot.Assertions))
	for _, assertion := range passed.Assertions {
		require.Equal(t, "passed", assertion.Status, assertion.ID)
		require.Len(t, assertion.Observations, 1)
		require.Equal(t, archived.Runs[0].RunID, assertion.Observations[0].ExecutionID)
	}

	raw, err := json.Marshal(archived)
	require.NoError(t, err)
	for _, tc := range []struct {
		name            string
		removeAssertion bool
		mutate          func(*summary)
	}{
		{name: "missing one assertion", removeAssertion: true, mutate: func(result *summary) {
			proof := result.Runs[0].Behavior
			proof.Assertions = slices.DeleteFunc(proof.Assertions, func(a replay.BehaviorAssertion) bool { return a.ID == "tool-result" })
		}},
		{name: "repeated material and execution", mutate: func(result *summary) {
			result.Runs = append(result.Runs, result.Runs[0])
		}},
		{name: "different SDK revision", mutate: func(result *summary) {
			result.Runs[0].Behavior.SDKRevision = "34f738b0c4181df94a2b17e7ba62fce4d9ef80db"
		}},
		{name: "wrong recording digest", mutate: func(result *summary) {
			result.Runs[0].Material.RecordingSHA256 = digest([]byte("wrong recording"))
		}},
		{name: "wrong variant", mutate: func(result *summary) {
			result.Runs[0].Behavior.Variant = "streamable-http"
		}},
		{name: "missing replay result", mutate: func(result *summary) {
			result.Runs[0].Replay = replayVerdict{}
		}},
		{name: "missing EOF", mutate: func(result *summary) {
			result.Runs[0].Replay.ClientEOF = false
		}},
		{name: "missing cleanup", mutate: func(result *summary) {
			result.Runs[0].Replay.CleanupComplete = false
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var result summary
			require.NoError(t, json.Unmarshal(raw, &result))
			tc.mutate(&result)
			row := check(result)
			require.False(t, row.CoverageEligible)
			require.NotEqual(t, "passed", row.Status)
			for _, assertion := range row.Assertions {
				require.Equal(t, tc.removeAssertion && assertion.ID != "tool-result", assertion.Status == "passed", assertion.ID)
			}
			if tc.removeAssertion {
				report := coverage{
					reportContract: expected, Matrix: coverageMatrix{AdmissionSlots: 1, AdmissionAssertions: len(slot.Assertions)},
					Cases: []coverageRow{row},
				}
				summarizeCoverage(&report)
				require.Equal(t, len(slot.Assertions)-1, report.Admission.AssertionsPassed)
				require.Equal(t, "unverified", report.Admission.Status)
				require.Len(t, report.Admission.Blockers, 1)
				require.Equal(t, "tool-result", report.Admission.Blockers[0].Assertion)
			}
		})
	}
}

func TestReadHistoricalCoveragePreservesResultsWithoutQualifyingRelease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "coverage.json")
	require.NoError(t, os.WriteFile(path, []byte(`{
		"schemaVersion":3,
		"matrix":{"admissionSlots":72},
		"admission":{"passed":72,"blockers":[]},
		"cases":[{"provider":"codex","caseId":"SDK-CASE-001","status":"passed"}]
	}`), 0o600))
	report, err := readCoverageReport(path, reportContract{Scope: scopeFullMatrix}, nil)
	require.NoError(t, err)
	require.Equal(t, 3, report.SchemaVersion)
	require.Equal(t, 72, report.Admission.Passed)
	require.Equal(t, "passed", report.Cases[0].Status)
	require.Equal(t, scopeHistorical, report.Scope)
	require.Equal(t, "unverified", report.Admission.Status)
}

func TestProviderAssertionSidecarSelectsExactBehavior(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "sdk", "behavior-assertions.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(`[
        {"case":"tools.call-external-mcp","variant":"stdio","id":"native-lifecycle","observation":"unverified"},
		{"case":"tools.call-external-mcp","variant":"stdio","id":"tool-call","observation":"sdk/events.jsonl#stdio"},
		{"case":"tools.call-external-mcp","variant":"streamable-http","id":"tool-result","observation":"sdk/events.jsonl#http"},
		{"case":"config.append-system-instruction-at-open","id":"open-instruction","observation":"sdk/events.jsonl#open"}
	]`), 0o600))
	run := runResult{RunID: "observation-execution", Output: root}
	for _, file := range []string{"deliveries.jsonl", "raw/raw.jsonl"} {
		path := filepath.Join(run.Output, "sdk", file)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, nil, 0o600))
	}
	for _, tc := range []struct {
		provider  string
		ref       replay.BehaviorRef
		assertion string
	}{
		{"pi", replay.BehaviorRef{Case: "tools.call-external-mcp", Variant: "stdio"}, "tool-call"},
		{"claude", replay.BehaviorRef{Case: "tools.call-external-mcp", Variant: "streamable-http"}, "tool-result"},
		{"antigravity", replay.BehaviorRef{Case: "config.append-system-instruction-at-open"}, "open-instruction"},
	} {
		selected := replay.BehaviorSelection{BehaviorIdentity: replay.BehaviorIdentity{Provider: tc.provider, BehaviorRef: tc.ref}}
		observed, err := observeBehavior(selected, "revision", run, true)
		require.NoError(t, err)
		require.Len(t, observed.Assertions, 1)
		require.Equal(t, tc.assertion, observed.Assertions[0].ID)
		require.Equal(t, run.RunID, observed.Assertions[0].ExecutionID)
	}
}

func TestExternalSelectionUsesMatrixAndPreservesProvenance(t *testing.T) {
	catalog, err := replay.BehaviorCatalog()
	require.NoError(t, err)
	slots, err := acceptanceSlots(catalog)
	require.NoError(t, err)
	root := t.TempDir()
	writeJSONTest(t, filepath.Join(root, "plan.json"), map[string]any{
		"provider": "codex", "caseId": "SDK-CASE-045", "provenance": "synthetic",
	})
	selection, err := selectExternalRecording(root, slots)
	require.NoError(t, err)
	require.Equal(t, "codex", selection.slot.Provider)
	require.Equal(t, "SDK-CASE-045", selection.slot.Binding.MaterialID)
	require.Equal(t, "synthetic", selection.selection.Provenance)
	require.Len(t, selection.selection.Behaviors, 2)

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
	var log []byte
	var runtimeRoot string
	output, err := withSimulationOutput("", t.TempDir(), func(runtimeOutput string) error {
		runtimeRoot = filepath.Dir(runtimeOutput)
		cmd := simulationCommand(t.Context(), "--gate", "--jobs", "4", "--output", runtimeOutput, "--driver", driverBinary)
		var commandErr error
		log, commandErr = cmd.CombinedOutput()
		return commandErr
	})
	catalog, catalogErr := replay.BehaviorCatalog()
	require.NoError(t, catalogErr)
	slots, slotErr := acceptanceSlots(catalog)
	require.NoError(t, slotErr)
	tool, toolErr := discoverTool()
	require.NoError(t, toolErr)
	contract := newReportContract(catalog, tool.ModuleRevision, scopeFullMatrix)
	report, reportErr := readCoverageReport(filepath.Join(output, "coverage.json"), contract, slots)
	require.NoError(t, reportErr)
	require.Equal(t, scopeFullMatrix, report.Scope)
	require.NoDirExists(t, runtimeRoot)
	switch {
	case report.Admission.Status == "blocked" || report.Regression.Status == "blocked":
		require.Error(t, err, string(log))
		require.Positive(t, len(report.Admission.Blockers)+len(report.Regression.Blockers))
	case report.Admission.Status == "passed" && report.Regression.Status == "passed":
		require.NoError(t, err, string(log))
		require.Empty(t, report.Admission.Blockers)
	default:
		t.Fatalf("unexpected full-matrix verdict %q", report.Admission.Status)
	}
	require.Equal(t, len(catalog.Admission.Items), report.Matrix.AdmissionSlots)
	require.Len(t, report.Cases, report.Matrix.Slots)
	require.Equal(t, report.Matrix.AdmissionAssertions,
		report.Admission.AssertionsPassed+report.Admission.AssertionsWaived+len(report.Admission.Blockers))
	blockers := map[[4]string]bool{}
	for _, blocker := range report.Admission.Blockers {
		key := [4]string{blocker.Provider, blocker.Case, blocker.Variant, blocker.Assertion}
		require.NotContains(t, blockers, key)
		blockers[key] = true
		require.NotEmpty(t, blocker.Reason, key)
	}

	for _, row := range report.Cases {
		require.Empty(t, row.CleanupError, "%s/%s", row.Provider, row.BehaviorRef)
		if row.MaterialStatus == materialStatusUnavailable {
			require.Equal(t, "unverified", row.SimulationStatus)
			require.False(t, row.CoverageEligible)
			require.NotEmpty(t, row.MissingReason)
		}
		if row.Artifact != "" {
			for _, policy := range []string{"preserve", "suppress"} {
				require.NoDirExists(t, filepath.Join(output, row.Artifact, policy, "session", "root"))
			}
		}
	}
	for _, key := range []string{"codex/SDK-CASE-046", "codex/SDK-CASE-047"} {
		row := coverageRowByKey(t, report, key)
		require.Equal(t, "passed", row.Status, "%s: %s", key, row.blockerReason())
		require.Len(t, row.Assertions, 4)
	}

	duplicate := report
	duplicate.Cases = slices.Clone(report.Cases)
	duplicate.Cases[1] = duplicate.Cases[0]
	duplicate.Admission.Status = "passed"
	path := filepath.Join(t.TempDir(), "repeated-row.json")
	require.NoError(t, writeJSON(path, duplicate))
	repeated, reportErr := readCoverageReport(path, contract, slots)
	require.NoError(t, reportErr)
	require.Equal(t, "unverified", repeated.Admission.Status)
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
	require.Equal(t, scopeExternalRecording, report.Scope)
	require.Equal(t, "unverified", report.Admission.Status)
	require.Len(t, report.Admission.Blockers, report.Matrix.AdmissionAssertions)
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
		"--provider", "claude", "--case", "session.disconnect-remote",
		"--output", output, "--driver", driverBinary)
	b, err := cmd.CombinedOutput()
	require.Error(t, err, string(b))
	require.Contains(t, string(b), "official case binding is unsupported")

	var result summary
	require.NoError(t, readJSON(filepath.Join(output, "summary.json"), &result))
	require.Len(t, result.Runs, 1)
	run := result.Runs[0]
	require.Equal(t, materialStatusUnavailable, run.MaterialStatus)
	require.Equal(t, "unverified", run.BehaviorStatus)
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

func TestCommittedBehaviorSurvivesAdmissionChanges(t *testing.T) {
	snapshot, err := replay.BehaviorCatalog()
	require.NoError(t, err)
	item := replay.BehaviorAdmissionItem{Provider: "codex", BehaviorRef: replay.BehaviorRef{Case: "config.switch-model-between-turns"}}
	snapshot.Admission.Items = slices.DeleteFunc(slices.Clone(snapshot.Admission.Items), func(entry replay.BehaviorAdmissionItem) bool { return entry == item })
	slots, err := acceptanceSlots(snapshot)
	require.NoError(t, err)
	index := slices.IndexFunc(slots, func(slot coverageSlot) bool {
		return slot.Provider == item.Provider && slot.BehaviorRef == item.BehaviorRef
	})
	require.GreaterOrEqual(t, index, 0)
	slot := slots[index]
	require.True(t, slot.Committed)
	require.Equal(t, "capability", slot.Tier)
	for _, mode := range []string{"planned", "unsupported", "live-selected-path"} {
		slot.Binding.Mode = mode
		row := evaluateSlot(t.Context(), toolIdentity{}, options{}, slot, replay.BehaviorSourceEvidence{}, nil, nil, reportContract{})

		report := coverage{reportContract: reportContract{Scope: scopeFullMatrix}, Matrix: coverageMatrix{RegressionSlots: 1, RegressionAssertions: len(slot.Assertions)}, Cases: []coverageRow{row}}
		summarizeCoverage(&report)
		require.Equal(t, "blocked", report.Regression.Status)
		require.Len(t, report.Regression.Blockers, len(slot.Assertions))
	}
	snapshot.Admission.Items = append(snapshot.Admission.Items, item)
	slots, err = acceptanceSlots(snapshot)
	require.NoError(t, err)
	require.Equal(t, "admission", slots[len(snapshot.Admission.Items)-1].Tier)
	slots[len(snapshot.Admission.Items)-1].Assertions = map[string]string{"wrong-id": "unexpected"}
	for i := range slots {
		slots[i].Committed = false
	}
	require.ErrorContains(t, markCommitments(slots), "lost committed assertion")
}

func TestReplayRegressionRequiresCurrentSDKExecution(t *testing.T) {
	report := coverage{
		reportContract: reportContract{Scope: scopeFullMatrix},
		Matrix:         coverageMatrix{RegressionSlots: 1, RegressionAssertions: 1},
		Cases:          []coverageRow{{Tier: "capability", Committed: true, ReplayVerified: true, Status: "unverified", Assertions: []coverageAssertion{{ID: "expected", Status: "unverified", Reason: "missing observation"}}}},
	}
	summarizeCoverage(&report)
	require.Equal(t, "blocked", report.Regression.Status)
	require.Len(t, report.Regression.Blockers, 1)
	require.Equal(t, "missing observation", report.Regression.Blockers[0].Reason)
	report.Cases[0].Status = "supported"
	report.Cases[0].Assertions[0].Status = "passed"
	summarizeCoverage(&report)
	require.Equal(t, "passed", report.Regression.Status)
	require.Equal(t, 1, report.CapabilityCounts["supported"])
}
