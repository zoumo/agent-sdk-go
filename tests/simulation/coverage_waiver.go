package simulate

import (
	"encoding/hex"
	"fmt"
	"reflect"
	"strings"

	"github.com/zoumo/agent-sdk-go/replay"
)

var currentBehaviorCatalog = replay.BehaviorCatalog

func admissionWaiverFor(waivers []replay.BehaviorAdmissionWaiver, selection replay.BehaviorSelection) (*replay.BehaviorAdmissionWaiver, error) {
	var matched *replay.BehaviorAdmissionWaiver
	for _, waiver := range waivers {
		if waiver.Provider != selection.Provider || waiver.Case != selection.Case || waiver.Variant != selection.Variant {
			continue
		}
		if matched != nil {
			return nil, fmt.Errorf("duplicate admission waiver for %s/%s", waiver.Provider, waiver.BehaviorRef)
		}
		if !validAdmissionWaiverForSelection(waiver, selection) {
			return nil, fmt.Errorf("admission waiver for %s/%s does not match a supported required assertion", waiver.Provider, waiver.BehaviorRef)
		}
		matchedWaiver := waiver
		matched = &matchedWaiver
	}
	return matched, nil
}

func validAdmissionWaiverForSelection(waiver replay.BehaviorAdmissionWaiver, selection replay.BehaviorSelection) bool {
	if waiver.Provider != selection.Provider || waiver.Case != selection.Case || waiver.Variant != selection.Variant ||
		!validAdmissionWaiverMetadata(waiver) || !selection.Admission {
		return false
	}
	if _, exists := selection.Assertions[waiver.Assertion]; !exists {
		return false
	}
	switch selection.Binding.Mode {
	case "planned":
		return waiverUsesPlannedExecution(selection)
	case "live-selected-path":
		return waiverUsesMaterialExecution(selection) && matchesCurrentCatalogWaiver(waiver, selection)
	default:
		return false
	}
}

func waiverUsesPlannedExecution(selection replay.BehaviorSelection) bool {
	return len(selection.Assertions) == 1 && selection.Binding.Mode == "planned" && selection.Binding.BaselineMaterial == nil
}

func waiverUsesMaterialExecution(selection replay.BehaviorSelection) bool {
	return len(selection.Assertions) > 1 && selection.Binding.Mode == "live-selected-path" &&
		validOfficialMaterial(selection.Binding.BaselineMaterial, selection.Provider, selection.Binding.MaterialID)
}

// A report can carry an internally consistent policy copied from an earlier
// catalog read. Re-read the live catalog so a waiver never expands from a
// synchronously rewritten material or waiver. The catalog remains the only
// owner of the pinned evidence identity and reports replacement errors there.
func matchesCurrentCatalogWaiver(waiver replay.BehaviorAdmissionWaiver, selection replay.BehaviorSelection) bool {
	snapshot, err := currentBehaviorCatalog()
	if err != nil {
		return false
	}
	for _, current := range snapshot.Admission.Waivers {
		if current != waiver {
			continue
		}
		selected, err := snapshot.Resolve(selection.Provider, selection.Case, selection.Variant)
		return err == nil && reflect.DeepEqual(selection, selected)
	}
	return false
}

func validOfficialMaterial(material *replay.BehaviorMaterial, provider, materialID string) bool {
	return material != nil && material.Provider == provider && material.MaterialID == materialID &&
		strings.TrimSpace(material.Path) != "" && material.Verification == "passed" && material.Adoption == "admitted" &&
		validDigest(material.DescriptorSHA256) && validDigest(material.PlanSHA256) &&
		validDigest(material.ManifestSHA256) && validDigest(material.RecordingSHA256)
}

func validDigest(value string) bool {
	if len(value) != 64 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func materialConnectionsInclude(actual, required []string) bool {
	if len(actual) == 0 || len(required) == 0 {
		return false
	}
	seen := make(map[string]bool, len(actual))
	for _, connection := range actual {
		if connection == "" || seen[connection] {
			return false
		}
		seen[connection] = true
	}
	for _, connection := range required {
		if !seen[connection] {
			return false
		}
	}
	return true
}

func validAdmissionWaiverMetadata(waiver replay.BehaviorAdmissionWaiver) bool {
	return strings.TrimSpace(waiver.Provider) != "" && strings.TrimSpace(waiver.Case) != "" &&
		strings.TrimSpace(waiver.Assertion) != "" && strings.TrimSpace(waiver.AgentVersion) != "" &&
		strings.TrimSpace(waiver.Reason) != "" && strings.TrimSpace(waiver.Evidence) != "" &&
		strings.TrimSpace(waiver.RevokeWhen) != ""
}

func validAdmissionWaiverEvidence(slot coverageSlot, proof replay.BehaviorSourceEvidence) bool {
	if slot.Waiver == nil || slot.Tier != "admission" || !slot.Committed || !validAdmissionWaiverForSelection(*slot.Waiver, slot.BehaviorSelection) {
		return false
	}
	return waiverUsesPlannedExecution(slot.BehaviorSelection) && proof.MaterialID == slot.Binding.MaterialID &&
		proof.Verification == "unverified" && proof.Adoption == "missing" &&
		proof.PlanSHA256 == "" && proof.ManifestSHA256 == "" && proof.RecordingSHA256 == ""
}

func applyAdmissionWaiver(row *coverageRow, waiver replay.BehaviorAdmissionWaiver, missingReason string) {
	row.Verification = "unverified"
	row.Adoption = "missing"
	row.MaterialStatus = materialStatusNotEvaluated
	row.SimulationStatus = "unverified"
	row.ReplayVerified = false
	row.CoverageEligible = false
	row.MissingReason = missingReason
	matchedWaiver := waiver
	assertion := coverageAssertionFor(row.Assertions, waiver.Assertion)
	if assertion == nil {
		return
	}
	assertion.Status = "waived"
	assertion.Reason = waiver.Reason
	assertion.Waiver = &matchedWaiver
}

func applyExecutedAdmissionWaiver(row *coverageRow, waiver replay.BehaviorAdmissionWaiver) bool {
	assertion := coverageAssertionFor(row.Assertions, waiver.Assertion)
	if assertion == nil || assertion.Status != "unverified" || len(assertion.Observations) != 0 {
		return false
	}
	for _, sibling := range row.Assertions {
		if sibling.ID == waiver.Assertion {
			continue
		}
		if sibling.Status != "passed" || sibling.Waiver != nil || len(sibling.Observations) != len(row.RunIDs) {
			return false
		}
	}
	matchedWaiver := waiver
	assertion.Status = "waived"
	assertion.Reason = waiver.Reason
	assertion.Observations = nil
	assertion.Waiver = &matchedWaiver
	row.ReplayVerified = true
	row.CoverageEligible = false
	row.CoverageNote = ""
	return true
}

func isWaivedCoverageRow(row coverageRow) bool {
	switch row.Binding {
	case "planned":
		return isPlannedWaivedCoverageRow(row)
	case "live-selected-path":
		return isExecutedWaivedCoverageRow(row)
	default:
		return false
	}
}

func isPlannedWaivedCoverageRow(row coverageRow) bool {
	if row.Tier != "admission" || !row.Committed || row.Binding != "planned" || row.Verification != "unverified" || row.Adoption != "missing" ||
		row.MaterialStatus != materialStatusNotEvaluated || row.SimulationStatus != "unverified" ||
		row.ReplayVerified || row.CoverageEligible || row.Artifact != "" || row.Output != "" ||
		row.OfficialMaterial != nil || row.Source != (coverageSource{}) || !row.Material.empty() ||
		row.CoverageNote != "" || row.Error != "" || row.MaterialError != "" || row.ProtocolError != "" ||
		row.BridgeError != "" || row.CleanupError != "" || len(row.SessionIDs) != 0 || len(row.RunIDs) != 0 ||
		len(row.Assertions) != 1 {
		return false
	}
	assertion := row.Assertions[0]
	if assertion.Status != "waived" || len(assertion.Observations) != 0 || assertion.Waiver == nil ||
		!validAdmissionWaiverMetadata(*assertion.Waiver) || assertion.Waiver.Provider != row.Provider ||
		assertion.Waiver.Case != row.Case || assertion.Waiver.Variant != row.Variant ||
		assertion.Waiver.Assertion != assertion.ID ||
		(assertion.Reason != "" && assertion.Reason != assertion.Waiver.Reason) {
		return false
	}
	return true
}

func isExecutedWaivedCoverageRow(row coverageRow) bool {
	if row.Tier != "admission" || !row.Committed || row.Binding != "live-selected-path" ||
		row.Verification != "passed" || row.Adoption != "admitted" || row.MaterialStatus != materialStatusAvailable ||
		row.SimulationStatus != "passed" || !row.ReplayVerified || row.CoverageEligible ||
		row.Artifact == "" || row.Output == "" || row.OfficialMaterial == nil ||
		len(row.SessionIDs) == 0 || len(row.RunIDs) == 0 || len(row.Assertions) < 2 ||
		row.CoverageNote != "" || row.MissingReason != "" || row.Error != "" || row.MaterialError != "" ||
		row.ProtocolError != "" || row.BridgeError != "" || row.CleanupError != "" {
		return false
	}
	if !validOfficialMaterial(row.OfficialMaterial, row.Provider, row.CaseID) ||
		row.Source.Kind != "case" || row.Source.ID != row.CaseID || row.Source.Provenance != "official" ||
		!validDigest(row.Source.SHA256) || strings.TrimSpace(row.Source.DriverProfile) == "" ||
		!coverageMaterialMatchesOfficial(row.Material, row.OfficialMaterial) {
		return false
	}
	runIDs := map[string]bool{}
	for _, id := range row.RunIDs {
		if id == "" || runIDs[id] {
			return false
		}
		runIDs[id] = true
	}
	waived := 0
	for _, assertion := range row.Assertions {
		if assertion.Status == "waived" {
			waived++
			if waived != 1 || len(assertion.Observations) != 0 || assertion.Waiver == nil ||
				!validAdmissionWaiverMetadata(*assertion.Waiver) || assertion.Waiver.Provider != row.Provider ||
				assertion.Waiver.Case != row.Case || assertion.Waiver.Variant != row.Variant ||
				assertion.Waiver.Assertion != assertion.ID ||
				(assertion.Reason != "" && assertion.Reason != assertion.Waiver.Reason) {
				return false
			}
			continue
		}
		if assertion.Status != "passed" || assertion.Waiver != nil || len(assertion.Observations) != len(row.RunIDs) {
			return false
		}
		for i, observation := range assertion.Observations {
			if observation.ID != assertion.ID || strings.TrimSpace(observation.Observation) == "" ||
				observation.ExecutionID == "" || observation.ExecutionID != row.RunIDs[i] {
				return false
			}
		}
	}
	return waived == 1
}

func coverageMaterialMatchesOfficial(material coverageMaterial, official *replay.BehaviorMaterial) bool {
	return validOfficialMaterial(official, official.Provider, official.MaterialID) && material.ID != "" &&
		material.Provider == official.Provider && material.CaseID == official.MaterialID &&
		material.DescriptorSHA256 == official.DescriptorSHA256 && material.PlanSHA256 == official.PlanSHA256 &&
		material.ManifestSHA256 == official.ManifestSHA256 && material.RecordingSHA256 == official.RecordingSHA256 &&
		len(material.Connections) > 0 && ((material.Kind == "capture" && material.Provenance == "official") ||
		(material.Kind == "material" && material.Provenance == "builtin"))
}

func coverageAssertionFor(assertions []coverageAssertion, id string) *coverageAssertion {
	for i := range assertions {
		if assertions[i].ID == id {
			return &assertions[i]
		}
	}
	return nil
}

func (m coverageMaterial) empty() bool {
	return m.DescriptorSHA256 == "" && m.ID == "" && m.Kind == "" && m.Action == "" &&
		m.Provider == "" && m.CaseID == "" && m.Provenance == "" && m.PlanSHA256 == "" &&
		m.ManifestSHA256 == "" && m.RecordingSHA256 == "" && len(m.Connections) == 0
}

func hasExpectedCoverageWaiver(row coverageRow, slot coverageSlot) bool {
	if slot.Waiver != nil && !validAdmissionWaiverForSelection(*slot.Waiver, slot.BehaviorSelection) {
		return false
	}
	marked := row.Status == "waived"
	for _, assertion := range row.Assertions {
		marked = marked || assertion.Status == "waived" || assertion.Waiver != nil
	}
	if !marked {
		return true
	}
	if slot.Waiver == nil || row.Status != "waived" || row.BindingReason != slot.Binding.Reason {
		return false
	}
	switch slot.Binding.Mode {
	case "planned":
		if !waiverUsesPlannedExecution(slot.BehaviorSelection) || !isPlannedWaivedCoverageRow(row) {
			return false
		}
		actual := row.Assertions[0].Waiver
		return actual != nil && *actual == *slot.Waiver
	case "live-selected-path":
		return hasExpectedExecutedWaiver(row, slot)
	default:
		return false
	}
}

func hasExpectedExecutedWaiver(row coverageRow, slot coverageSlot) bool {
	official := slot.Binding.BaselineMaterial
	if slot.Waiver == nil || !waiverUsesMaterialExecution(slot.BehaviorSelection) || !isExecutedWaivedCoverageRow(row) ||
		official == nil || row.OfficialMaterial == nil || *row.OfficialMaterial != *official ||
		row.Verification != official.Verification || row.Adoption != official.Adoption || row.CaseID != slot.Binding.MaterialID ||
		row.Source.DriverProfile != slot.Binding.DriverProfile ||
		!materialConnectionsInclude(row.Material.Connections, slot.Binding.Connections) {
		return false
	}
	target := coverageAssertionFor(row.Assertions, slot.Waiver.Assertion)
	return target != nil && target.Status == "waived" && target.Waiver != nil && *target.Waiver == *slot.Waiver &&
		(target.Reason == "" || target.Reason == slot.Waiver.Reason)
}
