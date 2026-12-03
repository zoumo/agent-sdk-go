package catalog

import (
	"errors"
	"fmt"

	"github.com/zoumo/agent-sdk-go/replay/internal/version"
)

// BehaviorMaterialIdentity ties a result to the exact replay payload.
type BehaviorMaterialIdentity struct {
	ID              string `json:"id"`
	PlanSHA256      string `json:"planSHA256"`
	ManifestSHA256  string `json:"manifestSHA256"`
	RecordingSHA256 string `json:"recordingSHA256"`
}

// BehaviorAssertion links one observed assertion to its actual execution.
type BehaviorAssertion struct {
	ID          string `json:"id"`
	ExecutionID string `json:"executionId"`
	Observation string `json:"observation"`
}

// BehaviorEvidence identifies one Go SDK execution. Multiple assertions may
// point to the same complete execution.
type BehaviorEvidence struct {
	BehaviorIdentity
	SDKRevision string                   `json:"sdkRevision"`
	Material    BehaviorMaterialIdentity `json:"material"`
	ExecutionID string                   `json:"executionId"`
	Complete    bool                     `json:"complete"`
	Assertions  []BehaviorAssertion      `json:"assertions"`
}

func (e BehaviorEvidence) Check(selected BehaviorSelection, revision string, material BehaviorMaterialIdentity) error {
	if !version.ValidRevision(revision) || e.SDKRevision != revision || e.BehaviorIdentity != selected.BehaviorIdentity {
		return errors.New("unverified: result is absent or belongs to a different SDK revision or behavior contract")
	}
	if e.Material != material || material.ID == "" || !digestPattern.MatchString(material.PlanSHA256) ||
		!digestPattern.MatchString(material.ManifestSHA256) || !digestPattern.MatchString(material.RecordingSHA256) {
		return errors.New("unverified: result material identity differs")
	}
	if !e.Complete || e.ExecutionID == "" {
		return errors.New("unverified: result has no complete execution")
	}
	seen := make(map[string]bool, len(e.Assertions))
	for _, assertion := range e.Assertions {
		if seen[assertion.ID] || selected.Assertions[assertion.ID] == "" ||
			assertion.ExecutionID != e.ExecutionID || assertion.Observation == "" {
			return fmt.Errorf("unverified: invalid or unrelated assertion %q", assertion.ID)
		}
		seen[assertion.ID] = true
	}
	if len(seen) != len(selected.Assertions) {
		return errors.New("unverified: result lacks required assertions")
	}
	return nil
}
