package simulate

import (
	"maps"
	"slices"

	"github.com/zoumo/agent-sdk-go/replay"
)

type coverageAssertion struct {
	ID           string                          `json:"id"`
	Expected     string                          `json:"expected"`
	Status       string                          `json:"status"`
	Reason       string                          `json:"reason,omitempty"`
	Observations []assertionObservation          `json:"observations,omitempty"`
	Waiver       *replay.BehaviorAdmissionWaiver `json:"waiver,omitempty"`
}

func requiredCoverageAssertions(slot coverageSlot) []coverageAssertion {
	assertions := make([]coverageAssertion, 0, len(slot.Assertions))
	for _, id := range slices.Sorted(maps.Keys(slot.Assertions)) {
		assertions = append(assertions, coverageAssertion{ID: id, Expected: slot.Assertions[id]})
	}
	return assertions
}

type assertionObservation struct {
	replay.BehaviorAssertion
	Policy string `json:"policy"`
}

type replayVerdict struct {
	ExecutionID     string `json:"executionId,omitempty"`
	ExecutionSHA256 string `json:"executionSHA256,omitempty"`
	Complete        bool   `json:"complete"`
	FullConsumption bool   `json:"fullConsumption"`
	ClientEOF       bool   `json:"clientEOF"`
	CleanupComplete bool   `json:"cleanupComplete"`
}

func replayResult(outcome *evidenceOutcome) replayVerdict {
	if outcome.Evidence == nil || len(outcome.Evidence.Executions) != 1 {
		return replayVerdict{}
	}
	execution := outcome.Evidence.Executions[0]
	verdict := replayVerdict{
		ExecutionID: execution.ID, ExecutionSHA256: execution.ExecutionSHA256,
		Complete:        execution.Complete && execution.Status == "passed" && outcome.ProtocolError == nil,
		FullConsumption: len(execution.Connections) > 0,
		ClientEOF:       len(execution.Connections) > 0,
		CleanupComplete: len(execution.Connections) > 0 && outcome.Error == nil,
	}
	for _, connection := range execution.Connections {
		verdict.FullConsumption = verdict.FullConsumption && connection.FullConsumption
		verdict.ClientEOF = verdict.ClientEOF && connection.ClientEOF
		verdict.CleanupComplete = verdict.CleanupComplete && connection.CleanupComplete
	}
	return verdict
}

func (v replayVerdict) passed(id string) bool {
	return id != "" && v.ExecutionID == id && v.ExecutionSHA256 != "" &&
		v.Complete && v.FullConsumption && v.ClientEOF && v.CleanupComplete
}

func qualifyBuiltinReplay(row *coverageRow, result summary, slot coverageSlot,
	proof replay.BehaviorSourceEvidence, expected reportContract, sdk sdkBuildIdentity, allowWaiver bool,
) {
	if result.SchemaVersion != summarySchemaVersion || result.reportContract != expected ||
		result.Tool.ModuleRevision != expected.SDKRevision || result.Selection == nil || *result.Selection != slot.BehaviorIdentity ||
		!result.SDK.Matches(expected.SDKRevision) || result.SDK.DriverSHA256 != sdk.DriverSHA256 ||
		result.SDK.RunnerSHA256 != sdk.RunnerSHA256 {
		row.CoverageNote = "replay report spans a different selection, SDK build, or release contract"
		return
	}
	for _, run := range result.Runs {
		if !matchesBuiltinEvidence(slot, run, proof) {
			row.MaterialStatus = materialStatusInvalid
			row.MaterialError = "executed material identity differs from verified and adopted builtin material"
			return
		}
	}
	if row.SimulationStatus != "passed" || row.Error != "" || row.MaterialError != "" ||
		row.ProtocolError != "" || row.BridgeError != "" || row.CleanupError != "" {
		return
	}
	if !hasExpectedRuns(result.Runs) {
		row.CoverageNote = "missing or repeated SDK replay execution"
		return
	}
	for _, run := range result.Runs {
		if run.Status != "passed" || !run.Replay.passed(run.RunID) || !businessPassed(run.Business) ||
			run.Error != "" || run.MaterialError != "" || run.ProtocolError != "" ||
			run.BridgeError != "" || run.CleanupError != "" {
			row.CoverageNote = "incomplete SDK business or strict replay evidence"
			return
		}
	}

	// Qualify each assertion separately so absence of one check leaves its
	// siblings visible. A material-backed waiver is considered only after the
	// complete execution and all sibling assertions have passed.
	complete := true
	row.ReplayVerified = true
	for _, run := range result.Runs {
		if run.Behavior == nil || run.Behavior.ExecutionID != run.RunID || run.BehaviorReadError != "" {
			row.CoverageNote = "missing complete SDK business, replay, or assertion evidence"
			return
		}
		if err := run.Behavior.Check(slot.BehaviorSelection, expected.SDKRevision, run.Material.identity()); err != nil {
			row.CoverageNote = err.Error()
			complete = false
		}
	}

	passed := 0
	for i := range row.Assertions {
		assertion := &row.Assertions[i]
		if checkCoverageAssertion(assertion, slot.BehaviorSelection, expected.SDKRevision, result.Runs) {
			passed++
		}
	}
	row.CoverageEligible = complete && passed == len(row.Assertions)
	if row.CoverageEligible {
		return
	}
	if allowWaiver && passed == len(row.Assertions)-1 && slot.Waiver != nil &&
		validAdmissionWaiverForSelection(*slot.Waiver, slot.BehaviorSelection) &&
		waiverUsesMaterialExecution(slot.BehaviorSelection) &&
		executedWaiverEvidenceMatches(result.Runs, slot, expected.SDKRevision) &&
		applyExecutedAdmissionWaiver(row, *slot.Waiver) {
		return
	}
	if !complete && passed == len(row.Assertions) {
		// An unrelated assertion can invalidate the complete report even if all
		// required IDs appear. Keep the report closed in that case.
		for i := range row.Assertions {
			row.Assertions[i].Status = "unverified"
			row.Assertions[i].Reason = row.CoverageNote
		}
	}
}

func executedWaiverEvidenceMatches(runs []runResult, slot coverageSlot, revision string) bool {
	if slot.Waiver == nil || len(slot.Assertions) < 2 {
		return false
	}
	target := slot.Waiver.Assertion
	siblings := slot.BehaviorSelection
	siblings.Assertions = make(map[string]string, len(slot.Assertions)-1)
	for id, expected := range slot.Assertions {
		if id != target {
			siblings.Assertions[id] = expected
		}
	}
	if len(siblings.Assertions) == 0 {
		return false
	}
	for _, run := range runs {
		if run.Behavior == nil {
			return false
		}
		withoutTarget := append([]replay.BehaviorAssertion(nil), run.Behavior.Assertions...)
		withoutTarget = slices.DeleteFunc(withoutTarget, func(assertion replay.BehaviorAssertion) bool {
			return assertion.ID == target
		})
		if len(withoutTarget) != len(run.Behavior.Assertions) {
			return false
		}
		evidence := *run.Behavior
		evidence.Assertions = withoutTarget
		if evidence.Check(siblings, revision, run.Material.identity()) != nil {
			return false
		}
	}
	return true
}

func hasExpectedRuns(runs []runResult) bool {
	if len(runs) == 0 || runs[0].Policy != "preserve" {
		return false
	}
	if runs[0].ChildDetailPolicy == "" {
		return len(runs) == 1
	}
	return len(runs) == 2 && runs[1].Policy == "suppress" && runs[0].RunID != runs[1].RunID
}

func checkCoverageAssertion(assertion *coverageAssertion, selected replay.BehaviorSelection, revision string, runs []runResult) bool {
	selected.Assertions = map[string]string{assertion.ID: assertion.Expected}
	assertion.Status = "passed"
	for _, run := range runs {
		evidence := *run.Behavior
		evidence.Assertions = nil
		for _, observation := range run.Behavior.Assertions {
			if observation.ID == assertion.ID {
				evidence.Assertions = append(evidence.Assertions, observation)
			}
		}
		if err := evidence.Check(selected, revision, run.Material.identity()); err != nil {
			assertion.Status = "unverified"
			assertion.Reason = run.Policy + ": " + err.Error()
			continue
		}
		assertion.Observations = append(assertion.Observations, assertionObservation{
			BehaviorAssertion: evidence.Assertions[0], Policy: run.Policy,
		})
	}
	return assertion.Status == "passed"
}

func matchesBuiltinEvidence(slot coverageSlot, run runResult, proof replay.BehaviorSourceEvidence) bool {
	source, material := run.Source, run.Material
	official := slot.Binding.BaselineMaterial
	return validOfficialMaterial(official, slot.Provider, slot.Binding.MaterialID) &&
		proof.MaterialID == slot.Binding.MaterialID && proof.Verification == official.Verification &&
		proof.Adoption == official.Adoption && proof.MissingReason == "" &&
		proof.PlanSHA256 == official.PlanSHA256 && proof.ManifestSHA256 == official.ManifestSHA256 &&
		proof.RecordingSHA256 == official.RecordingSHA256 && run.MaterialStatus == materialStatusAvailable &&
		source.Kind == "case" && source.Provenance == "official" && source.ID == slot.Binding.MaterialID &&
		validDigest(source.SHA256) && source.DriverProfile == slot.Binding.DriverProfile &&
		((material.Kind == "material" && material.Provenance == "builtin") ||
			(material.Kind == "capture" && material.Provenance == "official")) &&
		material.Provider == slot.Provider && material.CaseID == slot.Binding.MaterialID &&
		official.DescriptorSHA256 != "" && material.DescriptorSHA256 == official.DescriptorSHA256 &&
		material.PlanSHA256 == official.PlanSHA256 && material.ManifestSHA256 == official.ManifestSHA256 &&
		material.RecordingSHA256 == official.RecordingSHA256 && material.ID != "" &&
		materialConnectionsInclude(material.Connections, slot.Binding.Connections)
}
