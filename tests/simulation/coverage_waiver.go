package simulate

import (
	"fmt"
	"strings"

	"github.com/zoumo/agent-sdk-go/replay"
)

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
			return nil, fmt.Errorf("admission waiver for %s/%s does not match one planned assertion", waiver.Provider, waiver.BehaviorRef)
		}
		copy := waiver
		matched = &copy
	}
	return matched, nil
}

func validAdmissionWaiverForSelection(waiver replay.BehaviorAdmissionWaiver, selection replay.BehaviorSelection) bool {
	if waiver.Provider != selection.Provider || waiver.Case != selection.Case || waiver.Variant != selection.Variant ||
		!validAdmissionWaiverMetadata(waiver) || len(selection.Assertions) != 1 || selection.Binding.Mode != "planned" ||
		selection.Binding.BaselineMaterial != nil {
		return false
	}
	_, exists := selection.Assertions[waiver.Assertion]
	return exists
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
	return proof.MaterialID == slot.Binding.MaterialID && proof.Verification == "unverified" && proof.Adoption == "missing" &&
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
	copy := waiver
	assertion := &row.Assertions[0]
	assertion.Status = "waived"
	assertion.Reason = waiver.Reason
	assertion.Waiver = &copy
}

func isWaivedCoverageRow(row coverageRow) bool {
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

func (material coverageMaterial) empty() bool {
	return material.DescriptorSHA256 == "" && material.ID == "" && material.Kind == "" && material.Action == "" &&
		material.Provider == "" && material.CaseID == "" && material.Provenance == "" && material.PlanSHA256 == "" &&
		material.ManifestSHA256 == "" && material.RecordingSHA256 == "" && len(material.Connections) == 0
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
	if slot.Waiver == nil || !isWaivedCoverageRow(row) {
		return false
	}
	actual := row.Assertions[0].Waiver
	return actual != nil && *actual == *slot.Waiver
}
