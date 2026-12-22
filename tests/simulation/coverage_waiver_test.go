package simulate

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"runtime/debug"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/replay"
)

func admissionSlot(t *testing.T, provider, caseID, variant string) (coverageSlot, replay.BehaviorSourceEvidence) {
	t.Helper()
	snapshot, err := replay.BehaviorCatalog()
	require.NoError(t, err)
	slots, err := acceptanceSlots(snapshot)
	require.NoError(t, err)
	for _, slot := range slots {
		if slot.Tier == "admission" && slot.Provider == provider && slot.Case == caseID && slot.Variant == variant {
			proof, proofErr := replay.BuiltinBehaviorEvidence(slot.Provider, slot.BehaviorRef)
			require.NoError(t, proofErr)
			return slot, proof
		}
	}
	require.FailNow(t, "admission slot not found", provider+"/"+caseID+"/"+variant)
	return coverageSlot{}, replay.BehaviorSourceEvidence{}
}

func TestAdmissionSlotsCarryExactCurrentWaiverPolicy(t *testing.T) {
	snapshot, err := replay.BehaviorCatalog()
	require.NoError(t, err)
	slots, err := acceptanceSlots(snapshot)
	require.NoError(t, err)
	require.Equal(t, len(snapshot.Admission.Items), len(slots)-countCapabilitySlots(slots))
	require.NotEmpty(t, snapshot.Admission.Waivers)

	matched := map[replay.BehaviorAdmissionItem]bool{}
	for _, waiver := range snapshot.Admission.Waivers {
		found := false
		for _, slot := range slots[:len(snapshot.Admission.Items)] {
			if slot.Provider != waiver.Provider || slot.BehaviorRef != waiver.BehaviorRef {
				continue
			}
			require.NotNil(t, slot.Waiver)
			require.Equal(t, waiver, *slot.Waiver)
			require.Equal(t, "admission", slot.Tier)
			require.True(t, slot.Committed)
			require.Equal(t, "planned", slot.Binding.Mode)
			require.True(t, slot.Admission)
			matched[replay.BehaviorAdmissionItem{Provider: waiver.Provider, BehaviorRef: waiver.BehaviorRef}] = true
			found = true
		}
		require.True(t, found, waiver.Provider+"/"+waiver.BehaviorRef.String())
	}
	for _, slot := range slots[:len(snapshot.Admission.Items)] {
		if slot.Waiver != nil {
			require.True(t, matched[replay.BehaviorAdmissionItem{Provider: slot.Provider, BehaviorRef: slot.BehaviorRef}])
		}
	}

	selection, err := snapshot.Resolve("antigravity", "session.execution-failure", "")
	require.NoError(t, err)
	waiver := snapshot.Admission.Waivers[0]
	for _, tc := range []struct {
		name    string
		mutate  func(*replay.BehaviorAdmissionWaiver)
		wantErr bool
	}{
		{name: "other provider", mutate: func(w *replay.BehaviorAdmissionWaiver) { w.Provider = "codex" }},
		{name: "other case", mutate: func(w *replay.BehaviorAdmissionWaiver) { w.Case = "session.resume-with-context" }},
		{name: "other variant", mutate: func(w *replay.BehaviorAdmissionWaiver) { w.Variant = "other" }},
		{name: "other assertion", mutate: func(w *replay.BehaviorAdmissionWaiver) { w.Assertion = "resume-effort" }, wantErr: true},
		{name: "missing evidence", mutate: func(w *replay.BehaviorAdmissionWaiver) { w.Evidence = "" }, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := waiver
			tc.mutate(&candidate)
			got, err := admissionWaiverFor([]replay.BehaviorAdmissionWaiver{candidate}, selection)
			if tc.wantErr {
				require.Error(t, err)
				require.Nil(t, got)
				return
			}
			require.NoError(t, err)
			require.Nil(t, got)
		})
	}

	duplicate := []replay.BehaviorAdmissionWaiver{waiver, waiver}
	_, err = admissionWaiverFor(duplicate, selection)
	require.ErrorContains(t, err, "duplicate admission waiver")
	selection.Binding.Mode = "live-selected-path"
	_, err = admissionWaiverFor([]replay.BehaviorAdmissionWaiver{waiver}, selection)
	require.ErrorContains(t, err, "one planned assertion")
}

func countCapabilitySlots(slots []coverageSlot) int {
	count := 0
	for _, slot := range slots {
		if slot.Tier == "capability" {
			count++
		}
	}
	return count
}

func TestAdmissionWaiverPreservesExecutionFactsAndCounts(t *testing.T) {
	slot, proof := admissionSlot(t, "antigravity", "session.execution-failure", "")
	require.NotNil(t, slot.Waiver)
	row := evaluateSlot(t.Context(), toolIdentity{}, options{}, slot, proof, nil, nil,
		reportContract{Scope: scopeFullMatrix})
	require.Equal(t, "waived", row.Status)
	require.Equal(t, "unverified", row.Verification)
	require.Equal(t, "missing", row.Adoption)
	require.Equal(t, materialStatusNotEvaluated, row.MaterialStatus)
	require.Equal(t, "unverified", row.SimulationStatus)
	require.False(t, row.ReplayVerified)
	require.False(t, row.CoverageEligible)
	require.Empty(t, row.Artifact)
	require.Empty(t, row.Output)
	require.Nil(t, row.OfficialMaterial)
	require.Equal(t, coverageSource{}, row.Source)
	require.True(t, row.Material.empty())
	require.Empty(t, row.SessionIDs)
	require.Empty(t, row.RunIDs)
	require.Len(t, row.Assertions, 1)
	require.Equal(t, "waived", row.Assertions[0].Status)
	require.Equal(t, slot.Waiver.Reason, row.Assertions[0].Reason)
	require.NotNil(t, row.Assertions[0].Waiver)
	require.Equal(t, *slot.Waiver, *row.Assertions[0].Waiver)
	require.Empty(t, row.Assertions[0].Observations)

	report := coverage{
		reportContract: reportContract{Scope: scopeFullMatrix},
		Matrix:         coverageMatrix{AdmissionSlots: 1, AdmissionAssertions: 1},
		Cases:          []coverageRow{row},
	}
	summarizeCoverage(&report)
	require.Equal(t, "passed", report.Admission.Status)
	require.Zero(t, report.Admission.Passed)
	require.Equal(t, 1, report.Admission.Waived)
	require.Zero(t, report.Admission.AssertionsPassed)
	require.Equal(t, 1, report.Admission.AssertionsWaived)
	require.Empty(t, report.Admission.Blockers)
	require.Equal(t, map[string]int{"unverified": 1}, report.Counts)
	require.Equal(t, map[string]int{materialStatusNotEvaluated: 1}, report.MaterialCounts)

	unwaived := slot
	unwaived.Waiver = nil
	unwaivedRow := evaluateSlot(t.Context(), toolIdentity{}, options{}, unwaived, proof, nil, nil,
		reportContract{Scope: scopeFullMatrix})
	require.Equal(t, "planned", unwaivedRow.Status)
	require.Nil(t, unwaivedRow.Assertions[0].Waiver)
	report.Cases = []coverageRow{unwaivedRow}
	summarizeCoverage(&report)
	require.Equal(t, "blocked", report.Admission.Status)
	require.Zero(t, report.Admission.Waived)
	require.Len(t, report.Admission.Blockers, 1)

	single := evaluateSlot(t.Context(), toolIdentity{}, options{}, slot, proof, nil, nil,
		reportContract{Scope: scopeSingleCase})
	require.Equal(t, "planned", single.Status)
	require.Nil(t, single.Assertions[0].Waiver)
}

func TestAdmissionWaiverKeepsBaselineRealGapBlocked(t *testing.T) {
	slot, proof := admissionSlot(t, "antigravity", "session.execution-failure", "")
	waivedRow := evaluateSlot(t.Context(), toolIdentity{}, options{}, slot, proof, nil, nil,
		reportContract{Scope: scopeFullMatrix})
	unwaived := slot
	unwaived.Waiver = nil
	unwaivedRow := evaluateSlot(t.Context(), toolIdentity{}, options{}, unwaived, proof, nil, nil,
		reportContract{Scope: scopeFullMatrix})

	remained := []coverageRow{
		{Provider: "antigravity", BehaviorRef: replay.BehaviorRef{Case: "session.resume-with-context"}, Tier: "admission", Status: "unverified", Assertions: []coverageAssertion{
			{ID: "same-session", Status: "passed"},
			{ID: "continuation-result", Status: "passed"},
			{ID: "headless-start", Status: "passed"},
			{ID: "absolute-cwd", Status: "passed"},
			{ID: "resume-model", Status: "passed"},
			{ID: "resume-effort", Status: "unverified", Reason: "missing native effort receipt"},
			{ID: "execution-start", Status: "passed"},
			{ID: "agent-message", Status: "passed"},
			{ID: "execution-end", Status: "passed"},
		}},
	}
	for i := 0; i < 46; i++ {
		assertions := 2
		if i < 30 {
			assertions = 3
		}
		row := coverageRow{Provider: "fixture", BehaviorRef: replay.BehaviorRef{Case: fmt.Sprintf("passed-%d", i)}, Tier: "admission", Status: "passed"}
		for j := 0; j < assertions; j++ {
			row.Assertions = append(row.Assertions, coverageAssertion{ID: "assertion", Status: "passed"})
		}
		remained = append(remained, row)
	}

	before := coverage{
		reportContract: reportContract{Scope: scopeFullMatrix},
		Matrix:         coverageMatrix{AdmissionSlots: 48, AdmissionAssertions: 132},
		Cases:          append(append([]coverageRow{}, remained...), unwaivedRow),
	}
	summarizeCoverage(&before)
	require.Equal(t, "blocked", before.Admission.Status)
	require.Equal(t, 46, before.Admission.Passed)
	require.Zero(t, before.Admission.Waived)
	require.Equal(t, 130, before.Admission.AssertionsPassed)
	require.Zero(t, before.Admission.AssertionsWaived)
	require.Len(t, before.Admission.Blockers, 2)

	after := coverage{
		reportContract: reportContract{Scope: scopeFullMatrix},
		Matrix:         coverageMatrix{AdmissionSlots: 48, AdmissionAssertions: 132},
		Cases:          append(append([]coverageRow{}, remained...), waivedRow),
	}
	summarizeCoverage(&after)
	require.Equal(t, "blocked", after.Admission.Status)
	require.Equal(t, 46, after.Admission.Passed)
	require.Equal(t, 1, after.Admission.Waived)
	require.Equal(t, 130, after.Admission.AssertionsPassed)
	require.Equal(t, 1, after.Admission.AssertionsWaived)
	require.Len(t, after.Admission.Blockers, 1)
	require.Equal(t, "resume-effort", after.Admission.Blockers[0].Assertion)
}

func TestWaivedOnlyAdmissionCanPassPolicyGate(t *testing.T) {
	slot, proof := admissionSlot(t, "antigravity", "session.execution-failure", "")
	waived := evaluateSlot(t.Context(), toolIdentity{}, options{}, slot, proof, nil, nil,
		reportContract{Scope: scopeFullMatrix})
	regression := coverageRow{Tier: "capability", Committed: true, Status: "supported", Assertions: []coverageAssertion{{ID: "committed", Status: "passed"}}}
	report := coverage{
		reportContract: reportContract{Scope: scopeFullMatrix},
		Matrix:         coverageMatrix{AdmissionSlots: 1, AdmissionAssertions: 1, RegressionSlots: 1, RegressionAssertions: 1},
		Cases:          []coverageRow{waived, regression},
	}
	summarizeCoverage(&report)
	require.Equal(t, "passed", report.Admission.Status)
	require.Equal(t, "passed", report.Regression.Status)
	require.Zero(t, report.Admission.Passed)
	require.Equal(t, 1, report.Admission.Waived)
	require.NoError(t, coverageGateError(report))

	report.Cases[1].Status = "waived"
	report.Cases[1].Assertions[0].Status = "waived"
	regressionWaiver := *slot.Waiver
	report.Cases[1].Assertions[0].Waiver = &regressionWaiver
	summarizeCoverage(&report)
	require.Equal(t, "blocked", report.Regression.Status)
	require.Zero(t, report.Regression.Waived)
	require.Zero(t, report.Regression.AssertionsWaived)
	require.Len(t, report.Regression.Blockers, 1)
	require.Error(t, coverageGateError(report))
}

func TestPlannedWaiverStopsOnEvidenceIndexError(t *testing.T) {
	slot, _ := admissionSlot(t, "antigravity", "session.execution-failure", "")
	require.NotNil(t, slot.Waiver)
	row := evaluateSlot(t.Context(), toolIdentity{}, options{}, slot, replay.BehaviorSourceEvidence{}, errors.New("broken evidence index"), nil,
		reportContract{Scope: scopeFullMatrix})
	require.NotEqual(t, "waived", row.Status)
	require.Equal(t, materialStatusInvalid, row.MaterialStatus)
	require.ErrorContains(t, errors.New(row.MaterialError), "broken evidence index")
	require.Nil(t, row.Assertions[0].Waiver)
	report := coverage{
		reportContract: reportContract{Scope: scopeFullMatrix},
		Matrix:         coverageMatrix{AdmissionSlots: 1, AdmissionAssertions: 1},
		Cases:          []coverageRow{row},
	}
	summarizeCoverage(&report)
	require.Equal(t, "blocked", report.Admission.Status)
	require.Zero(t, report.Admission.Waived)
	require.Len(t, report.Admission.Blockers, 1)
}

func TestWaiverDoesNotOverrideCandidateMaterialEvidence(t *testing.T) {
	slot, proof := admissionSlot(t, "antigravity", "session.execution-failure", "")
	require.True(t, validAdmissionWaiverEvidence(slot, proof))
	for _, tc := range []struct {
		name   string
		mutate func(*replay.BehaviorSourceEvidence)
	}{
		{name: "different material", mutate: func(p *replay.BehaviorSourceEvidence) { p.MaterialID = "other" }},
		{name: "verified", mutate: func(p *replay.BehaviorSourceEvidence) { p.Verification = "passed" }},
		{name: "adopted", mutate: func(p *replay.BehaviorSourceEvidence) { p.Adoption = "admitted" }},
		{name: "plan", mutate: func(p *replay.BehaviorSourceEvidence) { p.PlanSHA256 = "material" }},
		{name: "manifest", mutate: func(p *replay.BehaviorSourceEvidence) { p.ManifestSHA256 = "material" }},
		{name: "recording", mutate: func(p *replay.BehaviorSourceEvidence) { p.RecordingSHA256 = "material" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := proof
			tc.mutate(&changed)
			require.False(t, validAdmissionWaiverEvidence(slot, changed))
		})
	}
}

func TestOrdinaryAdmissionRowWithErrorCannotPassGate(t *testing.T) {
	row := coverageRow{
		Provider: "antigravity",
		BehaviorRef: replay.BehaviorRef{
			Case: "session.resume-with-context",
		},
		CaseID:           "SDK-CASE-044",
		Tier:             "admission",
		Committed:        true,
		Binding:          "live-selected-path",
		Verification:     "passed",
		Adoption:         "admitted",
		ReplayVerified:   true,
		CoverageEligible: true,
		MaterialStatus:   materialStatusAvailable,
		SimulationStatus: "passed",
		Error:            "native lifecycle failed",
		Assertions: []coverageAssertion{
			{ID: "assertion", Status: "passed"},
		},
	}
	row.Status = coverageStatus(row)
	require.Equal(t, "failed", row.Status)

	report := coverage{
		reportContract: reportContract{Scope: scopeFullMatrix},
		Matrix:         coverageMatrix{AdmissionSlots: 1, AdmissionAssertions: 1},
		Cases:          []coverageRow{row},
	}
	summarizeCoverage(&report)
	require.Equal(t, "blocked", report.Admission.Status)
	require.Zero(t, report.Admission.Passed)
	require.Equal(t, 1, report.Admission.AssertionsPassed)
	require.Error(t, coverageGateError(report))
}

func TestCoverageReadbackRecomputesAndRejectsUnsupportedWaivers(t *testing.T) {
	const revision = "0123456789abcdef0123456789abcdef01234567"
	snapshot, err := replay.BehaviorCatalog()
	require.NoError(t, err)
	slot, proof := admissionSlot(t, "antigravity", "session.execution-failure", "")
	row := evaluateSlot(t.Context(), toolIdentity{}, options{}, slot, proof, nil, nil,
		newReportContract(snapshot, revision, scopeFullMatrix))
	sdk := sdkBuildIdentity{
		DriverSHA256: "driver", RunnerSHA256: "runner",
		Build: &debug.BuildInfo{Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: revision}, {Key: "vcs.modified", Value: "false"},
		}},
	}
	contract := newReportContract(snapshot, revision, scopeFullMatrix)
	base := func() coverage {
		return coverage{
			reportContract: contract,
			SchemaVersion:  coverageSchemaVersion,
			Matrix:         coverageMatrix{Slots: 1, AdmissionSlots: 1, AdmissionAssertions: 1},
			Tool:           toolIdentity{ModuleRevision: revision},
			SDK:            sdk,
			Cases:          []coverageRow{row},
		}
	}

	valid := base()
	valid.Admission = admissionCoverage{Status: "passed", Passed: 1, Waived: 99, AssertionsPassed: 1, AssertionsWaived: 99, Blockers: []admissionBlocker{}}
	path := filepath.Join(t.TempDir(), "valid.json")
	require.NoError(t, writeJSON(path, valid))
	read, err := readCoverageReport(path, contract, []coverageSlot{slot})
	require.NoError(t, err)
	require.Equal(t, "passed", read.Admission.Status)
	require.Zero(t, read.Admission.Passed)
	require.Equal(t, 1, read.Admission.Waived)
	require.Zero(t, read.Admission.AssertionsPassed)
	require.Equal(t, 1, read.Admission.AssertionsWaived)
	require.Empty(t, read.Admission.Blockers)

	for _, tc := range []struct {
		name   string
		mutate func(*coverage)
		slots  []coverageSlot
	}{
		{name: "old schema", mutate: func(r *coverage) { r.SchemaVersion = coverageSchemaVersion - 1 }},
		{name: "policy revoked", slots: []coverageSlot{withoutWaiver(slot)}},
		{name: "not committed", slots: []coverageSlot{notCommittedSlot(slot)}, mutate: func(r *coverage) { r.Cases[0].Committed = false }},
		{name: "fake pass", mutate: func(r *coverage) {
			r.Cases[0].Status = "passed"
			r.Cases[0].Assertions[0].Status = "passed"
		}},
		{name: "provider mismatch", mutate: func(r *coverage) { r.Cases[0].Assertions[0].Waiver.Provider = "codex" }},
		{name: "case mismatch", mutate: func(r *coverage) { r.Cases[0].Assertions[0].Waiver.Case = "other" }},
		{name: "variant mismatch", mutate: func(r *coverage) { r.Cases[0].Assertions[0].Waiver.Variant = "other" }},
		{name: "assertion mismatch", mutate: func(r *coverage) { r.Cases[0].Assertions[0].Waiver.Assertion = "other" }},
		{name: "reason mismatch", mutate: func(r *coverage) { r.Cases[0].Assertions[0].Reason = "claimed success" }},
		{name: "artifact", mutate: func(r *coverage) { r.Cases[0].Artifact = "artifact" }},
		{name: "run", mutate: func(r *coverage) { r.Cases[0].RunIDs = []string{"run"} }},
		{name: "session", mutate: func(r *coverage) { r.Cases[0].SessionIDs = []string{"session"} }},
		{name: "observation", mutate: func(r *coverage) {
			r.Cases[0].Assertions[0].Observations = []assertionObservation{{}}
		}},
		{name: "source", mutate: func(r *coverage) { r.Cases[0].Source = coverageSource{Kind: "material"} }},
		{name: "material", mutate: func(r *coverage) { r.Cases[0].Material = coverageMaterial{ID: "material"} }},
		{name: "available material", mutate: func(r *coverage) { r.Cases[0].MaterialStatus = materialStatusAvailable }},
		{name: "replay qualified", mutate: func(r *coverage) { r.Cases[0].ReplayVerified = true }},
		{name: "coverage qualified", mutate: func(r *coverage) { r.Cases[0].CoverageEligible = true }},
		{name: "simulation passed", mutate: func(r *coverage) { r.Cases[0].SimulationStatus = "passed" }},
		{name: "verification passed", mutate: func(r *coverage) { r.Cases[0].Verification = "passed" }},
		{name: "adoption admitted", mutate: func(r *coverage) { r.Cases[0].Adoption = "admitted" }},
		{name: "row error", mutate: func(r *coverage) { r.Cases[0].Error = "failed" }},
		{name: "material error", mutate: func(r *coverage) { r.Cases[0].MaterialError = "failed" }},
		{name: "protocol error", mutate: func(r *coverage) { r.Cases[0].ProtocolError = "failed" }},
		{name: "bridge error", mutate: func(r *coverage) { r.Cases[0].BridgeError = "failed" }},
		{name: "cleanup error", mutate: func(r *coverage) { r.Cases[0].CleanupError = "failed" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report := cloneCoverage(t, base())
			if tc.mutate != nil {
				tc.mutate(&report)
			}
			slots := tc.slots
			if slots == nil {
				slots = []coverageSlot{slot}
			}
			path := filepath.Join(t.TempDir(), "coverage.json")
			require.NoError(t, writeJSON(path, report))
			read, err := readCoverageReport(path, contract, slots)
			require.NoError(t, err)
			require.Equal(t, "unverified", read.Admission.Status)
		})
	}
}

func withoutWaiver(slot coverageSlot) coverageSlot {
	slot.Waiver = nil
	return slot
}

func notCommittedSlot(slot coverageSlot) coverageSlot {
	slot.Committed = false
	return slot
}

func cloneCoverage(t *testing.T, report coverage) coverage {
	t.Helper()
	raw, err := json.Marshal(report)
	require.NoError(t, err)
	var clone coverage
	require.NoError(t, json.Unmarshal(raw, &clone))
	return clone
}
