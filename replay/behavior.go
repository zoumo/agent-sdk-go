package replay

import (
	"fmt"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/data"
	"github.com/zoumo/agent-sdk-go/replay/internal/builtin"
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

// BehaviorGoal is a navigation entry for primary and related behavior cases.
type BehaviorGoal = catalog.Goal

// BehaviorJourney orders references to independently executable behaviors.
type BehaviorJourney = catalog.Journey

// BehaviorAdmission is a versioned release checklist with its exact file hash.
type BehaviorAdmission = catalog.Admission

// BehaviorAdmissionItem is one provider and behavior execution in the checklist.
type BehaviorAdmissionItem = catalog.AdmissionItem

// BehaviorCatalogSnapshot holds the validated catalog and release checklist.
type BehaviorCatalogSnapshot = catalog.BehaviorSnapshot

// BehaviorCatalog returns the embedded behavior contracts, effective provider
// bindings, baseline material references, and expanded release checklist.
// A material reference retains its original qualification. It is not proof of
// the current SDK or of every behavior to which it is mapped.
func BehaviorCatalog() (*BehaviorCatalogSnapshot, error) {
	manifest, hash, err := builtin.Read()
	if err != nil {
		return nil, err
	}
	coverage := make(map[[2]string]tool.Object, len(manifest.Coverage))
	for _, row := range manifest.Coverage {
		key := [2]string{tool.Str(row["provider"]), tool.Str(row["caseId"])}
		if _, exists := coverage[key]; exists {
			return nil, fmt.Errorf("duplicate baseline material coverage %s/%s", key[0], key[1])
		}
		coverage[key] = row
	}
	materials := make([]catalog.BehaviorMaterial, 0, len(manifest.Materials))
	for _, material := range manifest.Materials {
		row := coverage[[2]string{material.Provider, material.CaseID}]
		descriptor := tool.Str(material.Files["material.json"])
		if row["available"] != true || row["materials"] != material.Path || row["materialSHA256"] != descriptor {
			return nil, fmt.Errorf("baseline material identity mismatch for %s/%s", material.Provider, material.CaseID)
		}
		materials = append(materials, catalog.BehaviorMaterial{
			Provider:         material.Provider,
			LegacyCase:       material.CaseID,
			Path:             material.Path,
			DescriptorSHA256: descriptor,
			PlanSHA256:       tool.Str(material.Files["plan.json"]),
			ManifestSHA256:   tool.Str(material.Files["manifest.json"]),
			RecordingSHA256:  tool.Str(material.Files["raw/raw.jsonl"]),
			Verification:     tool.Str(row["verification"]),
			Adoption:         tool.Str(row["adoption"]),
		})
		delete(coverage, [2]string{material.Provider, material.CaseID})
	}
	for key, row := range coverage {
		if row["available"] == true {
			return nil, fmt.Errorf("baseline coverage points to missing material %s/%s", key[0], key[1])
		}
	}
	snapshot, err := catalog.ReadBehaviors(data.Behavior(), data.Scenarios(), lifecycle.AgentTypes(), materials)
	if err != nil {
		return nil, err
	}
	snapshot.BaselineMaterialManifestSHA256 = hash
	return snapshot, nil
}
