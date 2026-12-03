package replay

import (
	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/data"
	"github.com/zoumo/agent-sdk-go/replay/internal/builtin"
	"github.com/zoumo/agent-sdk-go/replay/internal/catalog"
	"github.com/zoumo/agent-sdk-go/replay/internal/lifecycle"
)

// CatalogCase describes a shared case's tier and each provider's binding.
type CatalogCase = catalog.Case

// CaseCatalog returns the embedded shared cases and their effective bindings.
func CaseCatalog() ([]CatalogCase, error) {
	return catalog.Cases(data.Scenarios(), lifecycle.AgentTypes())
}

// BuiltinCaseEvidence describes source qualification and the hashes of the
// exact frozen material selected at build time, before current SDK replay.
type BuiltinCaseEvidence struct {
	Verification    string
	Adoption        string
	MissingReason   string
	PlanSHA256      string
	ManifestSHA256  string
	RecordingSHA256 string
}

// BuiltinEvidence returns the embedded source evidence keyed by provider/case.
// The build verifies the recorded source and adoption. Prepare and replay
// validate the selected material's bytes and current SDK behavior.
func BuiltinEvidence() (map[string]BuiltinCaseEvidence, error) {
	manifest, _, err := builtin.Read()
	if err != nil {
		return nil, err
	}
	evidence := make(map[string]BuiltinCaseEvidence, len(manifest.Coverage))
	for _, row := range manifest.Coverage {
		evidence[tool.Str(row["provider"])+"/"+tool.Str(row["caseId"])] = BuiltinCaseEvidence{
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
