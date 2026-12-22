package catalogview

import (
	"bytes"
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
	revision        string
	path            string
	note            string
	rows            map[catalog.AdmissionItem]coverageRow
	waivers         map[catalog.AdmissionItem]catalog.AdmissionWaiver
	waiverMaterials map[catalog.AdmissionItem]catalog.BehaviorMaterial
}

type coverageReport struct {
	simulationreport.Contract
	SchemaVersion int            `json:"schemaVersion"`
	Matrix        coverageMatrix `json:"matrix"`
	Tool          struct {
		ModuleRevision string `json:"moduleRevision"`
	} `json:"tool"`
	SDK   simulationreport.BuildIdentity `json:"sdk"`
	Cases []coverageRow                  `json:"cases"`
}

type coverageMatrix struct {
	Cases                int `json:"cases"`
	Slots                int `json:"slots"`
	AdmissionCases       int `json:"admissionCases"`
	AdmissionSlots       int `json:"admissionSlots"`
	AdmissionAssertions  int `json:"admissionAssertions"`
	RegressionSlots      int `json:"regressionSlots"`
	RegressionAssertions int `json:"regressionAssertions"`
	CapabilitySlots      int `json:"capabilitySlots"`
}

type coverageMaterial struct {
	catalog.BehaviorMaterialIdentity
	DescriptorSHA256 string   `json:"descriptorSHA256"`
	Kind             string   `json:"kind"`
	Action           string   `json:"action"`
	Provider         string   `json:"provider"`
	CaseID           string   `json:"caseId"`
	Provenance       string   `json:"provenance"`
	Connections      []string `json:"connections"`
}

type coverageRow struct {
	catalog.BehaviorRef
	Provider         string              `json:"provider"`
	CaseID           string              `json:"caseId"`
	Tier             string              `json:"tier"`
	Committed        bool                `json:"committed"`
	ReplayVerified   bool                `json:"replayVerified"`
	Binding          string              `json:"binding"`
	BindingReason    string              `json:"bindingReason"`
	CoverageNote     string              `json:"coverageNote"`
	Status           string              `json:"status"`
	Verification     string              `json:"verification"`
	Adoption         string              `json:"adoption"`
	CoverageEligible bool                `json:"coverageEligible"`
	Artifact         string              `json:"artifact"`
	Output           string              `json:"output"`
	RunIDs           []string            `json:"runIds"`
	SessionIDs       []string            `json:"sessionIds"`
	MissingReason    string              `json:"missingReason"`
	Error            string              `json:"error"`
	MaterialError    string              `json:"materialError"`
	ProtocolError    string              `json:"protocolError"`
	BridgeError      string              `json:"bridgeError"`
	CleanupError     string              `json:"cleanupError"`
	SimulationStatus string              `json:"simulationStatus"`
	MaterialStatus   string              `json:"materialStatus"`
	Source           json.RawMessage     `json:"source"`
	OfficialMaterial json.RawMessage     `json:"officialMaterial"`
	Material         coverageMaterial    `json:"material"`
	Assertions       []coverageAssertion `json:"assertions"`
}

type coverageAssertion struct {
	ID           string                      `json:"id"`
	Expected     string                      `json:"expected"`
	Status       string                      `json:"status"`
	Reason       string                      `json:"reason"`
	Observations []catalog.BehaviorAssertion `json:"observations"`
	Waiver       json.RawMessage             `json:"waiver"`
}

func loadCoverage(snapshot *catalog.BehaviorSnapshot, options Options) (coverageView, error) {
	view := coverageView{
		revision: options.SDKRevision, note: "缺少 SDK 运行报告。",
		waivers:         make(map[catalog.AdmissionItem]catalog.AdmissionWaiver, len(snapshot.Admission.Waivers)),
		waiverMaterials: make(map[catalog.AdmissionItem]catalog.BehaviorMaterial, len(snapshot.Admission.Waivers)),
	}
	for _, waiver := range snapshot.Admission.Waivers {
		key := catalog.AdmissionItem{
			Provider:    waiver.Provider,
			BehaviorRef: catalog.BehaviorRef{Case: waiver.Case, Variant: waiver.Variant},
		}
		view.waivers[key] = waiver
		if material, ok := catalog.AdmissionWaiverMaterial(snapshot, waiver); ok {
			view.waiverMaterials[key] = material
		}
	}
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
	case !report.Matrix.matchesCatalog(expectedCoverageMatrix(snapshot)):
		view.note = "报告的矩阵计数与当前目录不匹配。"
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

func expectedCoverageMatrix(snapshot *catalog.BehaviorSnapshot) coverageMatrix {
	matrix := coverageMatrix{Cases: len(snapshot.Cases), AdmissionSlots: len(snapshot.Admission.Items)}
	assertionCounts := map[catalog.BehaviorRef]int{}
	for _, behavior := range snapshot.Cases {
		for _, execution := range behavior.Executions {
			ref := catalog.BehaviorRef{Case: behavior.Key, Variant: execution.Variant}
			assertionCounts[ref] = len(behavior.Assertions) + len(execution.Assertions)
			matrix.Slots += len(execution.Bindings)
		}
	}
	admissionCases := map[string]bool{}
	for _, item := range snapshot.Admission.Items {
		matrix.AdmissionAssertions += assertionCounts[item.BehaviorRef]
		admissionCases[item.Case] = true
	}
	matrix.AdmissionCases = len(admissionCases)
	matrix.CapabilitySlots = matrix.Slots - matrix.AdmissionSlots
	return matrix
}

func (matrix coverageMatrix) matchesCatalog(expected coverageMatrix) bool {
	return matrix.Cases == expected.Cases && matrix.Slots == expected.Slots &&
		matrix.AdmissionCases == expected.AdmissionCases && matrix.AdmissionSlots == expected.AdmissionSlots &&
		matrix.AdmissionAssertions == expected.AdmissionAssertions && matrix.CapabilitySlots == expected.CapabilitySlots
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
			key := catalog.AdmissionItem{Provider: agent, BehaviorRef: run.BehaviorRef}
			var waiver *catalog.AdmissionWaiver
			if candidate, ok := view.waivers[key]; ok {
				waiver = &candidate
			}
			var pinned *catalog.BehaviorMaterial
			if candidate, ok := view.waiverMaterials[key]; ok {
				pinned = &candidate
			}
			status, reason := row.result(run, tier, binding, pinned, waiver)
			if reason == "" && binding.Mode != "live-selected-path" {
				reason = binding.Reason
			}
			fmt.Fprintf(out, "| %s | %s | %s | `%s` | %s | %s | %s |\n",
				agent, assertionLink(run, run.BehaviorRef.String()), label, binding.Mode, official, status, escape(reason))
		}
	}
}

func (row coverageRow) result(run execution, tier string, binding catalog.BehaviorBinding, pinned *catalog.BehaviorMaterial, waiver *catalog.AdmissionWaiver) (string, string) {
	if row.Provider == "" {
		return "未验证", ""
	}
	if row.Status == "waived" {
		return row.waivedResult(run, tier, binding, pinned, waiver)
	}
	if row.hasWaiverMarkers() {
		return "未验证", "报告包含无当前策略授权的豁免"
	}
	if row.CaseID != run.Run.MaterialID || row.Tier != tier || !row.matchesAssertions(run.Checks) {
		return "未验证", "报告行与当前执行项的合同不匹配"
	}
	switch row.Status {
	case "passed", "supported":
		if (row.Status == "passed") != (tier == "admission") || !row.CoverageEligible ||
			row.Artifact == "" || row.MaterialStatus != "available" || row.SimulationStatus != "passed" ||
			!row.matchesMaterial(binding.BaselineMaterial) || row.hasExecutionErrors() {
			return "未验证", "缺少符合当前执行项的材料或严格回放证据"
		}
		return "通过", row.Artifact + "/summary.json"
	case "failed":
		return "失败", cmp.Or(row.Error, row.assertionReason(), row.Artifact)
	default:
		return "未验证", cmp.Or(row.MissingReason, row.assertionReason())
	}
}

func (row coverageRow) hasExecutionErrors() bool {
	return row.Error != "" || row.MaterialError != "" || row.ProtocolError != "" ||
		row.BridgeError != "" || row.CleanupError != "" || row.CoverageNote != ""
}

func (row coverageRow) hasWaiverMarkers() bool {
	for _, assertion := range row.Assertions {
		if assertion.Status == "waived" || !absentCoverageWaiver(assertion.Waiver) {
			return true
		}
	}
	return false
}

func (row coverageRow) waivedResult(run execution, tier string, binding catalog.BehaviorBinding, pinned *catalog.BehaviorMaterial, waiver *catalog.AdmissionWaiver) (string, string) {
	if waiver == nil {
		return "未验证", "报告包含无当前策略授权的豁免"
	}
	if tier != "admission" || row.Provider != waiver.Provider || row.BehaviorRef != waiver.BehaviorRef ||
		row.CaseID != run.Run.MaterialID || row.Tier != "admission" || !row.Committed {
		return "未验证", "报告行与当前豁免或原始执行事实不匹配"
	}
	if len(run.Checks) == 1 && binding.Mode == "planned" && binding.BaselineMaterial == nil {
		if pinned != nil {
			return "未验证", "整项豁免不得绑定材料"
		}
		return row.wholeExecutionWaivedResult(run, binding, waiver)
	}
	if len(run.Checks) > 1 && binding.Mode == "live-selected-path" {
		return row.assertionWaivedResult(run, binding, pinned, waiver)
	}
	return "未验证", "报告豁免范围与当前执行项不匹配"
}

func (row coverageRow) wholeExecutionWaivedResult(run execution, binding catalog.BehaviorBinding, waiver *catalog.AdmissionWaiver) (string, string) {
	if row.Binding != binding.Mode || row.ReplayVerified || row.CoverageEligible ||
		row.SimulationStatus != "unverified" || row.MaterialStatus != "not-evaluated" ||
		row.Verification != "unverified" || row.Adoption != "missing" {
		return "未验证", "报告行与当前豁免或原始执行事实不匹配"
	}
	if row.Artifact != "" || row.Output != "" || len(row.RunIDs) != 0 || len(row.SessionIDs) != 0 ||
		row.Error != "" || row.MaterialError != "" || row.ProtocolError != "" || row.BridgeError != "" ||
		row.CleanupError != "" || row.CoverageNote != "" || !row.Material.empty() ||
		!emptyCoverageJSON(row.Source) || !emptyCoverageJSON(row.OfficialMaterial) {
		return "未验证", "豁免报告仍包含运行、材料、来源或错误证据"
	}
	if len(row.Assertions) != 1 {
		return "未验证", "报告未保留豁免执行项的唯一断言"
	}
	assertion := row.Assertions[0]
	if assertion.ID != waiver.Assertion || assertion.Expected != run.Checks[waiver.Assertion] ||
		assertion.Status != "waived" || len(assertion.Observations) != 0 ||
		(assertion.Reason != "" && assertion.Reason != waiver.Reason) {
		return "未验证", "报告断言与当前豁免不匹配"
	}
	var reported catalog.AdmissionWaiver
	if len(assertion.Waiver) == 0 || json.Unmarshal(assertion.Waiver, &reported) != nil || reported != *waiver {
		return "未验证", "报告的豁免对象与当前策略不匹配"
	}
	return "已豁免", fmt.Sprintf("%s %s 已知问题；未产生当前 SDK 执行证据", waiver.Provider, waiver.AgentVersion)
}

func (row coverageRow) assertionWaivedResult(run execution, binding catalog.BehaviorBinding, pinned *catalog.BehaviorMaterial, waiver *catalog.AdmissionWaiver) (string, string) {
	if binding.BaselineMaterial == nil || pinned == nil || *binding.BaselineMaterial != *pinned || row.Binding != binding.Mode ||
		!row.ReplayVerified || row.CoverageEligible || row.SimulationStatus != "passed" ||
		row.MaterialStatus != "available" || row.Verification != "passed" || row.Adoption != "admitted" ||
		row.Artifact == "" || len(row.RunIDs) == 0 || row.hasExecutionErrors() ||
		!row.matchesMaterial(pinned) || row.Material.DescriptorSHA256 != pinned.DescriptorSHA256 {
		return "未验证", "部分豁免缺少当前旧材料的真实严格回放或其他断言证据"
	}
	if !row.matchesPartialWaiverAssertions(run.Checks, *waiver) {
		return "未验证", "部分豁免报告未按当前策略精确保留通过断言与豁免断言"
	}
	return "已豁免", fmt.Sprintf("%s %s 已知问题；其余 %d 个断言由当前严格回放通过", waiver.Provider, waiver.AgentVersion, len(run.Checks)-1)
}

func (row coverageRow) matchesPartialWaiverAssertions(checks map[string]string, waiver catalog.AdmissionWaiver) bool {
	if len(row.Assertions) != len(checks) {
		return false
	}
	for i, id := range slices.Sorted(maps.Keys(checks)) {
		assertion := row.Assertions[i]
		if assertion.ID != id || assertion.Expected != checks[id] {
			return false
		}
		if id == waiver.Assertion {
			var reported catalog.AdmissionWaiver
			if assertion.Status != "waived" || len(assertion.Observations) != 0 ||
				(assertion.Reason != "" && assertion.Reason != waiver.Reason) || len(assertion.Waiver) == 0 ||
				json.Unmarshal(assertion.Waiver, &reported) != nil || reported != waiver {
				return false
			}
			continue
		}
		if assertion.Status != "passed" || len(assertion.Observations) == 0 || !absentCoverageWaiver(assertion.Waiver) {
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

func (material coverageMaterial) empty() bool {
	return material.DescriptorSHA256 == "" && material.ID == "" && material.Kind == "" &&
		material.Action == "" && material.Provider == "" && material.CaseID == "" && material.Provenance == "" &&
		material.PlanSHA256 == "" && material.ManifestSHA256 == "" && material.RecordingSHA256 == "" &&
		len(material.Connections) == 0
}

func emptyCoverageJSON(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("{}"))
}

func absentCoverageWaiver(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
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
