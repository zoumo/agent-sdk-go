package catalogview

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zoumo/agent-sdk-go/internal/simulationreport"
	"github.com/zoumo/agent-sdk-go/replay/internal/catalog"
	"github.com/zoumo/agent-sdk-go/replay/internal/version"
)

type coverageView struct {
	revision string
	path     string
	note     string
	rows     map[catalog.AdmissionItem]coverageRow
}

type coverageReport struct {
	simulationreport.Contract
	SchemaVersion int `json:"schemaVersion"`
	Tool          struct {
		ModuleRevision string `json:"moduleRevision"`
	} `json:"tool"`
	SDK   simulationreport.BuildIdentity `json:"sdk"`
	Cases []coverageRow                  `json:"cases"`
}

type coverageRow struct {
	catalog.BehaviorRef
	Provider         string   `json:"provider"`
	CaseID           string   `json:"caseId"`
	Tier             string   `json:"tier"`
	Status           string   `json:"status"`
	CoverageEligible bool     `json:"coverageEligible"`
	Artifact         string   `json:"artifact"`
	RunIDs           []string `json:"runIds"`
	MissingReason    string   `json:"missingReason"`
	Error            string   `json:"error"`
	SimulationStatus string   `json:"simulationStatus"`
	MaterialStatus   string   `json:"materialStatus"`
	Material         struct {
		catalog.BehaviorMaterialIdentity
		DescriptorSHA256 string `json:"descriptorSHA256"`
	} `json:"material"`
	Assertions []coverageAssertion `json:"assertions"`
}

type coverageAssertion struct {
	ID           string                      `json:"id"`
	Expected     string                      `json:"expected"`
	Status       string                      `json:"status"`
	Reason       string                      `json:"reason"`
	Observations []catalog.BehaviorAssertion `json:"observations"`
}

func loadCoverage(snapshot *catalog.BehaviorSnapshot, options Options) (coverageView, error) {
	view := coverageView{revision: options.SDKRevision, note: "缺少 SDK 运行报告。"}
	if options.SDKRevision != "" && !version.ValidRevision(options.SDKRevision) {
		return view, errors.New("--sdk-revision must be a full 40-character Git SHA")
	}
	if options.CoveragePath == "" {
		return view, nil
	}
	if options.SDKRevision == "" {
		return view, errors.New("--coverage requires --sdk-revision")
	}

	path, err := filepath.Abs(options.CoveragePath)
	if err != nil {
		return view, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return view, err
	}
	var report coverageReport
	if err := json.Unmarshal(raw, &report); err != nil {
		return view, fmt.Errorf("decode coverage report: %w", err)
	}
	view.path = (&url.URL{Path: filepath.ToSlash(path)}).String()
	expected := simulationreport.Contract{
		Scope: simulationreport.FullMatrix, SDKRevision: options.SDKRevision,
		ContractVersion: snapshot.ContractVersion, AdmissionVersion: snapshot.Admission.Version,
		AdmissionSHA256: snapshot.Admission.SHA256, MaterialManifestSHA256: snapshot.BaselineMaterialManifestSHA256,
	}
	switch {
	case report.SchemaVersion != simulationreport.CoverageSchemaVersion || report.Scope != simulationreport.FullMatrix:
		view.note = "该文件没有当前格式的完整矩阵结果。"
	case report.SDKRevision != expected.SDKRevision || report.Tool.ModuleRevision != expected.SDKRevision || !report.SDK.Matches(expected.SDKRevision):
		view.note = "报告的 SDK 构建身份与指定提交不匹配。"
	case report.Contract != expected:
		view.note = "报告的合同、清单或材料快照与目录不匹配。"
	default:
		view.note = ""
		view.rows = make(map[catalog.AdmissionItem]coverageRow, len(report.Cases))
		for _, row := range report.Cases {
			key := catalog.AdmissionItem{Provider: row.Provider, BehaviorRef: row.BehaviorRef}
			if _, duplicate := view.rows[key]; duplicate {
				return view, fmt.Errorf("duplicate coverage result %s/%s", key.Provider, key.BehaviorRef)
			}
			view.rows[key] = row
		}
		if !hasMatrixRows(snapshot, view.rows) {
			view.note = "报告未覆盖目录中的全部 provider 执行项。"
			view.rows = nil
		}
	}
	return view, nil
}

func hasMatrixRows(snapshot *catalog.BehaviorSnapshot, rows map[catalog.AdmissionItem]coverageRow) bool {
	count := 0
	for _, behavior := range snapshot.Cases {
		for _, execution := range behavior.Executions {
			for provider := range execution.Bindings {
				key := catalog.AdmissionItem{
					Provider:    provider,
					BehaviorRef: catalog.BehaviorRef{Case: behavior.Key, Variant: execution.Variant},
				}
				if _, ok := rows[key]; !ok {
					return false
				}
				count++
			}
		}
	}
	return count > 0 && len(rows) == count
}

func writeCoverage(out *strings.Builder, view coverageView, executions []execution, provider string) {
	out.WriteString("\n## Provider 覆盖\n\n")
	if view.revision != "" {
		fmt.Fprintf(out, "指定 SDK 提交为 `%s`。\n\n", view.revision)
	}
	if view.path != "" {
		fmt.Fprintf(out, "[SDK 覆盖报告](<%s>)\n\n", view.path)
	}
	if view.note != "" {
		fmt.Fprintf(out, "%s\n\n", view.note)
	}
	out.WriteString("| Provider | 执行项 | 层级 | 公开路径状态 | 官方验证 / 采用 | SDK 结果 | 运行产物或原因 |\n| --- | --- | --- | --- | --- | --- | --- |\n")
	for _, run := range executions {
		for _, agent := range slices.Sorted(maps.Keys(run.Run.Bindings)) {
			if provider != "" && agent != provider {
				continue
			}
			binding := run.Run.Bindings[agent]
			tier, label := "capability", "能力"
			if slices.Contains(run.Required, agent) {
				tier, label = "admission", "准入"
			}
			official := "无内置材料"
			if source := binding.BaselineMaterial; source != nil {
				official = fmt.Sprintf("%#q / %#q · %#q", escape(source.Verification), escape(source.Adoption), escape(source.Path))
			}
			row := view.rows[catalog.AdmissionItem{Provider: agent, BehaviorRef: run.BehaviorRef}]
			status, reason := row.result(run, tier, binding.BaselineMaterial)
			if reason == "" && binding.Mode != "live-selected-path" {
				reason = binding.Reason
			}
			fmt.Fprintf(out, "| %s | %s | %s | `%s` | %s | %s | %s |\n",
				agent, assertionLink(run, run.BehaviorRef.String()), label, binding.Mode, official, status, escape(reason))
		}
	}
}

func (row coverageRow) result(run execution, tier string, material *catalog.BehaviorMaterial) (string, string) {
	if row.Provider == "" {
		return "未验证", ""
	}
	if row.CaseID != run.Run.LegacyCase || row.Tier != tier || !row.matchesAssertions(run.Checks) {
		return "未验证", "报告行与当前执行项的合同不匹配"
	}
	switch row.Status {
	case "passed", "supported":
		if (row.Status == "passed") != (tier == "admission") || !row.CoverageEligible ||
			row.Artifact == "" || row.MaterialStatus != "available" || row.SimulationStatus != "passed" ||
			!row.matchesMaterial(material) {
			return "未验证", "缺少符合当前执行项的材料或严格回放证据"
		}
		return "通过", row.Artifact + "/summary.json"
	case "failed":
		return "失败", cmp.Or(row.Error, row.assertionReason(), row.Artifact)
	default:
		return "未验证", cmp.Or(row.MissingReason, row.assertionReason())
	}
}

func (row coverageRow) matchesMaterial(material *catalog.BehaviorMaterial) bool {
	return material != nil && material.Verification == "passed" && material.Adoption == "admitted" &&
		row.Material.ID != "" && row.Material.DescriptorSHA256 == material.DescriptorSHA256 &&
		row.Material.PlanSHA256 == material.PlanSHA256 && row.Material.ManifestSHA256 == material.ManifestSHA256 &&
		row.Material.RecordingSHA256 == material.RecordingSHA256
}

func (row coverageRow) matchesAssertions(checks map[string]string) bool {
	if len(row.Assertions) != len(checks) {
		return false
	}
	for i, id := range slices.Sorted(maps.Keys(checks)) {
		assertion := row.Assertions[i]
		if assertion.ID != id || assertion.Expected != checks[id] || assertion.Status == "" {
			return false
		}
		if row.Status != "passed" && row.Status != "supported" {
			continue
		}
		if assertion.Status != "passed" || len(assertion.Observations) == 0 {
			return false
		}
		for _, observation := range assertion.Observations {
			if observation.ID != id || observation.Observation == "" || observation.ExecutionID == "" ||
				!slices.Contains(row.RunIDs, observation.ExecutionID) {
				return false
			}
		}
	}
	return true
}

func (row coverageRow) assertionReason() string {
	for _, assertion := range row.Assertions {
		if assertion.Reason != "" {
			return assertion.Reason
		}
	}
	return ""
}
