// Package simulationreport defines the identity shared by the SDK simulation
// report writer and its coverage viewer.
package simulationreport

import "debug/buildinfo"

const (
	CoverageSchemaVersion = 4
	FullMatrix            = "full-matrix"
)

type Contract struct {
	Scope                  string `json:"scope"`
	ContractVersion        string `json:"contractVersion"`
	AdmissionVersion       string `json:"admissionVersion"`
	AdmissionSHA256        string `json:"admissionSHA256"`
	MaterialManifestSHA256 string `json:"materialManifestSHA256"`
	SDKRevision            string `json:"sdkRevision"`
}

type BuildIdentity struct {
	Driver       string               `json:"driver"`
	DriverSHA256 string               `json:"driverSHA256"`
	RunnerSHA256 string               `json:"runnerSHA256"`
	Build        *buildinfo.BuildInfo `json:"build,omitempty"`
}

func (s BuildIdentity) Matches(revision string) bool {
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
