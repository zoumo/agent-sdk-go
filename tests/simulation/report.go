package simulate

import (
	"debug/buildinfo"
	"os"
	"strings"

	"github.com/zoumo/agent-sdk-go/internal/simulationreport"
	"github.com/zoumo/agent-sdk-go/replay"
)

const (
	coverageSchemaVersion  = simulationreport.CoverageSchemaVersion
	scopeFullMatrix        = simulationreport.FullMatrix
	scopeSingleCase        = "single-case"
	scopeExternalRecording = "external-recording"
	scopeHistorical        = "historical-report"
)

type reportContract = simulationreport.Contract

func newReportContract(snapshot *replay.BehaviorCatalogSnapshot, revision, scope string) reportContract {
	return reportContract{
		Scope: scope, ContractVersion: snapshot.ContractVersion, AdmissionVersion: snapshot.Admission.Version,
		AdmissionSHA256: snapshot.Admission.SHA256, MaterialManifestSHA256: snapshot.BaselineMaterialManifestSHA256,
		SDKRevision: revision,
	}
}

type sdkBuildIdentity = simulationreport.BuildIdentity

func sdkIdentity(driver string) sdkBuildIdentity {
	identity := sdkBuildIdentity{Driver: driver}
	// The runner is built from the SDK checkout. The SDK driver's VCS stamp and
	// both binary hashes are collected before starting any child process.
	if binary, err := os.ReadFile(driver); err == nil {
		identity.DriverSHA256 = digest(binary)
	}
	if self, err := os.Executable(); err == nil {
		if binary, err := os.ReadFile(self); err == nil {
			identity.RunnerSHA256 = digest(binary)
		}
	}
	identity.Build, _ = buildinfo.ReadFile(driver)
	return identity
}

// readCoverageReport preserves past schema fields. Release decisions require
// the current scope and identity even if an archived report says it passed.
func readCoverageReport(path string, expected reportContract, slots []coverageSlot) (coverage, error) {
	var report coverage
	if err := readJSON(path, &report); err != nil {
		return report, err
	}
	if report.SchemaVersion < coverageSchemaVersion {
		report.Scope = scopeHistorical
	}
	if report.SchemaVersion != coverageSchemaVersion || report.Scope != scopeFullMatrix ||
		report.reportContract != expected || report.Tool.ModuleRevision != expected.SDKRevision ||
		!report.SDK.Matches(expected.SDKRevision) || !hasExpectedCoverageRows(report, slots) {
		report.Admission.Status = "unverified"
		report.Regression.Status = "unverified"
		return report, nil
	}
	summarizeCoverage(&report)
	return report, nil
}

func hasExpectedCoverageRows(report coverage, slots []coverageSlot) bool {
	if len(report.Cases) != len(slots) || len(slots) == 0 {
		return false
	}
	expected := make(map[replay.BehaviorAdmissionItem]coverageSlot, len(slots))
	var admissionSlots, admissionAssertions, regressionSlots, regressionAssertions int
	for _, slot := range slots {
		expected[replay.BehaviorAdmissionItem{Provider: slot.Provider, BehaviorRef: slot.BehaviorRef}] = slot
		if slot.Tier == "admission" {
			admissionSlots++
			admissionAssertions += len(slot.Assertions)
		} else if slot.Committed {
			regressionSlots++
			regressionAssertions += len(slot.Assertions)
		}
	}
	if report.Matrix.RegressionSlots != regressionSlots || report.Matrix.RegressionAssertions != regressionAssertions || report.Matrix.AdmissionSlots != admissionSlots || report.Matrix.AdmissionAssertions != admissionAssertions {
		return false
	}
	for _, row := range report.Cases {
		key := replay.BehaviorAdmissionItem{Provider: row.Provider, BehaviorRef: row.BehaviorRef}
		slot, ok := expected[key]
		if !ok || row.CaseID != slot.Binding.MaterialID || row.Tier != slot.Tier || row.Committed != slot.Committed ||
			row.Binding != slot.Binding.Mode || !hasExpectedCoverageWaiver(row, slot) || !hasExpectedCoverageAssertions(row, slot) {
			return false
		}
		delete(expected, key)
	}
	return len(expected) == 0
}

func hasExpectedCoverageAssertions(row coverageRow, slot coverageSlot) bool {
	if row.ReplayVerified && (row.Artifact == "" || len(row.RunIDs) == 0 || row.SimulationStatus != "passed" || row.MaterialStatus != materialStatusAvailable || row.Verification != "passed" || row.Adoption != "admitted" || row.Binding != "live-selected-path" || row.CleanupError != "" || row.ProtocolError != "" || row.BridgeError != "") {
		return false
	}
	required := requiredCoverageAssertions(slot)
	if len(row.Assertions) != len(required) {
		return false
	}
	for i, assertion := range row.Assertions {
		if assertion.ID != required[i].ID || assertion.Expected != required[i].Expected || assertion.Status == "" {
			return false
		}
		if assertion.Status != "waived" && assertion.Waiver != nil {
			return false
		}
		if row.CoverageEligible && (!row.ReplayVerified || assertion.Status != "passed") {
			return false
		}
		if assertion.Status == "passed" {
			if len(assertion.Observations) == 0 || len(assertion.Observations) != len(row.RunIDs) {
				return false
			}
			for index, observation := range assertion.Observations {
				if observation.ID != assertion.ID || strings.TrimSpace(observation.Observation) == "" ||
					observation.ExecutionID == "" || observation.ExecutionID != row.RunIDs[index] {
					return false
				}
			}
		}
	}
	return row.Status == coverageStatus(row) && ((row.Status != "passed" && row.Status != "supported") ||
		(row.Artifact != "" && len(row.RunIDs) > 0))
}
