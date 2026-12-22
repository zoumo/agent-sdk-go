package simulate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/zoumo/agent-sdk-go/replay"
)

type coverageSlot struct {
	replay.BehaviorSelection
	Tier      string
	Committed bool
	Waiver    *replay.BehaviorAdmissionWaiver
}

func acceptanceSlots(snapshot *replay.BehaviorCatalogSnapshot) ([]coverageSlot, error) {
	required := make(map[replay.BehaviorAdmissionItem]bool, len(snapshot.Admission.Items))
	for _, item := range snapshot.Admission.Items {
		if required[item] {
			return nil, fmt.Errorf("duplicate admission item %s/%s", item.Provider, item.BehaviorRef)
		}
		required[item] = true
	}
	slots := make([]coverageSlot, 0, len(required))
	for _, item := range snapshot.Admission.Items {
		selected, err := snapshot.Resolve(item.Provider, item.Case, item.Variant)
		if err != nil {
			return nil, err
		}
		waiver, err := admissionWaiverFor(snapshot.Admission.Waivers, selected)
		if err != nil {
			return nil, err
		}
		slots = append(slots, coverageSlot{BehaviorSelection: selected, Tier: "admission", Waiver: waiver})
	}
	for _, behavior := range snapshot.Cases {
		for _, execution := range behavior.Executions {
			ref := replay.BehaviorRef{Case: behavior.Key, Variant: execution.Variant}
			for _, provider := range slices.Sorted(maps.Keys(execution.Bindings)) {
				if required[replay.BehaviorAdmissionItem{Provider: provider, BehaviorRef: ref}] {
					continue
				}
				selected, err := snapshot.Resolve(provider, ref.Case, ref.Variant)
				if err != nil {
					return nil, err
				}
				slots = append(slots, coverageSlot{BehaviorSelection: selected, Tier: "capability"})
			}
		}
	}
	return slots, markCommitments(slots)
}

type coverageSource struct {
	Kind               string `json:"kind,omitempty"`
	ID                 string `json:"id,omitempty"`
	SHA256             string `json:"sha256,omitempty"`
	Provenance         string `json:"provenance,omitempty"`
	DriverProfile      string `json:"driverProfile,omitempty"`
	SelectedProvenance string `json:"selectedProvenance,omitempty"`
}

type coverageMaterial struct {
	DescriptorSHA256 string   `json:"descriptorSHA256,omitempty"`
	ID               string   `json:"id,omitempty"`
	Kind             string   `json:"kind,omitempty"`
	Action           string   `json:"action,omitempty"`
	Provider         string   `json:"provider,omitempty"`
	CaseID           string   `json:"caseId,omitempty"`
	Provenance       string   `json:"provenance,omitempty"`
	PlanSHA256       string   `json:"planSHA256,omitempty"`
	ManifestSHA256   string   `json:"manifestSHA256,omitempty"`
	RecordingSHA256  string   `json:"recordingSHA256,omitempty"`
	Connections      []string `json:"connections,omitempty"`
}

func (m coverageMaterial) identity() replay.BehaviorMaterialIdentity {
	return replay.BehaviorMaterialIdentity{
		ID: m.ID, PlanSHA256: m.PlanSHA256, ManifestSHA256: m.ManifestSHA256, RecordingSHA256: m.RecordingSHA256,
	}
}

type coverageRow struct {
	replay.BehaviorRef
	Assertions       []coverageAssertion      `json:"assertions"`
	Artifact         string                   `json:"artifact,omitempty"`
	OfficialMaterial *replay.BehaviorMaterial `json:"officialMaterial,omitempty"`
	Provider         string                   `json:"provider"`
	CaseID           string                   `json:"caseId"`
	Tier             string                   `json:"tier"`
	Committed        bool                     `json:"committed"`
	ReplayVerified   bool                     `json:"replayVerified"`
	Binding          string                   `json:"binding"`
	BindingReason    string                   `json:"bindingReason,omitempty"`
	Status           string                   `json:"status"`
	Verification     string                   `json:"verification"`
	Adoption         string                   `json:"adoption"`
	Source           coverageSource           `json:"source"`
	Material         coverageMaterial         `json:"material"`
	MaterialStatus   string                   `json:"materialStatus"`
	MissingReason    string                   `json:"missingReason,omitempty"`
	SimulationStatus string                   `json:"simulationStatus"`
	CoverageEligible bool                     `json:"coverageEligible"`
	CoverageNote     string                   `json:"coverageNote,omitempty"`
	Output           string                   `json:"output,omitempty"`
	Error            string                   `json:"error,omitempty"`
	MaterialError    string                   `json:"materialError,omitempty"`
	ProtocolError    string                   `json:"protocolError,omitempty"`
	BridgeError      string                   `json:"bridgeError,omitempty"`
	CleanupError     string                   `json:"cleanupError,omitempty"`
	SessionIDs       []string                 `json:"sessionIds,omitempty"`
	RunIDs           []string                 `json:"runIds,omitempty"`
}

type coverageSelection struct {
	Behaviors  []replay.BehaviorRef `json:"behaviors,omitempty"`
	Provider   string               `json:"provider"`
	CaseID     string               `json:"caseId"`
	Provenance string               `json:"provenance,omitempty"`
	PlanSHA256 string               `json:"planSHA256,omitempty"`
}

type coverage struct {
	reportContract
	SchemaVersion    int                `json:"schemaVersion"`
	Matrix           coverageMatrix     `json:"matrix"`
	Tool             toolIdentity       `json:"tool"`
	SDK              sdkBuildIdentity   `json:"sdk"`
	Selection        *coverageSelection `json:"selection,omitempty"`
	Regression       admissionCoverage  `json:"regression"`
	Admission        admissionCoverage  `json:"admission"`
	CapabilityCounts map[string]int     `json:"capabilityCounts"`
	Cases            []coverageRow      `json:"cases"`
	Counts           map[string]int     `json:"counts"`
	MaterialCounts   map[string]int     `json:"materialCounts"`
}

type coverageMatrix struct {
	Cases                int `json:"cases"`
	Slots                int `json:"slots"`
	AdmissionCases       int `json:"admissionCases"`
	AdmissionSlots       int `json:"admissionSlots"`
	AdmissionAssertions  int `json:"admissionAssertions"`
	RegressionSlots      int `json:"regressionSlots"`
	RegressionAssertions int `json:"regressionAssertions"`
	CapabilitySlots      int `json:"capabilitySlots"`
}

type admissionCoverage struct {
	Status           string             `json:"status"`
	Passed           int                `json:"passed"`
	Waived           int                `json:"waived"`
	AssertionsPassed int                `json:"assertionsPassed"`
	AssertionsWaived int                `json:"assertionsWaived"`
	Blockers         []admissionBlocker `json:"blockers"`
}

type admissionBlocker struct {
	replay.BehaviorRef
	Provider  string `json:"provider"`
	CaseID    string `json:"caseId"`
	Assertion string `json:"assertion,omitempty"`
	Status    string `json:"status"`
	Reason    string `json:"reason"`
}

type externalSelection struct {
	slot      coverageSlot
	selection coverageSelection
}

func gate(ctx context.Context, tool toolIdentity, o options, snapshot *replay.BehaviorCatalogSnapshot) error {
	slots, err := acceptanceSlots(snapshot)
	if err != nil {
		return err
	}
	var external *externalSelection
	if o.Recording != "" {
		external, err = selectExternalRecording(o.Recording, slots)
		if err != nil {
			return err
		}
	}
	report := newCoverageReport(tool, o, snapshot, slots, external)
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range o.Jobs {
		wg.Go(func() {
			for i := range jobs {
				slot := slots[i]
				var proof replay.BehaviorSourceEvidence
				var evidenceErr error
				if external == nil || external.slot.BehaviorIdentity == slot.BehaviorIdentity {
					proof, evidenceErr = replay.BuiltinBehaviorEvidence(slot.Provider, slot.BehaviorRef)
				}
				report.Cases[i] = evaluateSlot(ctx, tool, o, slot, proof, evidenceErr, external, report.reportContract)
			}
		})
	}
	for i := range slots {
		jobs <- i
	}
	close(jobs)
	wg.Wait()

	summarizeCoverage(&report)
	if report.Scope == scopeFullMatrix && !report.SDK.Matches(report.SDKRevision) {
		report.Admission.Status = "unverified"
		report.Regression.Status = "unverified"
	}
	gateErr := coverageGateError(report)
	return errors.Join(gateErr, writeJSON(filepath.Join(o.Output, "coverage.json"), report))
}

func coverageGateError(report coverage) error {
	var gateErr error
	if report.Admission.Status != "passed" {
		gateErr = fmt.Errorf("admission %s: %d/%d execution items passed, %d waived; %d blockers in coverage.json",
			report.Admission.Status, report.Admission.Passed, report.Matrix.AdmissionSlots,
			report.Admission.Waived, len(report.Admission.Blockers))
	}
	if report.Regression.Status != "passed" {
		gateErr = errors.Join(gateErr, fmt.Errorf("regression %s: %d/%d committed optional items passed; %d blockers in coverage.json",
			report.Regression.Status, report.Regression.Passed, report.Matrix.RegressionSlots, len(report.Regression.Blockers)))
	}
	return gateErr
}

func newCoverageReport(tool toolIdentity, o options, snapshot *replay.BehaviorCatalogSnapshot, slots []coverageSlot, external *externalSelection) coverage {
	matrix := coverageMatrix{Cases: len(snapshot.Cases), Slots: len(slots), AdmissionSlots: len(snapshot.Admission.Items)}
	admissionCases := make(map[string]bool)
	for _, slot := range slots {
		if slot.Tier == "admission" {
			admissionCases[slot.Case] = true
			matrix.AdmissionAssertions += len(slot.Assertions)
		} else if slot.Committed {
			matrix.RegressionSlots++
			matrix.RegressionAssertions += len(slot.Assertions)
		}
	}
	matrix.AdmissionCases = len(admissionCases)
	matrix.CapabilitySlots = matrix.Slots - matrix.AdmissionSlots
	report := coverage{
		reportContract: newReportContract(snapshot, tool.ModuleRevision, scopeFullMatrix),
		SchemaVersion:  coverageSchemaVersion, Matrix: matrix, Tool: tool, SDK: o.SDK,
		Cases: make([]coverageRow, len(slots)),
	}
	if external != nil {
		report.Scope = scopeExternalRecording
		report.Selection = &external.selection
	}
	return report
}

func selectExternalRecording(path string, slots []coverageSlot) (*externalSelection, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("--recording must be absolute")
	}
	raw, err := os.ReadFile(filepath.Join(path, "plan.json"))
	if err != nil {
		return nil, fmt.Errorf("read external recording plan: %w", err)
	}
	var plan struct {
		Provider   string                   `json:"provider"`
		CaseID     string                   `json:"caseId"`
		Provenance string                   `json:"provenance"`
		Behavior   *replay.BehaviorIdentity `json:"behavior"`
	}
	if err := json.Unmarshal(raw, &plan); err != nil {
		return nil, fmt.Errorf("external recording plan: %w", err)
	}
	var selected *externalSelection
	for _, slot := range slots {
		if slot.Provider != plan.Provider || slot.Binding.MaterialID != plan.CaseID ||
			(plan.Behavior != nil && !slot.MatchesRecordedBehavior(*plan.Behavior)) {
			continue
		}
		if selected == nil {
			selected = &externalSelection{slot: slot, selection: coverageSelection{
				Provider: plan.Provider, CaseID: plan.CaseID, Provenance: plan.Provenance, PlanSHA256: digest(raw),
			}}
		}
		selected.selection.Behaviors = append(selected.selection.Behaviors, slot.BehaviorRef)
	}
	if selected == nil {
		return nil, fmt.Errorf("external recording %s/%s is absent from the acceptance matrix", plan.Provider, plan.CaseID)
	}
	return selected, nil
}

func evaluateSlot(ctx context.Context, tool toolIdentity, o options, slot coverageSlot,
	proof replay.BehaviorSourceEvidence, evidenceErr error, external *externalSelection, contract reportContract,
) (row coverageRow) {
	allowAdmissionWaiver := contract.Scope == scopeFullMatrix
	row = coverageRow{
		BehaviorRef: slot.BehaviorRef, Provider: slot.Provider, CaseID: slot.Binding.MaterialID, Tier: slot.Tier, Committed: slot.Committed,
		Binding: slot.Binding.Mode, BindingReason: slot.Binding.Reason, OfficialMaterial: slot.Binding.BaselineMaterial,
		Verification: "unknown", Adoption: "unknown", MaterialStatus: materialStatusNotEvaluated, SimulationStatus: "unverified",
	}
	row.Assertions = requiredCoverageAssertions(slot)
	defer func() {
		row.Status = coverageStatus(row)
		for i := range row.Assertions {
			if row.Assertions[i].Status == "" {
				row.Assertions[i].Status = row.Status
				row.Assertions[i].Reason = row.blockerReason()
			}
		}
	}()

	if proof.Verification != "" {
		row.Verification = proof.Verification
	}
	if proof.Adoption != "" {
		row.Adoption = proof.Adoption
	}
	source := sourceSelection{Provider: slot.Provider, Behavior: &slot.BehaviorSelection}
	if external != nil {
		if external.slot.BehaviorIdentity != slot.BehaviorIdentity {
			row.MissingReason = "outside external-recording selection"
			return row
		}
		source = sourceSelection{Recording: o.Recording}
	} else {
		if evidenceErr != nil {
			row.MaterialStatus = materialStatusInvalid
			row.MaterialError = evidenceErr.Error()
			return row
		}
		if contract.Scope == scopeFullMatrix && validAdmissionWaiverEvidence(slot, proof) {
			applyAdmissionWaiver(&row, *slot.Waiver, proof.MissingReason)
			return row
		}
		if !hasBuiltinCandidate(&row, proof, evidenceErr) {
			return row
		}
	}
	child := o
	// Use short output paths for the SDK process and Unix socket path limits.
	// Legacy artifacts for non-split cases retain their original directory.
	row.Artifact = slot.Provider + "-" + slot.Binding.MaterialID
	if slot.SharedMaterial {
		row.Artifact += "-" + digest([]byte(slot.BehaviorRef.String()))[:8]
	}
	if external != nil {
		row.Artifact = slot.Provider + "-" + slot.Binding.MaterialID
	}
	child.Output = filepath.Join(o.Output, row.Artifact)
	row.Output = child.Output
	if err := os.Mkdir(child.Output, 0o700); err != nil {
		row.MaterialStatus = materialStatusInvalid
		row.MaterialError = err.Error()
		return row
	}
	contract.Scope = scopeSingleCase
	if external != nil {
		contract.Scope = scopeExternalRecording
	}
	simulationErr := simulate(ctx, tool, child, source, contract)
	var result summary
	if err := readJSON(filepath.Join(child.Output, "summary.json"), &result); err != nil {
		row.Error = errors.Join(simulationErr, err).Error()
		row.MaterialStatus = materialStatusInvalid
		row.MaterialError = err.Error()
		return row
	}
	completeCoverageRow(&row, result, simulationErr)
	if external != nil {
		row.CoverageNote = "external recording is diagnostic evidence"
		row.Source.SelectedProvenance = external.selection.Provenance
		return row
	}
	if row.MaterialStatus == materialStatusAvailable {
		qualifyBuiltinReplay(&row, result, slot, proof, contract, o.SDK, allowAdmissionWaiver)
	}
	return row
}

func hasBuiltinCandidate(row *coverageRow, proof replay.BehaviorSourceEvidence, evidenceErr error) bool {
	if row.Binding != "live-selected-path" {
		return false
	}
	if evidenceErr != nil {
		row.MaterialStatus = materialStatusInvalid
		row.MaterialError = evidenceErr.Error()
		return false
	}
	if proof.Verification == "passed" && proof.Adoption == "admitted" {
		return true
	}
	row.MaterialStatus = materialStatusUnavailable
	row.MissingReason = proof.MissingReason
	if row.MissingReason == "" {
		row.MissingReason = "no verified and adopted builtin material"
	}
	return false
}

func completeCoverageRow(row *coverageRow, result summary, simulationErr error) {
	row.SimulationStatus = result.Status
	if simulationErr != nil {
		row.SimulationStatus = "failed"
		row.Error = simulationErr.Error()
	} else {
		row.Error = result.Error
	}
	if len(result.Runs) == 0 {
		row.MaterialStatus = materialStatusInvalid
		row.MaterialError = "single-case runner produced no prepared session result"
		return
	}
	var materialErrors, protocolErrors, bridgeErrors, cleanupErrors []string
	statuses := map[string]bool{}
	for i, run := range result.Runs {
		if i == 0 || row.Source.Kind == "" {
			row.Source = run.Source
		}
		row.Material = run.Material
		statuses[run.MaterialStatus] = true
		if run.MaterialError != "" {
			materialErrors = append(materialErrors, run.MaterialError)
		}
		if run.ProtocolError != "" {
			protocolErrors = append(protocolErrors, run.ProtocolError)
		}
		if run.BridgeError != "" {
			bridgeErrors = append(bridgeErrors, run.BridgeError)
		}
		if run.CleanupError != "" {
			cleanupErrors = append(cleanupErrors, run.CleanupError)
		}
		if run.SessionID != "" {
			row.SessionIDs = append(row.SessionIDs, run.SessionID)
		}
		if run.RunID != "" {
			row.RunIDs = append(row.RunIDs, run.RunID)
		}
	}
	row.MaterialError = strings.Join(uniqueStrings(materialErrors), "; ")
	row.ProtocolError = strings.Join(uniqueStrings(protocolErrors), "; ")
	row.BridgeError = strings.Join(uniqueStrings(bridgeErrors), "; ")
	row.CleanupError = strings.Join(uniqueStrings(cleanupErrors), "; ")
	switch {
	case statuses[materialStatusInvalid]:
		row.MaterialStatus = materialStatusInvalid
	case statuses[materialStatusUnavailable]:
		row.MaterialStatus = materialStatusUnavailable
	case len(statuses) == 1 && statuses[materialStatusAvailable]:
		row.MaterialStatus = materialStatusAvailable
	default:
		row.MaterialStatus = materialStatusInvalid
		row.MaterialError = "single-case runner did not report material status"
	}
	if row.MaterialStatus == materialStatusUnavailable && row.CleanupError == "" {
		row.SimulationStatus = "unverified"
		row.MissingReason = row.MaterialError
		if row.MissingReason == "" {
			row.MissingReason = row.Error
		}
	}
}

func coverageStatus(row coverageRow) string {
	switch {
	case isWaivedCoverageRow(row):
		return "waived"
	case row.Binding == "planned" || row.Binding == "unsupported":
		return row.Binding
	case row.Verification == "failed", row.SimulationStatus == "failed",
		row.MaterialStatus == materialStatusInvalid, row.MaterialError != "",
		row.Error != "", row.ProtocolError != "", row.BridgeError != "", row.CleanupError != "":
		return "failed"
	case row.Binding == "live-selected-path" && row.CoverageEligible &&
		row.Verification == "passed" && row.Adoption == "admitted" &&
		row.MaterialStatus == materialStatusAvailable && row.SimulationStatus == "passed":
		if row.Tier == "admission" {
			return "passed"
		}
		return "supported"
	default:
		return "unverified"
	}
}

func uniqueStrings(values []string) []string {
	seen := make(map[string]bool, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		result = append(result, value)
	}
	return result
}

func summarizeCoverage(report *coverage) {
	report.Admission = admissionCoverage{Status: "unverified", Blockers: []admissionBlocker{}}
	report.Regression = admissionCoverage{Status: "unverified", Blockers: []admissionBlocker{}}
	report.CapabilityCounts = map[string]int{"supported": 0, "planned": 0, "unsupported": 0, "unverified": 0, "failed": 0}
	report.Counts = map[string]int{}
	report.MaterialCounts = map[string]int{}
	for _, row := range report.Cases {
		report.Counts[row.SimulationStatus]++
		report.MaterialCounts[row.MaterialStatus]++
		if row.Tier == "capability" {
			report.CapabilityCounts[row.Status]++
			if row.Committed {
				report.Regression.record(row, "supported")
			}
			continue
		}
		report.Admission.record(row, "passed")
	}
	if report.Scope == scopeFullMatrix {
		if report.Matrix.AdmissionSlots > 0 {
			report.Admission.settle(report.Matrix.AdmissionSlots, report.Matrix.AdmissionAssertions)
		} else {
			report.Admission.Status = "blocked"
		}
		report.Regression.settle(report.Matrix.RegressionSlots, report.Matrix.RegressionAssertions)
	}
}

func (result *admissionCoverage) record(row coverageRow, success string) {
	if row.Status == success {
		result.Passed++
	} else if success == "passed" && row.Status == "waived" {
		result.Waived++
	}
	for _, assertion := range row.Assertions {
		if assertion.Status == "passed" {
			result.AssertionsPassed++
			continue
		}
		if success == "passed" && row.Status == "waived" && assertion.Status == "waived" {
			result.AssertionsWaived++
			continue
		}
		result.Blockers = append(result.Blockers, admissionBlocker{
			BehaviorRef: row.BehaviorRef, Provider: row.Provider, CaseID: row.CaseID,
			Assertion: assertion.ID, Status: assertion.Status, Reason: assertion.Reason,
		})
	}
}

func (result *admissionCoverage) settle(slots, assertions int) {
	result.Status = "blocked"
	if slots > 0 && assertions > 0 && result.Passed+result.Waived == slots &&
		result.AssertionsPassed+result.AssertionsWaived == assertions && len(result.Blockers) == 0 {
		result.Status = "passed"
	}
}

func (row coverageRow) blockerReason() string {
	reason := strings.Join(uniqueStrings([]string{
		row.MissingReason, row.CoverageNote, row.MaterialError, row.Error, row.BindingReason,
	}), "; ")
	if reason == "" {
		return "no complete SDK assertion with verified and adopted builtin material"
	}
	return reason
}
