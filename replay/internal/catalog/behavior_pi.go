package catalog

import (
	"slices"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
)

// These Pi captures cover each selected phase within a strict replay of the
// whole original interaction. Qualification remains attached to the old case.
func piAdoptedBehavior(selected BehaviorSelection, plan tool.Object, actual BehaviorMaterialIdentity) bool {
	baseline := selected.Binding.BaselineMaterial
	if selected.Provider != "pi" || baseline == nil ||
		baseline.Verification != "passed" || baseline.Adoption != "admitted" ||
		actual.PlanSHA256 != baseline.PlanSHA256 || actual.ManifestSHA256 != baseline.ManifestSHA256 ||
		actual.RecordingSHA256 != baseline.RecordingSHA256 {
		return false
	}
	if selected.Case == "history.discover-session-metadata" {
		// The original transcript covers independent discovery and metadata
		// along with the broader saved-content check.
		return selected.LegacyCase == "SDK-CASE-033"
	}
	if !selected.Admission {
		return false
	}
	switch selected.Case {
	case "conversation.append-during-execution", "config.select-effort-at-open", "config.switch-effort-between-turns":
		return true
	case "session.close-and-release", "session.stop-core", "config.append-system-instruction-at-open", "config.replace-system-instruction-at-resume":
		return plan["piAdmission"] == true
	default:
		return false
	}
}

// Effective Pi paths describe the adapter or native RPC API that the current
// SDK driver exercises. The original binding remains available in Native.
func bindPiBehavior(legacy string, run *BehaviorExecution, binding *BehaviorBinding) {
	if binding.Mode != "live-selected-path" {
		return
	}
	binding.PublicPath = slices.Clone(run.PublicPath)
	switch legacy {
	case "SDK-CASE-001", "SDK-CASE-002":
		binding.PublicPath = []string{"client/pi.Attach", "client/pi.Session.Prompt", "client/pi.Session.Receive"}
	case "SDK-CASE-005":
		binding.Reason = "既有材料通过原生 Steer 在输出进度后发送第二次输入。新录制使用带 steer 选项的原生 prompt。"
		binding.PublicPath = []string{"client/pi.Session.Prompt", "client/pi.Session.Receive", "client/pi.Session.Steer"}
	case "SDK-CASE-008", "SDK-CASE-009", "SDK-CASE-010", "SDK-CASE-011":
		binding.Reason = "Pi Session 扩展发起与原工具关联的确认请求，SDK 按原交互标识答复。"
		binding.PublicPath = []string{"agent/pi.Core.OpenWithOptions", "agent.Session.Events", "agent.Session.Answer"}
	case "SDK-CASE-012":
		binding.Reason = "Pi 扩展支持持有审批并处理控制回执。当前缺少已采用的官方材料。"
	case "SDK-CASE-013", "SDK-CASE-014":
		binding.Reason = "Pi 扩展分别发出 select 和 input UI 请求。原生 RPC 以原请求 ID 答复。"
		binding.PublicPath = []string{"client/pi.Session.Receive", "client/pi.Session.RespondUI"}
	case "SDK-CASE-021":
		binding.PublicPath = []string{"client/pi.Open", "client/pi.Session.State", "client/pi.Session.Prompt", "client/pi.Session.Receive"}
	case "SDK-CASE-022", "SDK-CASE-023", "SDK-CASE-024":
		binding.PublicPath = []string{"client/pi.Session.Prompt", "client/pi.Session.SetModel", "client/pi.Session.State", "client/pi.Session.Receive"}
	case "SDK-CASE-027":
		binding.PublicPath = []string{"client/pi.Open", "client/pi.Session.State", "client/pi.Session.SetThinkingLevel", "client/pi.Session.Prompt"}
	case "SDK-CASE-030":
		binding.PublicPath = []string{"client/pi.Session.Prompt", "client/pi.Session.Receive", "client/pi.Session.Abort"}
	case "SDK-CASE-031":
		binding.Reason = "Pi 进程属于 Session，由 Session.Close 释放。Core.Stop 终止 Core 并拒绝后续操作。"
	case "SDK-CASE-033":
		binding.PublicPath = []string{"client/pi.ListSessions", "client/pi.GetSessionInfo"}
	case "SDK-CASE-036":
		binding.PublicPath = []string{"client/pi.Session.Entries", "client/pi.ReadSessionHistory"}
	case "SDK-CASE-037", "SDK-CASE-038":
		binding.PublicPath = []string{"client/pi.Session.Prompt", "client/pi.Session.Receive", "client/pi.Session.State"}
	case "SDK-CASE-043":
		binding.Reason = "按原生 Session ID 只读查询保存的主会话。录制含两轮及原生历史文件。"
		binding.PublicPath = []string{"agent.Session.Close", "agent/pi.Core.ReadMainHistory"}
	case "SDK-CASE-044":
		binding.Reason = "两条原生连接分别打开和恢复同一个保存的 Session，并验证恢复后使用先前上下文。"
	case "SDK-CASE-045":
		binding.Reason = "同一已采用材料保留 Open 与 Resume 的两个原生连接和各自的追加指令。"
	case "SDK-CASE-046":
		binding.Reason = "Pi 扩展通过 stdio 连接受控 MCP 服务。材料记录调用、关联标记和任务结果。"
	case "SDK-CASE-047":
		binding.Reason = "Pi 扩展通过 Streamable HTTP 连接受控 MCP 服务。材料独立记录调用、关联标记和任务结果。"
	}
}
