// Package catalogview renders the behavior catalog and an optional SDK report.
package catalogview

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/zoumo/agent-sdk-go/replay/internal/catalog"
)

type Options struct {
	Query        string
	Provider     string
	CoveragePath string
	SDKRevision  string
}

type execution struct {
	catalog.BehaviorRef
	Title    string
	Goal     string
	Run      catalog.BehaviorExecution
	Checks   map[string]string
	Required []string
}

func Render(snapshot *catalog.BehaviorSnapshot, options Options) (string, error) {
	options.Query = strings.TrimSpace(options.Query)
	executions, err := findExecutions(snapshot, options)
	if err != nil {
		return "", err
	}
	showCoverage := options != (Options{})
	var coverage coverageView
	if showCoverage {
		coverage, err = loadCoverage(snapshot, options)
		if err != nil {
			return "", err
		}
	}

	var out strings.Builder
	out.WriteString("# SDK 行为目录\n\n")
	if !showCoverage {
		out.WriteString("<!-- 由 agent-replay catalog 生成。 -->\n\n")
	}
	fmt.Fprintf(&out, "- 合同版本 `%s`，目录 SHA-256 `%s`\n- [发布准入清单](../data/behavior/%s) `%s`，SHA-256 `%s`\n",
		snapshot.ContractVersion, snapshot.CatalogSHA256, catalog.AdmissionFile, snapshot.Admission.Version, snapshot.Admission.SHA256)

	if showCoverage {
		fmt.Fprintf(&out, "- 材料快照 SHA-256 `%s`\n", snapshot.BaselineMaterialManifestSHA256)
	} else {
		out.WriteString("\n查阅 [provider 覆盖视图和仿真报告](../README.md#查找行为与材料)。\n")
	}
	if options.Query == "" {
		writeJourneys(&out, snapshot.Journeys, executions)
		writeGoals(&out, snapshot.Goals, executions)
		writeAdmission(&out, executions, snapshot.Admission.Waivers)
	} else {
		out.WriteString("\n## 查找结果\n\n")
		writeExecutionTable(&out, executions)
		writeWaiverDetails(&out, executions, snapshot.Admission.Waivers)
	}
	if showCoverage {
		writeCoverage(&out, coverage, executions, options.Provider)
	}
	writeAssertions(&out, executions)
	return out.String(), nil
}

func findExecutions(snapshot *catalog.BehaviorSnapshot, options Options) ([]execution, error) {
	query := strings.ToLower(strings.TrimSpace(options.Query))
	required := map[catalog.BehaviorRef][]string{}
	for _, item := range snapshot.Admission.Items {
		if options.Provider == "" || options.Provider == item.Provider {
			required[item.BehaviorRef] = append(required[item.BehaviorRef], item.Provider)
		}
	}
	for _, providers := range required {
		slices.Sort(providers)
	}

	var matches []execution
	knownProvider := options.Provider == ""
	for _, behavior := range snapshot.Cases {
		for _, run := range behavior.Executions {
			ref := catalog.BehaviorRef{Case: behavior.Key, Variant: run.Variant}
			_, bound := run.Bindings[options.Provider]
			knownProvider = knownProvider || bound
			if (options.Provider != "" && !bound) || !matchesQuery(query, behavior.Title, ref, run.MaterialID) {
				continue
			}
			checks := make(map[string]string, len(behavior.Assertions)+len(run.Assertions))
			maps.Copy(checks, behavior.Assertions)
			maps.Copy(checks, run.Assertions)
			matches = append(matches, execution{
				BehaviorRef: ref, Title: behavior.Title, Goal: behavior.Goal,
				Run: run, Checks: checks, Required: required[ref],
			})
		}
	}
	if !knownProvider {
		return nil, fmt.Errorf("unknown behavior catalog provider %q", options.Provider)
	}
	if len(matches) == 0 {
		return nil, fmt.Errorf("no behaviors match %q", options.Query)
	}
	return matches, nil
}

func matchesQuery(query, title string, ref catalog.BehaviorRef, materialID string) bool {
	if strings.EqualFold(query, materialID) || query == strings.TrimPrefix(materialID, "SDK-CASE-") {
		return true
	}
	return strings.Contains(strings.ToLower(title), query) || strings.Contains(ref.String(), query)
}

func writeJourneys(out *strings.Builder, journeys []catalog.Journey, executions []execution) {
	byRef := make(map[catalog.BehaviorRef]execution, len(executions))
	for _, run := range executions {
		byRef[run.BehaviorRef] = run
	}
	out.WriteString("\n## 旅程\n")
	for _, journey := range journeys {
		fmt.Fprintf(out, "\n### %s\n\n", escape(journey.Title))
		if journey.Description != "" {
			fmt.Fprintf(out, "%s\n\n", escape(journey.Description))
		}
		for i, ref := range journey.Cases {
			if run, ok := byRef[ref]; ok {
				fmt.Fprintf(out, "%d. %s\n", i+1, assertionLink(run, run.Title))
			}
		}
	}
}

func writeGoals(out *strings.Builder, goals []catalog.Goal, executions []execution) {
	out.WriteString("\n## 用户目标\n")
	for _, goal := range goals {
		fmt.Fprintf(out, "\n### %s\n\n", escape(goal.Title))
		var entries []execution
		for _, run := range executions {
			if run.Goal == goal.ID || slices.Contains(goal.Related, run.Case) {
				entries = append(entries, run)
			}
		}
		writeExecutionTable(out, entries)
	}
}

func writeExecutionTable(out *strings.Builder, executions []execution) {
	out.WriteString("| 行为 | 语义键 | 变体 | 层级 | 断言 |\n| --- | --- | --- | --- | --- |\n")
	for _, run := range executions {
		scope := "能力"
		if len(run.Required) > 0 {
			scope = "准入"
			if len(run.Required) != len(run.Run.Bindings) {
				scope += "（" + strings.Join(run.Required, "、") + "）"
			}
		}
		fmt.Fprintf(out, "| %s | `%s` | %s | %s | %s |\n",
			escape(run.Title), run.Case, variantLabel(run), scope, assertionLink(run, "断言"))
	}
}

func writeAdmission(out *strings.Builder, executions []execution, waivers []catalog.AdmissionWaiver) {
	out.WriteString("\n## 准入清单\n\n| 执行项 | 必跑 provider | 断言 |\n| --- | --- | --- |\n")
	for _, run := range executions {
		if len(run.Required) > 0 {
			fmt.Fprintf(out, "| `%s` | %s | %s |\n",
				run.BehaviorRef, strings.Join(run.Required, "、"), assertionLink(run, "断言"))
		}
	}
	writeWaiverDetails(out, executions, waivers)
}

func writeWaiverDetails(out *strings.Builder, executions []execution, waivers []catalog.AdmissionWaiver) {
	var visible []catalog.AdmissionWaiver
	for _, waiver := range waivers {
		for _, run := range executions {
			if run.BehaviorRef == waiver.BehaviorRef && slices.Contains(run.Required, waiver.Provider) {
				visible = append(visible, waiver)
				break
			}
		}
	}
	if len(visible) == 0 {
		return
	}
	out.WriteString("\n### 已知问题豁免\n\n这些条目仍保留在 Required 中；豁免只说明列出的断言当前没有可交付的当前 SDK 执行证据，不代表该断言或整个执行项通过。\n\n")
	out.WriteString("| Provider | 执行项 | 断言 | Agent 版本 | 原因 | 证据 | 撤销条件 |\n| --- | --- | --- | --- | --- | --- | --- |\n")
	for _, waiver := range visible {
		fmt.Fprintf(out, "| %s | `%s` | `%s` | `%s` | %s | %s | %s |\n",
			escape(waiver.Provider), waiver.BehaviorRef, escape(waiver.Assertion), escape(waiver.AgentVersion),
			sentence(waiver.Reason), sentence(waiver.Evidence), sentence(waiver.RevokeWhen))
	}
}

func writeAssertions(out *strings.Builder, executions []execution) {
	out.WriteString("\n## 断言\n")
	for _, run := range executions {
		fmt.Fprintf(out, "\n<a id=%q></a>\n\n### `%s`\n\n", anchor(run), run.BehaviorRef)
		fmt.Fprintf(out, "%s。历史来源 `%s`。\n\n", escape(run.Title), run.Run.MaterialID)
		fmt.Fprintf(out, "**前置条件**\n\n%s。\n\n**公开入口**\n\n%s\n\n", sentence(run.Run.Preconditions), publicPath(run.Run.PublicPath))
		for i, step := range run.Run.Steps {
			fmt.Fprintf(out, "%d. %s。\n", i+1, sentence(step))
		}
		out.WriteByte('\n')
		for _, id := range slices.Sorted(maps.Keys(run.Checks)) {
			fmt.Fprintf(out, "- `%s`。%s。\n", id, sentence(run.Checks[id]))
		}
	}
}

func variantLabel(run execution) string {
	if run.BehaviorRef.Variant == "" {
		return "默认"
	}
	return "`" + run.BehaviorRef.Variant + "`"
}

func assertionLink(run execution, text string) string {
	return "[" + escape(text) + "](#" + anchor(run) + ")"
}

func anchor(run execution) string {
	if run.BehaviorRef.Variant == "" {
		return "case-" + run.Case
	}
	return "case-" + run.Case + "--" + run.BehaviorRef.Variant
}

func publicPath(paths []string) string {
	escaped := make([]string, len(paths))
	for i, path := range paths {
		escaped[i] = "`" + escape(path) + "`"
	}
	return strings.Join(escaped, "、")
}

func sentence(text string) string {
	return escape(strings.TrimRight(strings.TrimSpace(text), "。"))
}

var markdownEscaper = strings.NewReplacer(
	"&", "&amp;", "<", "&lt;", ">", "&gt;", "|", "&#124;",
	"\\", "&#92;", "[", "&#91;", "]", "&#93;", "`", "&#96;", "\r", "", "\n", " ",
)

func escape(text string) string {
	return markdownEscaper.Replace(text)
}
