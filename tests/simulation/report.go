package simulate

import (
	"debug/buildinfo"
	"os"
	"slices"

	"github.com/zoumo/agent-sdk-go/replay"
)

const (
	scopeFullMatrix        = "full-matrix"
	scopeSingleCase        = "single-case"
	scopeExternalRecording = "external-recording"
	scopeHistorical        = "historical-report"
)

type reportContract struct {
	Scope                  string `json:"scope"`
	ContractVersion        string `json:"contractVersion"`
	AdmissionVersion       string `json:"admissionVersion"`
	AdmissionSHA256        string `json:"admissionSHA256"`
	MaterialManifestSHA256 string `json:"materialManifestSHA256"`
	SDKRevision            string `json:"sdkRevision"`
}

func newReportContract(snapshot *replay.BehaviorCatalogSnapshot, revision, scope string) reportContract {
	return reportContract{
		Scope: scope, ContractVersion: snapshot.ContractVersion, AdmissionVersion: snapshot.Admission.Version,
		AdmissionSHA256: snapshot.Admission.SHA256, MaterialManifestSHA256: snapshot.BaselineMaterialManifestSHA256,
		SDKRevision: revision,
	}
}

type sdkBuildIdentity struct {
	Driver       string               `json:"driver"`
	DriverSHA256 string               `json:"driverSHA256"`
	RunnerSHA256 string               `json:"runnerSHA256"`
	Build        *buildinfo.BuildInfo `json:"build,omitempty"`
}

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

func (s sdkBuildIdentity) matches(revision string) bool {
	if revision == "" || s.DriverSHA256 == "" || s.RunnerSHA256 == "" || s.Build == nil {
		return false
	}
	var vcsRevision, modified string
	for _, setting := range s.Build.Settings {
		switch setting.Key {
		case "vcs.revision":
			vcsRevision = setting.Value
		case "vcs.modified":
			modified = setting.Value
		}
	}
	return vcsRevision == revision && modified == "false"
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
		!report.SDK.matches(expected.SDKRevision) || !hasExpectedCoverageRows(report, slots) {
		report.Admission.Status = "unverified"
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
	var admissionSlots, admissionAssertions int
	for _, slot := range slots {
		expected[replay.BehaviorAdmissionItem{Provider: slot.Provider, BehaviorRef: slot.BehaviorRef}] = slot
		if slot.Tier == "admission" {
			admissionSlots++
			admissionAssertions += len(slot.Assertions)
		}
	}
	if report.Matrix.AdmissionSlots != admissionSlots || report.Matrix.AdmissionAssertions != admissionAssertions {
		return false
	}
	for _, row := range report.Cases {
		key := replay.BehaviorAdmissionItem{Provider: row.Provider, BehaviorRef: row.BehaviorRef}
		slot, ok := expected[key]
		if !ok || row.CaseID != slot.LegacyCase || row.Tier != slot.Tier || !hasExpectedCoverageAssertions(row, slot) {
			return false
		}
		delete(expected, key)
	}
	return len(expected) == 0
}

func hasExpectedCoverageAssertions(row coverageRow, slot coverageSlot) bool {
	required := requiredCoverageAssertions(slot)
	if len(row.Assertions) != len(required) {
		return false
	}
	for i, assertion := range row.Assertions {
		if assertion.ID != required[i].ID || assertion.Expected != required[i].Expected || assertion.Status == "" {
			return false
		}
		if assertion.Status == "passed" {
			if len(assertion.Observations) == 0 {
				return false
			}
			for _, observation := range assertion.Observations {
				if observation.ID != assertion.ID || observation.Observation == "" ||
					!slices.Contains(row.RunIDs, observation.ExecutionID) {
					return false
				}
			}
		}
	}
	return row.Status != "passed" || (row.CoverageEligible && row.Artifact != "" && len(row.RunIDs) > 0)
}
