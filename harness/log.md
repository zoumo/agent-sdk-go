# SDK harness 更新记录

## 2026-12-26

* [Pi 已保存历史分页快照](modules/pi/native-protocol.md#已保存历史分页快照)定义创建时写方协作、固定版本、分页副本和资源边界，保留独立单页查询。

* [模型发现](modules/agent/design.md#模型发现)定义可选 Core `ModelLister` 的五适配器原生路径、快照和取消语义、失败与验收；[TypeSpec](modules/agent/core.tsp)同步查询选项和目录值类型。

## 2026-12-25

* [ADR 0015](adr/0015-unbounded-live-event-fifo.md) 统一五种 Agent 和显式回放的实时积压策略，并说明独立协议与身份限额。

## 2026-12-23

* Antigravity ACP v1 支持区间保持最低 1.6.1，推进最新验证版本到 1.6.2；同步更新原生协议基线、支持列表与录制材料。

## 2026-12-22

* [统一 Session](modules/agent/design.md) 将后台定向取消移至可选接口 `BackgroundCanceler`。
* [统一事件](modules/agent/events.md)明确完整回复、原生用户回显和工具终态要求，[Provider 矩阵](modules/agent/provider-matrix.md)列出各适配器的投影来源。
- [用量更新](modules/agent/events.md#用量更新) 的回合与累计总数可附带缓存读取和创建的 token 数。

## 2026-12-19

* Agent 支持列表统一最低支持版与首次录制、验证基线。Claude Code 沿用 2.1.341，[Codex](modules/codex/native-protocol.md) 采用 0.179.0，[Pi](modules/pi/native-protocol.md) 采用 1.10.0，[Antigravity](modules/antigravity/native-protocol.md) 采用 1.6.1。提升下限时按升级流程全量重录。
* 新增 [ADR 0014](adr/0014-opencode-shared-mcp.md)，记录 OpenCode Server 的 MCP 注册范围与会话权限边界。

## 2026-12-18

- Codex 为有原生线程来源的根、子事件统一保留 `sourceThreadId`，便于下游按来源区分相同消息 ID。

* [ADR 0013](adr/0013-session-uncertainty.md) 明确[输入接纳](modules/agent/design.md#回执)和[共享会话的实时观察](modules/agent/events.md#共享会话的实时观察)各自需要的证据。
* [恢复选项](modules/agent/core.tsp)增加 `requireUnarchived`。[自动重连](modules/agent/design.md#按-id-归档)在确认 Codex 原生归档后拒绝附着。

## 2026-12-17

* [Codex 显式恢复](modules/agent/design.md#按-id-归档)按原 ID 识别并解档主线程，规定回放身份核验与自动重连边界。
* [按 ID 归档](modules/agent/design.md#按-id-归档)定义 Codex Core 的可选接口、[主线程状态查询](modules/client/session.md#归档与恢复)与重复请求回执。

* [输入回执](modules/agent/design.md#输入操作的-provider-实现)明确 Claude 已写 UUID 和 Codex 迟到审批的归属。[Pi](modules/pi/native-protocol.md#前台结算与后台工作) 明确响应先于写入完成时的返回顺序。
* [输入准入](modules/agent/design.md#生命周期与状态)按实际写入是否结束决定，允许回执未知后的独立提交和注入。

## 2026-12-14

* [原生事件](modules/agent/events.md#原生事件)沿用统一事件的字段匹配规则，明确 `raw` 的 JSON 语义保留范围。

* 确定[实时状态快照](adr/0010-session-status-snapshot.md)、[原生后台发现](adr/0011-native-background-discovery.md)和[定向取消](adr/0012-background-cancel-capability.md)的架构决策。

## 2026-12-13

* [中断回执](modules/agent/design.md#中断回执)增加 Codex 和 Claude 的[按目标复用选项](modules/agent/core.tsp)。

* [工作事件](modules/agent/events.md)区分根工作、子线程、失活与终态。[输入回执](modules/agent/design.md)保留工作关联与写前拒绝证据。

* [打开失败的证据](modules/agent/design.md#打开失败的证据)与 [OpenFailure](modules/agent/core.tsp) 分别表达本次附着释放和恢复材料缺失。
* [ADR 0008](adr/0008-event-identity.md) 确定[条目更新和分块关联](modules/agent/events.md#事件信封)的边界，统一[工具调用字段](modules/agent/events.tsp)与[示例](modules/agent/event-examples.tsp)，补充[补偿验收](modules/agent/design.md#历史补偿验收)。
* [中断回执](modules/agent/design.md#中断回执)在成功与失败时均保留控制发送证据。[ADR 0009](adr/0009-interrupt-acceptance.md)
* [四适配器启动声明](modules/agent/design.md#启动声明)和[进程内配置](modules/agent/core.tsp)区分 Launch 与 Connect，明确托管监听、重连归属和[可选原生认证](modules/codex/native-protocol.md#原生连接入口)。

## 2026-12-12

* [Codex Session 交接](modules/agent/design.md#codex-session-独立恢复)明确计时、拒写与新回答权的生效边界，补充[跨 Turn 暂存完整事实](modules/agent/events.md#codex-历史补偿和实时合并)的交付规则。

* [Codex 历史补偿和实时合并](modules/agent/events.md#codex-历史补偿和实时合并)明确按 Turn、Item 和事实类型核对的范围、候选附着的暂存与释放、下游可识别的[事件身份](modules/agent/events.tsp)和允许的缺口。补充[恢复历史边界](modules/codex/native-protocol.md#恢复历史边界)及[验收条件](modules/agent/design.md#历史补偿验收)。

* [Codex Session 独立恢复](modules/agent/design.md#codex-session-独立恢复)明确首次执行后独享 30 秒、优先调度、重试和关闭边界。同步[原生重新附着](modules/codex/native-protocol.md#统一层重新附着)、[原流续读](modules/agent/events.md#session-附着关闭与原因稳定性)、[操作回执](modules/agent/core.tsp)、[回答引用](modules/agent/values.tsp)和[动态工具](modules/agent/session-options.md)的跨代次规则。

* [Codex 共享连接恢复](modules/agent/design.md#codex-共享连接恢复)与[Core 接口](modules/agent/core.tsp)明确 120 秒期限、重试间隔、代次隔离、就绪和停止条件，衔接[原生断线结算](modules/codex/native-protocol.md#断线与关停)，补充双传输重启与可控时钟验收。

* [Codex Core 配置](modules/agent/design.md#codex-连接配置)和[构造参数](modules/agent/core.tsp)统一使用 `Connection` 选择三种[原生来源](modules/codex/native-protocol.md#原生连接入口)，将[协议流注入](modules/replay/mock.md#codex-流注入)限定在测试与仿真，并明确外部服务归属和验收条件。

* [Codex 原生连接](modules/codex/native-protocol.md#原生连接入口)增加通过绝对路径连接已有 Unix socket 的 `NewUnix`，网络入口改为 `NewWebSocket`。明确两种 WebSocket 传输的认证边界、构造取消、单次连接的终止与[验收条件](modules/codex/native-protocol.md#原生连接验收)。

* [Codex 原生协议](modules/codex/native-protocol.md#兼容性)固定到 0.177.3，分页条目改用 `ThreadTurnsListTurn`，明确新增具名字段的可空性和 `UnknownFields` 重名时的编码错误。

* [统一 Agent](modules/agent/design.md#connection-归属与代次)明确四种适配器的连接归属、代次和进程退出影响。[Core 与 Session 合同](modules/agent/core.tsp)统一用 `wait()` 观察终态，移除统一 Session 的 `done()` 与 `err()`，同步[事件排空](modules/agent/events.md#session-附着关闭与原因稳定性)、[Claude 身份核对](modules/claude/design.md#身份确认)和[Antigravity 退出证据](modules/antigravity/native-protocol.md#session-进程证据)。

## 2026-12-11

* [统一 Session](modules/agent/design.md#查询待答交互)、[Core 合同](modules/agent/core.tsp)和[Provider 能力矩阵](modules/agent/provider-matrix.md#b-组可选接口)新增可选只读接口 `PendingInteractionReader`，支持在当前附着查询待答交互的原请求事件副本，首批覆盖 Codex 与 Claude。

* [Claude 原生协议](modules/claude/native-protocol.md#兼容性)和[统一适配器](modules/claude/design.md#身份确认)将启动门槛提高到稳定版 2.1.341，保留 2.1.293 作为会话历史、关系和回放基线。

* [Claude 外部 MCP 配置](modules/client/session.md#interface-claude-external-mcp)和[真实 IncomingRequest](modules/client/session.md#interface-真实-incomingrequest)记录 initialize 的 MCP 声明传输、`mcp_servers_applied` 的采用确认边界，以及产品路径不使用 `--mcp-config` 且无 argv 回退。

## 2026-12-10

* [本地子进程生命周期](modules/agent/design.md#本地子进程生命周期)明确历史回放中断和实时事件交付失败各自的释放结果。

* [Antigravity 进程证据](modules/antigravity/native-protocol.md#session-进程证据)明确 stdout EOF、连接故障和进程等待无法确认退出时的行为，以及显式关闭的退出诊断。

## 2026-12-09

* [Codex Core 进程证据](modules/codex/native-protocol.md#本地-app-server-的退出与释放)记录共享 app-server 的退出与连接释放结果，包括从未打开 Session 的 Core。
* [本地子进程生命周期](modules/agent/design.md#本地子进程生命周期)和 [Claude Session 进程证据](modules/claude/design.md#session-进程证据)区分进程退出、原生资源清理与已接纳输出交接。
* [原生进程环境](modules/client/design.md#process-environment-declarations)定义 Agent 与 stdio MCP 共享的声明、解析顺序与启动快照。Go 进程选项只保留 `Env`，完整环境由声明表示。
* [Pi Session 进程证据](modules/pi/native-protocol.md#session-进程证据)区分 RPC 子进程退出、资源释放和原生输出移交。Open 与 Resume 各自绑定本次子进程。

* [Antigravity 进程证据](modules/antigravity/native-protocol.md#session-进程证据)为本地 `Open` 和 `Resume` 分开报告进程退出与输出排空。ACP EOF 不代表进程退出。

## 2026-12-07

* [Claude 原生协议](modules/claude/native-protocol.md#主会话重命名)和[能力矩阵](modules/agent/provider-matrix.md)补充当前附着的 `rename_session` 写入及独立读回边界。
* [Pi 原生协议](modules/pi/native-protocol.md#设置会话标题)、[统一 Session](modules/agent/design.md#设置原生标题)与[Provider 能力矩阵](modules/agent/provider-matrix.md#b-组可选接口)接入 Pi 的 `TitleSetter`，复用 `set_session_name` 并记录规范化与空会话落盘边界。
* [统一 Session](modules/agent/design.md#设置原生标题)增加可选的 `TitleSetter`。Codex 用当前附着写入标题，原生确认不作为标题读回。
* [统一实时事件](modules/agent/events.md#用量更新)将 `session.usage_update` 切换为 `context`、`turn`、`totals` 三块合同。缺省、显式零和未知分开表达，`turn` 与 `totals` 均为绝对观测。
* [Claude 统一适配器](modules/claude/design.md#身份确认)允许恢复后重复出现匹配的 `system/init`，每次刷新观察元数据；回放或身份冲突仍终止 Session。
* [Pi Session 扩展](modules/pi/native-protocol.md#扩展加载)按 SemVer 检查 1.6.0 下限。[ADR 0007](adr/0007-sdk-replay-package-ownership.md#driver-与共享扩展)区分当前扩展与录制时的冻结输入。

## 2026-12-03

* [Codex 原生协议](modules/codex/native-protocol.md)固定到 0.172.0，并记录冷恢复时原生 enrollment 字段的变化条件。

* [SDK 共同验收](acceptance/validation-cases.md#行为目录与发布准入)定义七个用户目标、独立行为、具名变体和版本化准入。同步 [Replay 选择器](modules/replay/fixture.md#case-与-agent-type-配置)及[逐断言验证证据](modules/replay/verification.md#行为与证据)。

* [统一事件](modules/agent/events.md)移除实时信封的 `native`。`session.state_update` 使用 `previousState: "unknown"` 表示无法确认前态。

## 2026-12-02

* [Replay 严格 mock](modules/replay/mock.md#antigravity-acp)加入 Antigravity ACP 的请求匹配、路径别名和恢复会话身份合同。

* [Antigravity ACP 原生协议](modules/antigravity/native-protocol.md)成为稳定合同。[Provider 能力矩阵](modules/agent/provider-matrix.md)和 [Session 配置](modules/agent/session-options.md)记录适配器能力与配置映射。[统一事件](modules/agent/events.md#事件信封)和 [TypeSpec](modules/agent/events.tsp)加入可选的 `native` 实时帧。

* Codex 通过原生命名空间注册并执行[会话级 DynamicTools](modules/agent/session-options.md#会话级-dynamictools)。原生连接默认启用 [`experimentalApi`](modules/codex/native-protocol.md#初始化实验-api)。

* [会话级 DynamicTools](modules/agent/session-options.md#会话级-dynamictools)定义统一注册、取消和结果语义。[Claude](modules/claude/design.md#会话级-dynamictools)通过 SDK MCP 绑定 Go handler。

## 2026-12-01

* [官方录制合同](modules/replay/verification.md#录制模型选择)约定官方 case 真实录制的模型选择顺序：默认 DeepSeek，模型切换用例使用 `glm-5.3`，两者均不可用时回退 `gpt-6.1-terra` 或 `gemini-4-neon`。

* [Provider 能力矩阵](modules/agent/provider-matrix.md)按 A/B/C/D 四组汇总 Codex、Claude、Pi 的能力差异，并收录 Antigravity ACP 的 `draft` 候选评估。[统一 Agent](modules/agent/design.md#能力接口)采用 7 域 `Capabilities`、`ToolOptions` 和 `EffectiveTools`。

* [统一历史回放](modules/agent/events.md#历史回放流)通过同一事件流交付历史、完成标记和实时事件。

## 2026-12-01

* [统一历史回放](modules/agent/design.md#恢复并读取历史)定义可选的两阶段恢复、内容记录和完成证据。[Codex](modules/codex/native-protocol.md#附着历史读取)定义读取边界及兼容路径。

## 2026-11-30

* [维护规则](AGENTS.md)区分协议兼容范围、设计确认与运行证据。SDK 仿真按 [Replay 执行报告](modules/replay/mock.md#executionreport)读取回放结论，并单独验证 SDK 业务结果。

* SDK 通过包名公开合同和示例入口，供下游从 GitHub 安装。

* [维护规则](AGENTS.md#okf-文档与引用)采用 OKF 0.3 的路径解析规则，允许注明外部来源。仓库检查 Git 可见的 Markdown 本地引用边界。
* [统一实时事件](modules/agent/events.md)提供由 SDK 维护的分支示例和供宿主扩展的信封字段。
