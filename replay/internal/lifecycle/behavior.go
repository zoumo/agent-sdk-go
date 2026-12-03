package lifecycle

import (
	"fmt"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/data"
	"github.com/zoumo/agent-sdk-go/replay/internal/builtin"
	"github.com/zoumo/agent-sdk-go/replay/internal/catalog"
)

func EmbeddedBehaviors() (*catalog.BehaviorSnapshot, error) {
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
			Qualification: catalog.BehaviorQualification{
				Method:      tool.Str(material.Qualification["method"]),
				QualifiedAt: tool.Str(material.Qualification["qualifiedAt"]),
			},
		})
		delete(coverage, [2]string{material.Provider, material.CaseID})
	}
	for key, row := range coverage {
		if row["available"] == true {
			return nil, fmt.Errorf("baseline coverage points to missing material %s/%s", key[0], key[1])
		}
	}
	snapshot, err := catalog.ReadBehaviors(data.Behavior(), data.Scenarios(), AgentTypes(), materials)
	if err != nil {
		return nil, err
	}
	snapshot.BaselineMaterialManifestSHA256 = hash
	return snapshot, nil
}

func ResolveBehavior(provider, selector, variant string) (catalog.BehaviorSelection, error) {
	snapshot, err := EmbeddedBehaviors()
	if err != nil {
		return catalog.BehaviorSelection{}, err
	}
	return snapshot.Resolve(provider, selector, variant)
}
