package replay

import (
	"fmt"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/builtin"
)

// BehaviorSourceEvidence describes source qualification and the hashes of the
// exact frozen material selected at build time, before current SDK replay.
type BehaviorSourceEvidence struct {
	MaterialID      string
	Verification    string
	Adoption        string
	MissingReason   string
	PlanSHA256      string
	ManifestSHA256  string
	RecordingSHA256 string
}

// BuiltinBehaviorEvidence resolves an exact behavior, including its variant.
// MissingReason describes a declared binding without an available recording.
func BuiltinBehaviorEvidence(provider string, ref BehaviorRef) (BehaviorSourceEvidence, error) {
	selected, err := ResolveBehavior(provider, ref.Case, ref.Variant)
	if err != nil {
		return BehaviorSourceEvidence{}, err
	}
	if selected.Provider != provider || selected.BehaviorRef != ref {
		return BehaviorSourceEvidence{}, fmt.Errorf("expected exact behavior reference for %s/%s", provider, ref)
	}
	evidence, err := builtinEvidence()
	if err != nil {
		return BehaviorSourceEvidence{}, err
	}
	row, ok := evidence[provider+"/"+selected.Binding.MaterialID]
	if !ok {
		return BehaviorSourceEvidence{}, fmt.Errorf("missing coverage for %s/%s", provider, ref)
	}
	return row, nil
}

func builtinEvidence() (map[string]BehaviorSourceEvidence, error) {
	manifest, _, err := builtin.Read()
	if err != nil {
		return nil, err
	}
	evidence := make(map[string]BehaviorSourceEvidence, len(manifest.Coverage))
	for _, row := range manifest.Coverage {
		evidence[tool.Str(row["provider"])+"/"+tool.Str(row["caseId"])] = BehaviorSourceEvidence{
			MaterialID:    tool.Str(row["caseId"]),
			Verification:  tool.Str(row["verification"]),
			Adoption:      tool.Str(row["adoption"]),
			MissingReason: tool.Str(row["missingReason"]),
		}
	}
	for _, material := range manifest.Materials {
		key := material.Provider + "/" + material.CaseID
		row := evidence[key]
		row.PlanSHA256 = tool.Str(material.Files["plan.json"])
		row.ManifestSHA256 = tool.Str(material.Files["manifest.json"])
		row.RecordingSHA256 = tool.Str(material.Files["raw/raw.jsonl"])
		evidence[key] = row
	}
	return evidence, nil
}
