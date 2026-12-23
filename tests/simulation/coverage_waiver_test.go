package simulate

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"runtime/debug"
	"strings"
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
			require.True(t, slot.Admission)
			switch slot.Binding.Mode {
			case "planned":
				require.True(t, waiverUsesPlannedExecution(slot.BehaviorSelection))
			case "live-selected-path":
				require.True(t, waiverUsesMaterialExecution(slot.BehaviorSelection))
			default:
				require.Failf(t, "unsupported waiver binding", "%s/%s", slot.Provider, slot.BehaviorRef)
			}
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
	require.ErrorContains(t, err, "supported required assertion")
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
	for i := range 46 {
		assertions := 2
		if i < 30 {
			assertions = 3
		}
		row := coverageRow{Provider: "fixture", BehaviorRef: replay.BehaviorRef{Case: fmt.Sprintf("passed-%d", i)}, Tier: "admission", Status: "passed"}
		for range assertions {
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

const executedWaiverRevision = "0123456789abcdef0123456789abcdef01234567"

type executedWaiverFixture struct {
	snapshot        *replay.BehaviorCatalogSnapshot
	slot            coverageSlot
	proof           replay.BehaviorSourceEvidence
	summary         summary
	summaryContract reportContract
	fullContract    reportContract
	sdk             sdkBuildIdentity
}

func newExecutedWaiverFixture(t *testing.T) executedWaiverFixture {
	t.Helper()
	snapshot, err := replay.BehaviorCatalog()
	require.NoError(t, err)
	slot, proof := admissionSlot(t, "antigravity", "session.resume-with-context", "")
	if slot.Waiver == nil {
		waiver := legacyMaterialBackedWaiver()
		slot.Waiver = &waiver
		snapshot.Admission.Waivers = append(snapshot.Admission.Waivers, waiver)
	}
	originalCatalog := currentBehaviorCatalog
	currentBehaviorCatalog = func() (*replay.BehaviorCatalogSnapshot, error) { return snapshot, nil }
	t.Cleanup(func() { currentBehaviorCatalog = originalCatalog })
	require.True(t, waiverUsesMaterialExecution(slot.BehaviorSelection))
	official := slot.Binding.BaselineMaterial
	require.NotNil(t, official)

	sdkIdentity := sdkBuildIdentity{
		DriverSHA256: "driver", RunnerSHA256: "runner",
		Build: &debug.BuildInfo{Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: executedWaiverRevision},
			{Key: "vcs.modified", Value: "false"},
		}},
	}
	contract := newReportContract(snapshot, executedWaiverRevision, scopeSingleCase)
	material := coverageMaterial{
		DescriptorSHA256: official.DescriptorSHA256,
		ID:               digest([]byte("executed old material")),
		Kind:             "capture",
		Action:           "record",
		Provider:         slot.Provider,
		CaseID:           slot.Binding.MaterialID,
		Provenance:       "official",
		PlanSHA256:       official.PlanSHA256,
		ManifestSHA256:   official.ManifestSHA256,
		RecordingSHA256:  official.RecordingSHA256,
		Connections:      append([]string(nil), slot.Binding.Connections...),
	}
	source := coverageSource{
		Kind: "case", ID: slot.Binding.MaterialID, SHA256: digest([]byte("official source")),
		Provenance: "official", DriverProfile: slot.Binding.DriverProfile,
	}
	assertions := make([]replay.BehaviorAssertion, 0, len(slot.Assertions)-1)
	for id := range slot.Assertions {
		if id == slot.Waiver.Assertion {
			continue
		}
		assertions = append(assertions, replay.BehaviorAssertion{
			ID: id, ExecutionID: "execution-044", Observation: "observed " + id,
		})
	}
	run := runResult{
		Replay: replayVerdict{
			ExecutionID: "execution-044", ExecutionSHA256: digest([]byte("strict execution")),
			Complete: true, FullConsumption: true, ClientEOF: true, CleanupComplete: true,
		},
		RunID: "execution-044", SessionID: "session-044", Policy: "preserve", Provider: slot.Provider,
		Status: "passed", Source: source, Material: material, MaterialStatus: materialStatusAvailable,
		Business: json.RawMessage(`{"status":"passed"}`),
		Behavior: &replay.BehaviorEvidence{
			BehaviorIdentity: slot.BehaviorIdentity, SDKRevision: executedWaiverRevision,
			Material: material.identity(), ExecutionID: "execution-044", Complete: true, Assertions: assertions,
		},
	}
	selected := slot.BehaviorIdentity
	return executedWaiverFixture{
		snapshot: snapshot,
		slot:     slot,
		proof:    proof,
		summary: summary{
			reportContract: contract, Selection: &selected, SchemaVersion: summarySchemaVersion,
			Status: "passed", Tool: toolIdentity{ModuleRevision: executedWaiverRevision},
			SDK: sdkIdentity, Runs: []runResult{run},
		},
		summaryContract: contract,
		fullContract:    newReportContract(snapshot, executedWaiverRevision, scopeFullMatrix),
		sdk:             sdkIdentity,
	}
}

func legacyMaterialBackedWaiver() replay.BehaviorAdmissionWaiver {
	return replay.BehaviorAdmissionWaiver{
		Provider:     "antigravity",
		BehaviorRef:  replay.BehaviorRef{Case: "session.resume-with-context"},
		Assertion:    "resume-effort",
		AgentVersion: "1.6.1",
		Reason:       "current SDK evidence does not yet prove the material-backed resume effort receipt",
		Evidence:     "strict siblings pass while the retained material omits the resume-effort observation",
		RevokeWhen:   "adopt material with a qualified resume-effort receipt",
	}
}

func (f executedWaiverFixture) qualify(t *testing.T, proof replay.BehaviorSourceEvidence, slots ...coverageSlot) coverageRow {
	t.Helper()
	slot := f.slot
	if len(slots) == 1 {
		slot = slots[0]
	}
	row := coverageRow{
		BehaviorRef: slot.BehaviorRef, Provider: slot.Provider, CaseID: slot.Binding.MaterialID,
		Tier: "admission", Committed: true, Binding: slot.Binding.Mode, BindingReason: slot.Binding.Reason,
		OfficialMaterial: slot.Binding.BaselineMaterial, Verification: "passed", Adoption: "admitted",
		Artifact: "antigravity-SDK-CASE-044", Output: "antigravity-SDK-CASE-044",
		MaterialStatus: materialStatusNotEvaluated, SimulationStatus: "unverified",
		Assertions: requiredCoverageAssertions(slot),
	}
	result := cloneSummary(t, f.summary)
	completeCoverageRow(&row, result, nil)
	qualifyBuiltinReplay(&row, result, slot, proof, f.summaryContract, f.sdk, true)
	row.Status = coverageStatus(row)
	return row
}

func (f executedWaiverFixture) coverage(row coverageRow) coverage {
	report := coverage{
		reportContract: f.fullContract, SchemaVersion: coverageSchemaVersion,
		Matrix: coverageMatrix{
			Cases: 1, Slots: 1, AdmissionCases: 1, AdmissionSlots: 1,
			AdmissionAssertions: len(f.slot.Assertions),
		},
		Tool: toolIdentity{ModuleRevision: executedWaiverRevision}, SDK: f.sdk,
		Cases: []coverageRow{row},
	}
	summarizeCoverage(&report)
	return report
}

func cloneSummary(t *testing.T, original summary) summary {
	t.Helper()
	raw, err := json.Marshal(original)
	require.NoError(t, err)
	var clone summary
	require.NoError(t, json.Unmarshal(raw, &clone))
	return clone
}

func TestMaterialBackedWaiverRequiresStrictExecutionAndSeparatesCounts(t *testing.T) {
	fixture := newExecutedWaiverFixture(t)
	row := fixture.qualify(t, fixture.proof)
	require.Equal(t, "waived", row.Status)
	require.True(t, row.ReplayVerified)
	require.False(t, row.CoverageEligible)
	require.Equal(t, "passed", row.SimulationStatus)
	require.Equal(t, materialStatusAvailable, row.MaterialStatus)
	target := coverageAssertionFor(row.Assertions, fixture.slot.Waiver.Assertion)
	require.NotNil(t, target)
	require.Equal(t, "waived", target.Status)
	require.Empty(t, target.Observations)
	require.NotNil(t, target.Waiver)
	require.Equal(t, *fixture.slot.Waiver, *target.Waiver)
	for _, assertion := range row.Assertions {
		if assertion.ID == target.ID {
			continue
		}
		require.Equal(t, "passed", assertion.Status, assertion.ID)
		require.Len(t, assertion.Observations, 1, assertion.ID)
		require.Equal(t, row.RunIDs[0], assertion.Observations[0].ExecutionID, assertion.ID)
	}

	report := fixture.coverage(row)
	require.Equal(t, "passed", report.Admission.Status)
	require.Zero(t, report.Admission.Passed)
	require.Equal(t, 1, report.Admission.Waived)
	require.Equal(t, len(fixture.slot.Assertions)-1, report.Admission.AssertionsPassed)
	require.Equal(t, 1, report.Admission.AssertionsWaived)
	require.Empty(t, report.Admission.Blockers)
	require.Equal(t, map[string]int{"passed": 1}, report.Counts)
	require.Equal(t, map[string]int{materialStatusAvailable: 1}, report.MaterialCounts)
}

func TestMaterialBackedQualifiedEvidenceRemainsPassed(t *testing.T) {
	fixture := newExecutedWaiverFixture(t)
	fixture.summary.Runs[0].Behavior.Assertions = append(fixture.summary.Runs[0].Behavior.Assertions, replay.BehaviorAssertion{
		ID: fixture.slot.Waiver.Assertion, ExecutionID: "execution-044", Observation: "complete effort receipt",
	})
	row := fixture.qualify(t, fixture.proof)
	require.Equal(t, "passed", row.Status)
	require.True(t, row.CoverageEligible)
	for _, assertion := range row.Assertions {
		require.Equal(t, "passed", assertion.Status, assertion.ID)
		require.Nil(t, assertion.Waiver, assertion.ID)
		require.Len(t, assertion.Observations, 1, assertion.ID)
	}
	report := fixture.coverage(row)
	require.Equal(t, "passed", report.Admission.Status)
	require.Equal(t, 1, report.Admission.Passed)
	require.Zero(t, report.Admission.Waived)
	require.Equal(t, len(fixture.slot.Assertions), report.Admission.AssertionsPassed)
	require.Zero(t, report.Admission.AssertionsWaived)
}

func TestMaterialBackedWaiverRejectsIncompleteOrMismatchedExecution(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*executedWaiverFixture)
	}{
		{name: "missing sibling", mutate: func(f *executedWaiverFixture) {
			f.summary.Runs[0].Behavior.Assertions = f.summary.Runs[0].Behavior.Assertions[1:]
		}},
		{name: "candidate target is malformed", mutate: func(f *executedWaiverFixture) {
			f.summary.Runs[0].Behavior.Assertions = append(f.summary.Runs[0].Behavior.Assertions, replay.BehaviorAssertion{
				ID: f.slot.Waiver.Assertion, ExecutionID: "execution-044",
			})
		}},
		{name: "extra unrelated assertion", mutate: func(f *executedWaiverFixture) {
			f.summary.Runs[0].Behavior.Assertions = append(f.summary.Runs[0].Behavior.Assertions, replay.BehaviorAssertion{
				ID: "unrelated", ExecutionID: "execution-044", Observation: "invented",
			})
		}},
		{name: "duplicate sibling", mutate: func(f *executedWaiverFixture) {
			f.summary.Runs[0].Behavior.Assertions = append(f.summary.Runs[0].Behavior.Assertions, f.summary.Runs[0].Behavior.Assertions[0])
		}},
		{name: "wrong behavior variant", mutate: func(f *executedWaiverFixture) {
			f.summary.Runs[0].Behavior.Variant = "other"
		}},
		{name: "wrong SDK revision", mutate: func(f *executedWaiverFixture) {
			f.summary.Runs[0].Behavior.SDKRevision = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		}},
		{name: "wrong behavior material", mutate: func(f *executedWaiverFixture) {
			f.summary.Runs[0].Behavior.Material.RecordingSHA256 = strings.Repeat("0", 64)
		}},
		{name: "incomplete behavior", mutate: func(f *executedWaiverFixture) {
			f.summary.Runs[0].Behavior.Complete = false
		}},
		{name: "failed run", mutate: func(f *executedWaiverFixture) { f.summary.Runs[0].Status = "failed" }},
		{name: "run error", mutate: func(f *executedWaiverFixture) { f.summary.Runs[0].Error = "failed" }},
		{name: "material error", mutate: func(f *executedWaiverFixture) { f.summary.Runs[0].MaterialError = "failed" }},
		{name: "protocol error", mutate: func(f *executedWaiverFixture) { f.summary.Runs[0].ProtocolError = "failed" }},
		{name: "bridge error", mutate: func(f *executedWaiverFixture) { f.summary.Runs[0].BridgeError = "failed" }},
		{name: "cleanup error", mutate: func(f *executedWaiverFixture) { f.summary.Runs[0].CleanupError = "failed" }},
		{name: "failed business", mutate: func(f *executedWaiverFixture) {
			f.summary.Runs[0].Business = json.RawMessage(`{"status":"failed"}`)
		}},
		{name: "replay incomplete", mutate: func(f *executedWaiverFixture) { f.summary.Runs[0].Replay.Complete = false }},
		{name: "replay not fully consumed", mutate: func(f *executedWaiverFixture) {
			f.summary.Runs[0].Replay.FullConsumption = false
		}},
		{name: "replay missing EOF", mutate: func(f *executedWaiverFixture) { f.summary.Runs[0].Replay.ClientEOF = false }},
		{name: "replay cleanup incomplete", mutate: func(f *executedWaiverFixture) {
			f.summary.Runs[0].Replay.CleanupComplete = false
		}},
		{name: "duplicate execution", mutate: func(f *executedWaiverFixture) {
			f.summary.Runs = append(f.summary.Runs, f.summary.Runs[0])
		}},
		{name: "wrong source kind", mutate: func(f *executedWaiverFixture) { f.summary.Runs[0].Source.Kind = "recording" }},
		{name: "wrong source id", mutate: func(f *executedWaiverFixture) { f.summary.Runs[0].Source.ID = "SDK-CASE-043" }},
		{name: "external source", mutate: func(f *executedWaiverFixture) { f.summary.Runs[0].Source.Provenance = "external" }},
		{name: "invalid source hash", mutate: func(f *executedWaiverFixture) { f.summary.Runs[0].Source.SHA256 = "wrong" }},
		{name: "wrong driver profile", mutate: func(f *executedWaiverFixture) { f.summary.Runs[0].Source.DriverProfile = "other" }},
		{name: "wrong descriptor", mutate: func(f *executedWaiverFixture) {
			f.summary.Runs[0].Material.DescriptorSHA256 = strings.Repeat("0", 64)
		}},
		{name: "wrong plan", mutate: func(f *executedWaiverFixture) {
			f.summary.Runs[0].Material.PlanSHA256 = strings.Repeat("0", 64)
		}},
		{name: "wrong manifest", mutate: func(f *executedWaiverFixture) {
			f.summary.Runs[0].Material.ManifestSHA256 = strings.Repeat("0", 64)
		}},
		{name: "wrong recording", mutate: func(f *executedWaiverFixture) {
			f.summary.Runs[0].Material.RecordingSHA256 = strings.Repeat("0", 64)
		}},
		{name: "wrong connections", mutate: func(f *executedWaiverFixture) {
			f.summary.Runs[0].Material.Connections = []string{"main"}
		}},
		{name: "wrong provider", mutate: func(f *executedWaiverFixture) { f.summary.Runs[0].Material.Provider = "claude" }},
		{name: "wrong case", mutate: func(f *executedWaiverFixture) { f.summary.Runs[0].Material.CaseID = "SDK-CASE-043" }},
		{name: "synthetic material", mutate: func(f *executedWaiverFixture) { f.summary.Runs[0].Material.Provenance = "synthetic" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newExecutedWaiverFixture(t)
			tc.mutate(&fixture)
			row := fixture.qualify(t, fixture.proof)
			require.NotEqual(t, "waived", row.Status)
			require.NotEqual(t, "passed", row.Status)
			require.False(t, row.CoverageEligible)
		})
	}
}

func TestMaterialBackedWaiverReloadsCurrentCatalog(t *testing.T) {
	fixture := newExecutedWaiverFixture(t)
	changed := *fixture.slot.Binding.BaselineMaterial
	changed.RecordingSHA256 = strings.Repeat("0", 64)
	fixture.slot.Binding.BaselineMaterial = &changed
	fixture.proof.RecordingSHA256 = changed.RecordingSHA256
	fixture.summary.Runs[0].Material.RecordingSHA256 = changed.RecordingSHA256
	fixture.summary.Runs[0].Behavior.Material.RecordingSHA256 = changed.RecordingSHA256

	require.False(t, validAdmissionWaiverForSelection(*fixture.slot.Waiver, fixture.slot.BehaviorSelection))
	row := fixture.qualify(t, fixture.proof)
	require.NotEqual(t, "waived", row.Status)
	require.NotEqual(t, "passed", row.Status)
	require.False(t, row.CoverageEligible)
}

func TestMaterialBackedWaiverRejectsWrongPolicyAndProof(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*executedWaiverFixture)
	}{
		{name: "moved assertion", mutate: func(f *executedWaiverFixture) {
			changed := *f.slot.Waiver
			changed.Assertion = "resume-model"
			f.slot.Waiver = &changed
		}},
		{name: "wrong provider", mutate: func(f *executedWaiverFixture) {
			changed := *f.slot.Waiver
			changed.Provider = "codex"
			f.slot.Waiver = &changed
		}},
		{name: "wrong case", mutate: func(f *executedWaiverFixture) {
			changed := *f.slot.Waiver
			changed.Case = "conversation.follow-up"
			f.slot.Waiver = &changed
		}},
		{name: "wrong variant", mutate: func(f *executedWaiverFixture) {
			changed := *f.slot.Waiver
			changed.Variant = "other"
			f.slot.Waiver = &changed
		}},
		{name: "empty metadata", mutate: func(f *executedWaiverFixture) {
			changed := *f.slot.Waiver
			changed.Evidence = ""
			f.slot.Waiver = &changed
		}},
		{name: "wrong baseline material", mutate: func(f *executedWaiverFixture) {
			changed := *f.slot.Binding.BaselineMaterial
			changed.RecordingSHA256 = strings.Repeat("0", 64)
			f.slot.Binding.BaselineMaterial = &changed
		}},
		{name: "wrong proof material id", mutate: func(f *executedWaiverFixture) {
			f.proof.MaterialID = "SDK-CASE-043"
		}},
		{name: "wrong proof status", mutate: func(f *executedWaiverFixture) {
			f.proof.Verification = "failed"
		}},
		{name: "wrong proof plan", mutate: func(f *executedWaiverFixture) {
			f.proof.PlanSHA256 = strings.Repeat("0", 64)
		}},
		{name: "wrong proof manifest", mutate: func(f *executedWaiverFixture) {
			f.proof.ManifestSHA256 = strings.Repeat("0", 64)
		}},
		{name: "wrong proof recording", mutate: func(f *executedWaiverFixture) {
			f.proof.RecordingSHA256 = strings.Repeat("0", 64)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newExecutedWaiverFixture(t)
			tc.mutate(&fixture)
			row := fixture.qualify(t, fixture.proof)
			require.NotEqual(t, "waived", row.Status)
			require.NotEqual(t, "passed", row.Status)
		})
	}

	fixture := newExecutedWaiverFixture(t)
	fixture.summary.Runs[0].Behavior.Assertions = append(fixture.summary.Runs[0].Behavior.Assertions, replay.BehaviorAssertion{
		ID: fixture.slot.Waiver.Assertion, ExecutionID: "execution-044", Observation: "complete effort receipt",
	})
	row := fixture.qualify(t, fixture.proof)
	require.Equal(t, "passed", row.Status, "a current qualified observation wins over the waiver")
	require.True(t, row.CoverageEligible)
}

func TestMaterialBackedSingleCaseNeverConsumesWaiver(t *testing.T) {
	fixture := newExecutedWaiverFixture(t)
	fixture.summaryContract.Scope = scopeSingleCase
	row := fixture.qualifySingleCase(t, false)
	require.NotEqual(t, "waived", row.Status)
	require.NotEqual(t, "passed", row.Status)
	require.False(t, row.CoverageEligible)
}

func (f executedWaiverFixture) qualifySingleCase(t *testing.T, allow bool) coverageRow {
	t.Helper()
	slot := f.slot
	row := coverageRow{
		BehaviorRef: slot.BehaviorRef, Provider: slot.Provider, CaseID: slot.Binding.MaterialID,
		Tier: "admission", Committed: true, Binding: slot.Binding.Mode, BindingReason: slot.Binding.Reason,
		OfficialMaterial: slot.Binding.BaselineMaterial, Verification: "passed", Adoption: "admitted",
		Artifact: "single", Output: "single", Assertions: requiredCoverageAssertions(slot),
	}
	result := cloneSummary(t, f.summary)
	completeCoverageRow(&row, result, nil)
	qualifyBuiltinReplay(&row, result, slot, f.proof, f.summaryContract, f.sdk, allow)
	row.Status = coverageStatus(row)
	return row
}

func TestExecutedWaiverReadbackRequiresExactCurrentFacts(t *testing.T) {
	fixture := newExecutedWaiverFixture(t)
	row := fixture.qualify(t, fixture.proof)
	base := fixture.coverage(row)
	path := filepath.Join(t.TempDir(), "valid.json")
	require.NoError(t, writeJSON(path, base))
	read, err := readCoverageReport(path, fixture.fullContract, []coverageSlot{fixture.slot})
	require.NoError(t, err)
	require.Equal(t, "waived", read.Cases[0].Status)
	require.Equal(t, "passed", read.Admission.Status)
	require.Equal(t, 1, read.Admission.Waived)
	require.Equal(t, 1, read.Admission.AssertionsWaived)

	counts := cloneCoverage(t, base)
	counts.Admission = admissionCoverage{Status: "blocked", Passed: 99, Waived: 99, AssertionsPassed: 99, AssertionsWaived: 99}
	counts.Counts = map[string]int{"forged": 99}
	path = filepath.Join(t.TempDir(), "counts.json")
	require.NoError(t, writeJSON(path, counts))
	read, err = readCoverageReport(path, fixture.fullContract, []coverageSlot{fixture.slot})
	require.NoError(t, err)
	require.Equal(t, "passed", read.Admission.Status)
	require.Equal(t, 1, read.Admission.Waived)
	require.Equal(t, map[string]int{"passed": 1}, read.Counts)

	for _, tc := range []struct {
		name   string
		mutate func(*coverage)
		policy []coverageSlot
	}{
		{name: "policy revoked", policy: []coverageSlot{withoutWaiver(fixture.slot)}},
		{name: "policy changed", policy: []coverageSlot{withWaiverReason(fixture.slot, "changed")}},
		{name: "fake passed", mutate: func(r *coverage) {
			r.Cases[0].Status = "passed"
			assertion := coverageAssertionFor(r.Cases[0].Assertions, fixture.slot.Waiver.Assertion)
			assertion.Status = "passed"
			assertion.Waiver = nil
		}},
		{name: "coverage eligible", mutate: func(r *coverage) { r.Cases[0].CoverageEligible = true }},
		{name: "replay unverified", mutate: func(r *coverage) { r.Cases[0].ReplayVerified = false }},
		{name: "simulation unverified", mutate: func(r *coverage) { r.Cases[0].SimulationStatus = "unverified" }},
		{name: "material unavailable", mutate: func(r *coverage) { r.Cases[0].MaterialStatus = materialStatusUnavailable }},
		{name: "verification mismatch", mutate: func(r *coverage) { r.Cases[0].Verification = "failed" }},
		{name: "adoption mismatch", mutate: func(r *coverage) { r.Cases[0].Adoption = "missing" }},
		{name: "binding reason", mutate: func(r *coverage) { r.Cases[0].BindingReason = "other" }},
		{name: "artifact", mutate: func(r *coverage) { r.Cases[0].Artifact = "" }},
		{name: "output", mutate: func(r *coverage) { r.Cases[0].Output = "" }},
		{name: "run", mutate: func(r *coverage) { r.Cases[0].RunIDs = nil }},
		{name: "session", mutate: func(r *coverage) { r.Cases[0].SessionIDs = nil }},
		{name: "duplicate run", mutate: func(r *coverage) {
			r.Cases[0].RunIDs = append(r.Cases[0].RunIDs, r.Cases[0].RunIDs[0])
		}},
		{name: "target observation", mutate: func(r *coverage) {
			assertion := coverageAssertionFor(r.Cases[0].Assertions, fixture.slot.Waiver.Assertion)
			assertion.Observations = []assertionObservation{{BehaviorAssertion: replay.BehaviorAssertion{
				ID: assertion.ID, ExecutionID: r.Cases[0].RunIDs[0], Observation: "invented",
			}, Policy: "preserve"}}
		}},
		{name: "missing target waiver", mutate: func(r *coverage) {
			coverageAssertionFor(r.Cases[0].Assertions, fixture.slot.Waiver.Assertion).Waiver = nil
		}},
		{name: "orphan sibling waiver", mutate: func(r *coverage) {
			for i := range r.Cases[0].Assertions {
				if r.Cases[0].Assertions[i].Status == "passed" {
					waiverCopy := *fixture.slot.Waiver
					r.Cases[0].Assertions[i].Waiver = &waiverCopy
					break
				}
			}
		}},
		{name: "wrong waiver provider", mutate: func(r *coverage) {
			coverageAssertionFor(r.Cases[0].Assertions, fixture.slot.Waiver.Assertion).Waiver.Provider = "codex"
		}},
		{name: "wrong waiver case", mutate: func(r *coverage) {
			coverageAssertionFor(r.Cases[0].Assertions, fixture.slot.Waiver.Assertion).Waiver.Case = "other"
		}},
		{name: "wrong waiver variant", mutate: func(r *coverage) {
			coverageAssertionFor(r.Cases[0].Assertions, fixture.slot.Waiver.Assertion).Waiver.Variant = "other"
		}},
		{name: "wrong waiver assertion", mutate: func(r *coverage) {
			coverageAssertionFor(r.Cases[0].Assertions, fixture.slot.Waiver.Assertion).Waiver.Assertion = "other"
		}},
		{name: "wrong waiver version", mutate: func(r *coverage) {
			coverageAssertionFor(r.Cases[0].Assertions, fixture.slot.Waiver.Assertion).Waiver.AgentVersion = "1.6.2"
		}},
		{name: "wrong waiver reason", mutate: func(r *coverage) {
			coverageAssertionFor(r.Cases[0].Assertions, fixture.slot.Waiver.Assertion).Waiver.Reason = "other"
		}},
		{name: "wrong waiver evidence", mutate: func(r *coverage) {
			coverageAssertionFor(r.Cases[0].Assertions, fixture.slot.Waiver.Assertion).Waiver.Evidence = "other"
		}},
		{name: "wrong waiver revoke", mutate: func(r *coverage) {
			coverageAssertionFor(r.Cases[0].Assertions, fixture.slot.Waiver.Assertion).Waiver.RevokeWhen = "other"
		}},
		{name: "wrong material descriptor", mutate: func(r *coverage) {
			r.Cases[0].Material.DescriptorSHA256 = strings.Repeat("0", 64)
		}},
		{name: "wrong material plan", mutate: func(r *coverage) {
			r.Cases[0].Material.PlanSHA256 = strings.Repeat("0", 64)
		}},
		{name: "wrong material manifest", mutate: func(r *coverage) {
			r.Cases[0].Material.ManifestSHA256 = strings.Repeat("0", 64)
		}},
		{name: "wrong material recording", mutate: func(r *coverage) {
			r.Cases[0].Material.RecordingSHA256 = strings.Repeat("0", 64)
		}},
		{name: "wrong material connections", mutate: func(r *coverage) {
			r.Cases[0].Material.Connections = []string{"main"}
		}},
		{name: "wrong material provider", mutate: func(r *coverage) { r.Cases[0].Material.Provider = "claude" }},
		{name: "wrong material case", mutate: func(r *coverage) { r.Cases[0].Material.CaseID = "SDK-CASE-043" }},
		{name: "wrong material provenance", mutate: func(r *coverage) { r.Cases[0].Material.Provenance = "synthetic" }},
		{name: "wrong official material", mutate: func(r *coverage) {
			r.Cases[0].OfficialMaterial.RecordingSHA256 = strings.Repeat("0", 64)
		}},
		{name: "wrong source kind", mutate: func(r *coverage) { r.Cases[0].Source.Kind = "recording" }},
		{name: "wrong source id", mutate: func(r *coverage) { r.Cases[0].Source.ID = "SDK-CASE-043" }},
		{name: "wrong source provenance", mutate: func(r *coverage) { r.Cases[0].Source.Provenance = "external" }},
		{name: "invalid source digest", mutate: func(r *coverage) { r.Cases[0].Source.SHA256 = "invalid" }},
		{name: "wrong source driver", mutate: func(r *coverage) { r.Cases[0].Source.DriverProfile = "other" }},
		{name: "row error", mutate: func(r *coverage) { r.Cases[0].Error = "failed" }},
		{name: "material error", mutate: func(r *coverage) { r.Cases[0].MaterialError = "failed" }},
		{name: "protocol error", mutate: func(r *coverage) { r.Cases[0].ProtocolError = "failed" }},
		{name: "bridge error", mutate: func(r *coverage) { r.Cases[0].BridgeError = "failed" }},
		{name: "cleanup error", mutate: func(r *coverage) { r.Cases[0].CleanupError = "failed" }},
		{name: "coverage note", mutate: func(r *coverage) { r.Cases[0].CoverageNote = "failed" }},
		{name: "missing reason", mutate: func(r *coverage) { r.Cases[0].MissingReason = "failed" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report := cloneCoverage(t, base)
			if tc.mutate != nil {
				tc.mutate(&report)
			}
			slots := tc.policy
			if slots == nil {
				slots = []coverageSlot{fixture.slot}
			}
			path := filepath.Join(t.TempDir(), "coverage.json")
			require.NoError(t, writeJSON(path, report))
			read, err := readCoverageReport(path, fixture.fullContract, slots)
			require.NoError(t, err)
			require.Equal(t, "unverified", read.Admission.Status)
		})
	}
}

func withWaiverReason(slot coverageSlot, reason string) coverageSlot {
	changed := *slot.Waiver
	changed.Reason = reason
	slot.Waiver = &changed
	return slot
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
