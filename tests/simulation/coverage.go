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

const coverageSchemaVersion = 3

type coverageSlot struct {
	Provider      string
	CaseID        string
	Tier          string
	Binding       string
	BindingReason string
}

func acceptanceSlots(cases []replay.CatalogCase) []coverageSlot {
	var slots []coverageSlot
	for _, c := range cases {
		for _, provider := range slices.Sorted(maps.Keys(c.Bindings)) {
			binding := c.Bindings[provider]
			slots = append(slots, coverageSlot{
				Provider: provider, CaseID: c.ID, Tier: c.Tier,
				Binding: binding.Mode, BindingReason: binding.Reason,
			})
		}
	}
	return slots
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
	ID              string   `json:"id,omitempty"`
	Kind            string   `json:"kind,omitempty"`
	Action          string   `json:"action,omitempty"`
	Provider        string   `json:"provider,omitempty"`
	CaseID          string   `json:"caseId,omitempty"`
	Provenance      string   `json:"provenance,omitempty"`
	PlanSHA256      string   `json:"planSHA256,omitempty"`
	ManifestSHA256  string   `json:"manifestSHA256,omitempty"`
	RecordingSHA256 string   `json:"recordingSHA256,omitempty"`
	Connections     []string `json:"connections,omitempty"`
}

type coverageRow struct {
	Provider         string           `json:"provider"`
	CaseID           string           `json:"caseId"`
	Tier             string           `json:"tier"`
	Binding          string           `json:"binding"`
	BindingReason    string           `json:"bindingReason,omitempty"`
	Status           string           `json:"status"`
	Verification     string           `json:"verification"`
	Adoption         string           `json:"adoption"`
	Source           coverageSource   `json:"source"`
	Material         coverageMaterial `json:"material"`
	MaterialStatus   string           `json:"materialStatus"`
	MissingReason    string           `json:"missingReason,omitempty"`
	SimulationStatus string           `json:"simulationStatus"`
	CoverageEligible bool             `json:"coverageEligible"`
	CoverageNote     string           `json:"coverageNote,omitempty"`
	Output           string           `json:"output,omitempty"`
	Error            string           `json:"error,omitempty"`
	MaterialError    string           `json:"materialError,omitempty"`
	ProtocolError    string           `json:"protocolError,omitempty"`
	BridgeError      string           `json:"bridgeError,omitempty"`
	CleanupError     string           `json:"cleanupError,omitempty"`
	SessionIDs       []string         `json:"sessionIds,omitempty"`
	RunIDs           []string         `json:"runIds,omitempty"`
}

type coverageSelection struct {
	Provider   string `json:"provider"`
	CaseID     string `json:"caseId"`
	Provenance string `json:"provenance,omitempty"`
	PlanSHA256 string `json:"planSHA256,omitempty"`
}

type coverage struct {
	SchemaVersion    int                `json:"schemaVersion"`
	Matrix           coverageMatrix     `json:"matrix"`
	Tool             toolIdentity       `json:"tool"`
	SDK              any                `json:"sdk"`
	Selection        *coverageSelection `json:"selection,omitempty"`
	Admission        admissionCoverage  `json:"admission"`
	CapabilityCounts map[string]int     `json:"capabilityCounts"`
	Cases            []coverageRow      `json:"cases"`
	Counts           map[string]int     `json:"counts"`
	MaterialCounts   map[string]int     `json:"materialCounts"`
}

type coverageMatrix struct {
	Cases           int `json:"cases"`
	Slots           int `json:"slots"`
	AdmissionCases  int `json:"admissionCases"`
	AdmissionSlots  int `json:"admissionSlots"`
	CapabilitySlots int `json:"capabilitySlots"`
}

type admissionCoverage struct {
	Passed   int                `json:"passed"`
	Blockers []admissionBlocker `json:"blockers"`
}

type admissionBlocker struct {
	Provider string `json:"provider"`
	CaseID   string `json:"caseId"`
	Status   string `json:"status"`
	Reason   string `json:"reason"`
}

func (b admissionBlocker) Error() string {
	return fmt.Sprintf("admission %s/%s %s: %s", b.Provider, b.CaseID, b.Status, b.Reason)
}

type externalSelection struct {
	slot       coverageSlot
	provenance string
	planSHA256 string
}

func gate(ctx context.Context, tool toolIdentity, o options) error {
	cases, err := replay.CaseCatalog()
	if err != nil {
		return err
	}
	slots := acceptanceSlots(cases)
	var external *externalSelection
	if o.Recording != "" {
		external, err = selectExternalRecording(o.Recording, slots)
		if err != nil {
			return err
		}
	}
	evidence, evidenceErr := replay.BuiltinEvidence()
	report := newCoverageReport(tool, o, cases, slots, external)
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range o.Jobs {
		wg.Go(func() {
			for i := range jobs {
				slot := slots[i]
				proof := evidence[slot.Provider+"/"+slot.CaseID]
				report.Cases[i] = evaluateSlot(ctx, tool, o, slot, proof, evidenceErr, external)
			}
		})
	}
	for i := range slots {
		jobs <- i
	}
	close(jobs)
	wg.Wait()

	summarizeCoverage(&report)
	failures := make([]error, 0, len(report.Admission.Blockers)+1)
	for _, blocker := range report.Admission.Blockers {
		failures = append(failures, blocker)
	}
	failures = append(failures, writeJSON(filepath.Join(o.Output, "coverage.json"), report))
	return errors.Join(failures...)
}

func newCoverageReport(tool toolIdentity, o options, cases []replay.CatalogCase, slots []coverageSlot, external *externalSelection) coverage {
	matrix := coverageMatrix{Cases: len(cases), Slots: len(slots)}
	for _, c := range cases {
		if c.Tier == "admission" {
			matrix.AdmissionCases++
			matrix.AdmissionSlots += len(c.Bindings)
		}
	}
	matrix.CapabilitySlots = matrix.Slots - matrix.AdmissionSlots
	report := coverage{
		SchemaVersion: coverageSchemaVersion,
		Matrix:        matrix,
		Tool:          tool,
		SDK:           sdkIdentity(o.Driver),
		Cases:         make([]coverageRow, len(slots)),
	}
	if external != nil {
		report.Selection = &coverageSelection{
			Provider:   external.slot.Provider,
			CaseID:     external.slot.CaseID,
			Provenance: external.provenance,
			PlanSHA256: external.planSHA256,
		}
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
		Provider   string `json:"provider"`
		CaseID     string `json:"caseId"`
		Provenance string `json:"provenance"`
	}
	if err := json.Unmarshal(raw, &plan); err != nil {
		return nil, fmt.Errorf("external recording plan: %w", err)
	}
	if plan.CaseID == "" {
		return nil, errors.New("external recording has no case ID")
	}
	for _, slot := range slots {
		if slot.Provider == plan.Provider && slot.CaseID == plan.CaseID {
			return &externalSelection{
				slot:       slot,
				provenance: plan.Provenance,
				planSHA256: digest(raw),
			}, nil
		}
	}
	return nil, fmt.Errorf("external recording %s/%s is absent from the acceptance matrix", plan.Provider, plan.CaseID)
}

func evaluateSlot(ctx context.Context, tool toolIdentity, o options, slot coverageSlot, proof replay.BuiltinCaseEvidence, evidenceErr error, external *externalSelection) (row coverageRow) {
	row = coverageRow{
		Provider:         slot.Provider,
		CaseID:           slot.CaseID,
		Tier:             slot.Tier,
		Binding:          slot.Binding,
		BindingReason:    slot.BindingReason,
		Verification:     "unknown",
		Adoption:         "unknown",
		MaterialStatus:   materialStatusNotEvaluated,
		SimulationStatus: "unverified",
	}
	defer func() { row.Status = coverageStatus(row) }()
	if external == nil {
		if proof.Verification != "" {
			row.Verification = proof.Verification
		}
		if proof.Adoption != "" {
			row.Adoption = proof.Adoption
		}
		if slot.Binding != "live-selected-path" {
			return row
		}
		if evidenceErr != nil {
			row.MaterialStatus = materialStatusInvalid
			row.MaterialError = evidenceErr.Error()
			return row
		}
		if proof.Verification != "passed" || proof.Adoption != "admitted" {
			row.MaterialStatus = materialStatusUnavailable
			row.MissingReason = proof.MissingReason
			if row.MissingReason == "" {
				row.MissingReason = "no verified and adopted builtin material"
			}
			return row
		}
	} else if external.slot.Provider != slot.Provider || external.slot.CaseID != slot.CaseID {
		row.MissingReason = "not selected in external-recording gate"
		return row
	}
	child := o
	child.Output = filepath.Join(o.Output, slot.Provider+"-"+slot.CaseID)
	source := sourceSelection{Provider: slot.Provider, Case: slot.CaseID}
	if external != nil {
		source = sourceSelection{Recording: o.Recording}
	}
	if err := os.Mkdir(child.Output, 0o700); err != nil {
		row.Output = child.Output
		row.Error = err.Error()
		row.MaterialStatus = materialStatusInvalid
		row.MaterialError = err.Error()
		return row
	}
	row.Output = child.Output
	simulationErr := simulate(ctx, tool, child, source)
	var result summary
	if err := readJSON(filepath.Join(child.Output, "summary.json"), &result); err != nil {
		row.Error = errors.Join(simulationErr, err).Error()
		row.MaterialStatus = materialStatusInvalid
		row.MaterialError = err.Error()
		return row
	}
	completeCoverageRow(&row, result, simulationErr)
	if external != nil {
		row.CoverageNote = "external recording selection does not qualify real recording coverage"
		row.Source.SelectedProvenance = external.provenance
	} else {
		qualifyBuiltinReplay(&row, result.Runs, proof)
	}
	return row
}

func qualifyBuiltinReplay(row *coverageRow, runs []runResult, proof replay.BuiltinCaseEvidence) {
	// The caller only tries builtin replay once the index has a passing,
	// adopted material. Its absence at prepare time is an integrity failure.
	if row.MaterialStatus == materialStatusUnavailable {
		row.MaterialStatus = materialStatusInvalid
		row.MaterialError = "verified and adopted builtin material could not be loaded"
	}
	if row.MaterialStatus != materialStatusAvailable {
		return
	}
	for _, run := range runs {
		if !matchesBuiltinEvidence(*row, run, proof) {
			row.MaterialStatus = materialStatusInvalid
			row.MaterialError = "executed material identity differs from verified and adopted builtin material"
			return
		}
	}
	if row.Provider == "codex" && row.CaseID == "SDK-CASE-031" {
		for _, run := range runs {
			var result struct{ CaseContract string }
			if json.Unmarshal(run.Business, &result) != nil || result.CaseContract != "core-stop" {
				row.CoverageNote = "Codex material verifies session close only; Core Stop evidence is missing"
				row.MissingReason = row.CoverageNote
				return
			}
		}
	}
	row.CoverageEligible = row.SimulationStatus == "passed"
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
	case statuses[materialStatusAvailable]:
		row.MaterialStatus = materialStatusAvailable
	case statuses[materialStatusUnavailable]:
		row.MaterialStatus = materialStatusUnavailable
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

func matchesBuiltinEvidence(row coverageRow, run runResult, proof replay.BuiltinCaseEvidence) bool {
	source, material := run.Source, run.Material
	return run.MaterialStatus == materialStatusAvailable &&
		source.Kind == "case" && source.Provenance == "official" && source.ID == row.CaseID &&
		((material.Kind == "material" && material.Provenance == "builtin") ||
			(material.Kind == "capture" && material.Provenance == "official")) &&
		material.Provider == row.Provider && material.CaseID == row.CaseID &&
		proof.PlanSHA256 != "" && material.PlanSHA256 == proof.PlanSHA256 &&
		proof.ManifestSHA256 != "" && material.ManifestSHA256 == proof.ManifestSHA256 &&
		proof.RecordingSHA256 != "" && material.RecordingSHA256 == proof.RecordingSHA256
}

func coverageStatus(row coverageRow) string {
	switch {
	case row.Binding == "planned" || row.Binding == "unsupported":
		return row.Binding
	case row.Verification == "failed", row.SimulationStatus == "failed",
		row.MaterialStatus == materialStatusInvalid, row.MaterialError != "",
		row.ProtocolError != "", row.BridgeError != "", row.CleanupError != "":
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
	report.Admission = admissionCoverage{Blockers: []admissionBlocker{}}
	report.CapabilityCounts = map[string]int{
		"supported": 0, "planned": 0, "unsupported": 0, "unverified": 0, "failed": 0,
	}
	report.Counts = map[string]int{}
	report.MaterialCounts = map[string]int{}
	for _, row := range report.Cases {
		report.Counts[row.SimulationStatus]++
		report.MaterialCounts[row.MaterialStatus]++
		if row.Tier == "capability" {
			report.CapabilityCounts[row.Status]++
			continue
		}
		if row.Status == "passed" {
			report.Admission.Passed++
			continue
		}
		details := []string{row.MissingReason, row.CoverageNote, row.MaterialError, row.Error}
		if row.Status == "planned" || row.Status == "unsupported" {
			details = append([]string{row.BindingReason}, details...)
		}
		reason := strings.Join(uniqueStrings(details), "; ")
		if reason == "" {
			reason = "no passing SDK replay with verified and adopted builtin material"
		}
		report.Admission.Blockers = append(report.Admission.Blockers, admissionBlocker{
			Provider: row.Provider, CaseID: row.CaseID, Status: row.Status, Reason: reason,
		})
	}
}
