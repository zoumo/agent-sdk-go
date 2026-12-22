package replay

import (
	"github.com/zoumo/agent-sdk-go/replay/internal/catalog"
	"github.com/zoumo/agent-sdk-go/replay/internal/lifecycle"
)

// BehaviorRef identifies a case and, when present, a named variant.
type BehaviorRef = catalog.BehaviorRef

// BehaviorCase defines a user-visible promise and its execution contracts.
type BehaviorCase = catalog.Behavior

// BehaviorExecution specifies how to exercise a default case or a named variant.
type BehaviorExecution = catalog.BehaviorExecution

// BehaviorBinding describes one provider's path and original material, if any.
type BehaviorBinding = catalog.BehaviorBinding

// BehaviorMaterial identifies a frozen candidate under its original case.
type BehaviorMaterial = catalog.BehaviorMaterial

// BehaviorQualification describes the original official qualification of a material.
type BehaviorQualification = catalog.BehaviorQualification

// BehaviorGoal is a navigation entry for primary and related behavior cases.
type BehaviorGoal = catalog.Goal

// BehaviorJourney orders references to independently executable behaviors.
type BehaviorJourney = catalog.Journey

// BehaviorAdmission is a versioned release checklist with its exact file hash.
type BehaviorAdmission = catalog.Admission

// BehaviorAdmissionItem is one provider and behavior execution in the checklist.
type BehaviorAdmissionItem = catalog.AdmissionItem

// BehaviorAdmissionWaiver identifies a versioned exception to one assertion.
// The exception does not change the Required items or turn missing evidence
// into a pass.
type BehaviorAdmissionWaiver = catalog.AdmissionWaiver

// BehaviorCatalogSnapshot holds the validated catalog and release checklist.
type BehaviorCatalogSnapshot = catalog.BehaviorSnapshot

// BehaviorCatalog returns the embedded behavior contracts, effective provider
// bindings, baseline material references, and expanded release checklist.
// A material reference retains its original qualification. It is not proof of
// the current SDK or of every behavior to which it is mapped.
func BehaviorCatalog() (*BehaviorCatalogSnapshot, error) {
	return lifecycle.EmbeddedBehaviors()
}

// BehaviorIdentity identifies a provider and versioned behavior contract.
type BehaviorIdentity = catalog.BehaviorIdentity

// BehaviorSelection describes the exact behavior and provider to execute.
type BehaviorSelection = catalog.BehaviorSelection

// ResolveBehavior accepts a behavior key with an optional bracketed or separate variant.
func ResolveBehavior(provider, selector, variant string) (BehaviorSelection, error) {
	return lifecycle.ResolveBehavior(provider, selector, variant)
}

// MatchesRecordedBehavior reports whether a frozen recording belongs to the
// selected behavior independently of release policy. The selection must
// come from ResolveBehavior or the current catalog. The match does not verify
// the recording or satisfy the current release admission checks.
func MatchesRecordedBehavior(selection BehaviorSelection, recorded BehaviorIdentity) bool {
	return selection.MatchesRecordedBehavior(recorded)
}

// BehaviorMaterialIdentity identifies the exact payload tested by an execution.
type BehaviorMaterialIdentity = catalog.BehaviorMaterialIdentity

// BehaviorAssertion links an individual observation to its execution.
type BehaviorAssertion = catalog.BehaviorAssertion

// BehaviorEvidence reports the assertions observed in one Go SDK execution.
// Check verifies the behavior, required assertions, material, and SDK revision.
type BehaviorEvidence = catalog.BehaviorEvidence
