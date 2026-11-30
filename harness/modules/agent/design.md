---
type: Module Design
title: 统一 Agent 的 Core 与 Session
description: 定义 Core 与 Session 的资源归属、工作准入、回答权限及与宿主的边界。
status: stable
---

# 统一 Agent 的 Core 与 Session

`agent` 为单个 Codex、Claude 或 Pi Session 提供统一的操作和实时事件。具体 adapter
管理原生资源、工作归属和回答权限。原生 SDK 提供各自的协议与历史查询。MASS 负责
应用侧的 Session 身份、多 Session 汇聚、历史导入和持久化。
[原生 Session 合同](../../../client/docs/session.md) · [独立历史查询](../../../client/docs/history-query.md)

从 [SDK 接入示例](../../../agent/README.md) 开始使用统一接口。依赖边界见[开发规范](../../../docs/architecture.md)。

## 分层与依赖

每个 adapter 实现 `agent.Core` 和 `agent.Session`，并调用对应的
`client/<provider>`。依赖方向和生产依赖由[包归属决策](../../../docs/adr/0007-sdk-replay-package-ownership.md)
及[开发规范](../../../docs/architecture.md)维护。各 adapter 使用
`corelease` 管理 Core 准入、共享资源和 Session lease，使用 `eventstream` 管理每个 Session 的事件队列、取流与清理
顺序。两者都不拥有原生观察、转换或交互状态机。`interactionledger` 另行保存
统一回答准入状态；adapter 私有 registry 独占原生回答句柄与结算逻辑。
MASS Runtime adapter 可以消费统一层，而 MASS Service、Store 和 transport 仍
只依赖 MASS 自己的合同。MASS 的配置、资源身份和恢复解释在构造 Core 前完成，
不进入 SDK adapter。

## SDK 构造与 Core

调用方通过具体 adapter 构造 Core，并显式提供原生配置。上层应用负责解析环境继承策略、
MCP 文件访问范围及最终的 MCP 列表。Core 在构造时固定 `Tracer`。实现须支持并发调用并及时返回。
SDK 隔离回调 panic，也不会配置 exporter 或等待导出。
[Codex Core 源码](../../../agent/codex/core.go) · [Claude Core 源码](../../../agent/claude/core.go) · [Pi Core 源码](../../../agent/pi/core.go)

### Core 接口

`Open` 完成初始化并确认原生身份后返回。`Resume` 要求恢复到原有的原生身份。
[Core 接口](../../../agent/core.go)

Core 可以跨 Session 共享原生连接（Codex），也可以只管理 Session 生命周期
（Claude 和 Pi）。Claude 和 Pi 的每个 Session 拥有自己的原生进程，在 `Close` 中释放。

Agent Core 是 Agent 级 adapter owner，与工具来源 `ToolProvider`、工具 payload
的 `provider` 字段和 MCP provider 不同。Core 错误使用 `core_stopped`、
`core_not_started`、`core_has_open_sessions`；Codex 资源获取失败使用
`core_start_failed`。

`Open` 与 `Resume` 共用配置字段。Adapter 在原生副作用前校验 provider 对这些字段的支持范围。
[创建和恢复选项](../../../agent/options.go) · [会话配置](../../../agent/session_config.go)

- `Cwd` 必须由调用方明确给出且为绝对路径；provider 不接受隐式工作目录。
- `PermissionPreset` 每次打开和恢复独立解析。默认值、原生覆盖方式和返回前的配置检查见
  [权限预设 ADR](../../../docs/adr/0005-session-permission-presets.md)。
- Claude `Open` 默认通过 `--await-claim` 启动，initialize 后发送
  `claim_session` 绑定工作目录，并从响应取得 CLI 分配的原生 session ID；
  SDK 不生成 session ID。claim 和权限配置检查成功后返回，不等待 `system/init`，
  不发送用户输入。
  原生 claim 与显式 `SessionID` 的互斥和身份确认见
  [原生创建合同](../../../client/docs/session.md#interface-session-与交付值)。
  每次收到符合原生创建合同的 init，adapter 都交付其中的可用命令列表。
  回放的 init、身份冲突或目录冲突以 `native_rejected` 终止 Session。
  该流程不依赖本地身份文件或刷新 API。
- `Resume` 必须定向并确认原原生身份；Claude 还必须在启动前预检保存材料，
  以只读 `get_status` 控制探针确认身份，并在返回前复核
  同一文件身份（见 [Claude 恢复身份](../../../agent/claude/docs/session.md#claude-resume-identity)）。恢复响应中的
  保存历史不转换为实时事件，也不重建旧交互权限。普通恢复只交付恢复后的新观察。
- 原生 resume 支持排除历史时，adapter 必须显式关闭保存内容的回放；如果原生
  连接仍收到保存记录，adapter 只能把它当作恢复/查询材料，不能生成统一 live
  `Event`、当前工作状态或回答权限。
- `AdditionalSystemPrompt` 按[追加系统提示合同](../../../agent/docs/session.md#additional-system-prompt)解释；其他已知不支持或无法解释的
  字段，在原生副作用前明确拒绝。
- `ProcessEnv` 按[环境配置](../../../agent/docs/session.md#environment-configuration)解释；只有 Session
  自有 CLI 进程的 provider 可以接受非空值，其他 provider 必须返回
  `unsupported`，不能映射到 app-server 或 shell 环境。
- `ShellEnv` 按[环境配置](../../../agent/docs/session.md#environment-configuration)解释；provider 不支持
  非空值时必须返回 `unsupported`，不能静默忽略或映射到更宽的作用域。
- `AgentQuestions` 请求关闭必须得到 false；请求开启但 adapter 不支持时，
  允许降级为 false。`RestrictLocalTools` 遵循[本地工具限制合同](../../../agent/docs/session.md#restrict-local-tools)。
  两者均通过 `Session.EffectiveFeatures()` 返回有效映射。
- 创建时的原生专用选项不进入共享 `OpenOptions`。具体 adapter 可以提供额外
  的创建方法，但必须返回同一个 `agent.Session`，不能形成第二套通用接口。
- `OpenOptions.MCPServers` 是 Runtime 默认项与本次 Session 声明合成后的最终
  external MCP 列表。原生 SDK 从本地绝对路径或 `MCPFiles` 内的相对路径解析各 server 的文件来源。
- Core 配置在构造时复制并固定，调用方后续修改原对象不影响运行。
- Core 的基础 `Capabilities` 由 adapter 在构造时供给，`corelease` 复制并
  冻结；`Start` 每次返回副本。Session 的有效能力和功能降级仍由 adapter 按
  Session 选项计算，不更新 Core 基础能力。
- `Start` 的单次原生资源获取与 `Stop` 串行；获取失败后 Core 保持未启动并可
  重试，Stop 被接纳后不能重新 `Start`。
- 进行中的 `Open` 和 `Resume` 计入 in-flight 操作，`Stop` 必须拒绝而不是等待。
  Open 的 callback 失败时，adapter 必须先完成原生清理，再由共享生命周期自动
  撤销 opening；之后 Core 仍可 Stop，也可继续使用到 Stop。
- Core 的 Session registry 持有活跃或正在清理的 lease。没有显式 `Close`
  时，原生观察终止必须先完成 native cleanup 并恰好释放一次 lease，之后才关闭
  `Done`；已经接纳的事件仍可排空，不再阻止 `Core.Stop`。显式 `Close` 已
  开始时，`Stop` 仍拒绝，直到该清理路径释放 lease。自然终止后的 `Session.Close`
  只复用同一 cleanup 结果，不重复 native cleanup 或 Core release。
- 首次被接纳的 `Stop` 是终止性的：release 至多执行一次，release 错误被缓存，
  后续 `Stop` 返回同一结果；即使 release 失败，`Start`、`Open` 和 `Resume`
  也不能再运行。没有未关闭 Session 时重复 Stop 返回缓存结果。

## Session

`Session` 和回执类型由[公开接口源码](../../../agent/session.go)定义。

### 生命周期与状态

- `ID` 在 `Open`/`Resume` 返回时必须非空，且在整个附着生命周期内保持不变。
  Codex 以启动/恢复响应确认身份；Claude 新建时按创建规则取得原生身份，
  并核对后续原生主消息。恢复时以关联的只读
  `get_status` 探针确认身份，init 与 hook lifecycle frame 不代替该探针。
- 每个 Session 只允许一个本地 `StartOrSteer` 写入在进行。并发调用返回
  `not_applied` 和空 `Submission`，不等待、不写第二帧，也不形成本地输入队列。
- `StartOrSteer` 先尝试加入可接受的当前工作；没有当前工作或原生调度可接收时，
  启动新工作或交给原生 best-effort 调度。没有当前工作时启动新工作是正确结果，
  不是错误。
- `StartOrSteer` 成功只表示输入已按该原生语义提交，不表示工作开始或完成。
  当前工作、新工作、best effort 和未应用是不同事实；收到消息 delta 和观察到
  工作开始仍是独立观察。
- 原生结果未知时返回 `outcome_unknown`，不自动重试。在 adapter 再次取得原生
  工作状态证据前，后续输入返回 `not_applied`，不写原生帧。
- `Interrupt` 只使用本 Session 已经确认的当前工作，不用最后收到的事件猜目标。
  Claude 的 best-effort 输入不证明特定当前工作已开始，但 adapter 会把该提交
  保留为交互归属与中断的候选目标，直到原生 idle 清除；没有候选或已确认工作
  时返回 `no_active_work`，不发出原生中断。
- `Close` 停止新操作并使未结算交互失效，不等待外部消费者。已经接纳的事件仍
  可以排空；原生清理结果与业务执行结果分别表达。重复 `Close` 返回同一清理
  结果。
- `Done`/`Err` 描述 Session 交互终止，不表示根任务成功。

### 回执

回执描述调用返回时可以证明的事实。

- `Sent`、`NativeAccepted`、`NativeRecorded` 是三种独立观察；nil 表示未观察，
  false 表示有明确否定证据。
- 不得把 `Sent=true` 提升为原生接受，也不得用后续观察补造此前阶段。
- Codex 能确认原生 turn 接受时填写 `NativeAccepted`；Claude 写入成功但不能
  确认 CLI 接受时，只填写能够证明的阶段。
- `InputNotApplied` 的 `Submission` 为空；调用方保留输入并自行决定何时重试。
  本地并发或未知状态拒绝只填 `Sent=false`；原生明确拒绝填 `Sent=true`、
  `NativeAccepted=false`，不补 `NativeRecorded`。
- `InputAppliedCurrentWork` 只在响应工作身份与已观察的活动工作一致时使用。
  已观察工作与响应身份不同，或此前没有当前工作时，使用
  `InputAppliedNewWork`。
- `InputAppliedBestEffort` 只证明本地写入完成。Claude 不因写入成功而声称当前
  turn 或下一 turn 已被原生调度；adapter 可以在内部保留该提交作为交互归属与
  `Interrupt` 的候选目标，该内部事实不改变回执。
- 取消确认不证明前台执行已经终止。原生结果未知时返回 `outcome_unknown`，
  不自动重试。

### 输入操作的 provider 实现

- Codex 的 `StartOrSteer` 只调用原生 `turn/start`，不依据本地 Busy 推断是否
  切换方法，也不自动改用其他原生调用。原生 `turn/start` 在可接受的当前 turn
  上按 start-or-steer 语义接收输入；响应 turn identity 与操作前已观察的活动
  turn 一致时为 `applied_current_work`，否则为 `applied_new_work`。
- Codex 能识别的原生明确拒绝（review/compact turn 不可并入、预期 turn 不匹配、
  输出 schema 不一致或当前无法接收输入）返回 `not_applied`，保留 `Sent=true`、
  `NativeAccepted=false`；响应缺少 turn identity 或写入结果未知时返回
  `outcome_unknown`，不重试。
- Claude 的 `StartOrSteer` 写入原生 user input，使用 `priority="next"` 和
  `shouldQuery=true`，由 CLI 决定并入当前工作还是排入下一轮。写入成功返回
  `applied_best_effort`；adapter 不伪造当前或下一 turn 身份，也不填写无法
  证明的 `NativeAccepted`。内部保留该提交作为交互归属与中断的候选目标，
  直到原生 idle 清除。
- 两个 adapter 共用同一组四个结果值，不增加 provider 专属结果。原生 state
  观察、消息 delta 和工作完成仍是输入回执之外的独立事实。

输入操作的取舍和未采用方案见
[ADR 0003](../../../docs/adr/0003-unified-start-or-steer.md)。

<a id="context-inject"></a>

### 仅注入上下文

[上下文注入接口和回执](../../../agent/inject.go)

- `Injector` 是 Session 的可选接口。它把用户上下文追加到本 Session，不请求
  新的模型响应；不调用启动、steer 或 interrupt，不建立平台输入队列，不等待
  idle，也不自动重试。不支持时返回 `unsupported`，不得降级成普通 prompt。
- `Inject` 与 `StartOrSteer` 使用相同的输入校验和 provider 内容块规则。
  Adapter 在原生写入前转换内容，保留块顺序。注入内容使用 `user` 角色。
- `Inject` 与 `StartOrSteer` 共用本地写入准入；已有输入正在写入，或前次
  `StartOrSteer` 结果未知时，`Inject` 返回 `failed_precondition` 和
  `Sent=false`，不写入。`Inject` 在途时的 `StartOrSteer` 仍返回
  `not_applied`。需要确定顺序的调用方须串行调用。
- closing/closed Session 拒绝新注入。成功注入不创建 work identity，不更新
  active work、交互归属、中断候选或 Session state；已经运行的工作保持原生语义。
- 回执只表达当次观察到的接受阶段，不表示消费时机、持久性、幂等性或恢复后仍可见。
  本地拒绝填 `Sent=false`；Codex 原生明确拒绝填 `Sent=true`、
  `NativeAccepted=false`；未知写入返回 `outcome_unknown`，调用方不可假定未应用
  并直接重试。注入失败不创建运行候选，也不把未知消费状态伪装成工作状态。

| Provider | 原生操作与版本边界 | 成功回执与消费边界 |
|---|---|---|
| Codex | `thread/inject_items` 接收 Responses API 的 `user` message。消息使用 `input_text`、`input_image` 和 `input_audio`。固定 0.162.1 schema 已声明该方法。0.166.0 源码定义向历史追加内容且不启动 turn。method-not-found 映射为 `unsupported`。 | `Sent=true`、`NativeAccepted=true`；不填 `NativeRecorded`。idle 时留待后续模型请求；running 时由原生 pending input 机制决定消费时机，不保证某个 tool call 或模型步骤之前可见。 |
| Claude | user envelope 的 `shouldQuery=false`，不附加 query priority。依据官方 TypeScript 的该字段合同，要求原生 live init 确认符合 SDK 最低 CLI 版本要求；缺少版本、旧版本和预发布版均返回 `unsupported`，不另设功能级版本白名单。仅以 callback 确认身份且尚无 live init 的恢复 Session 也不启用。 | 成功只填 `Sent=true`；官方类型描述为 transcript append，并入后续会 query 的 user message。写入成功不证明 CLI 接受、记录或消费，也不保证运行中当前 turn 消费。 |

原生来源、具体测试命令与录制证据分别维护在对应 SDK 的来源说明和测试入口；
来源合同、合成协议测试、真实录制仿真与 Go SDK 真实 E2E 是独立证据。

输入按 [ContentBlock 合同](../../../agent/docs/session.md#输入与内容块)校验。提交回执返回后，调用方从同一 [Session 事件流](events.md)继续观察工作与交互。

## 交互与回答权限

[交互请求、回答和校验源码](../../../agent/interaction.go) · [交互请求 JSON 编码](../../../agent/interaction_json.go)

- `permission` 必须提供至少一个原生选项。`ToolCallID` 是可选的工具调用关联字段。
  Codex 将带 MCP 工具审批标记的 elicitation 映射为 `permission`，此时 `ToolCallID` 为空。
  回答使用 `InteractionRef`，并从原始请求实际提供的 `optionId` 中选择。
  [Codex MCP elicitation 映射](../../../agent/codex/mcp_elicitation.go)
- `form` 提供 `Message` 和 `RequestedSchema`。adapter 只校验自己确能表达的 schema 子集。
  多选问题可接受字符串或字符串数组；
  adapter 将字符串数组以 `", "` 连接成字符串后再写回原生。原生数组答案仍拒绝，
  不能把统一层的兼容编码当成原生数组支持。
- `url` 提供外部流程入口。Claude 接受后等待同一 Session、MCP 服务和
  elicitation ID 的 `elicitation_complete` 通知，并用 `completed` 结算一次。
  等待期间关闭 Session 时以 `expired` 结算。Codex 在 `serverRequest/resolved`
  确认答复时以 `answered` 结算接受的请求。

`MatchAnswer` 和 `ValidateAnswer` 只作本地校验。Adapter 在取得回答权限前继续核对
原生选项及表单 schema。校验失败保留原回答权限和具体错误原因。
[回答校验源码](../../../agent/interaction.go)

原生 `IncomingRequest`、`AnswerHandle` 和 permission handle 只存在于 adapter
私有 registry。统一事件只交付 `InteractionRef`。该引用绑定 Session、adapter
实例、当前运行和具体工作；回答前必须再次检查原句柄仍有效。跨 Session、旧运行、
过期请求、已回答请求和伪造引用全部拒绝。

并发回答在单个交互内串行接纳，至多一个回答进入原生提交。事件可以先于 answer
回执到达。发送结果未知时保持已消耗的回答权限，避免重复提交。

共享 `interactionledger` 每 Session 一份，只分配不透明 `InteractionRef`、单调
注册顺序并保存 pending、answering、sent、settled 等统一权威阶段。它负责一次
claim、answer 完成等待、确定 `NotSent` 后的回滚，以及 terminal result、sent
outcome 与 fallback 的结算顺序。等待不得持有 adapter 锁。slot 不保存原生
request、raw frame、request ID、handle、reply callback 或 ref→adapter 查询；
adapter 的私有 registry 仍是唯一能从引用取得原生句柄并构造回复的位置。因此
共享 slot 只协调回答准入，不转移原生回答权限，也不形成第二套句柄 registry。

## 错误模型

`CodeOf` 使用稳定的分类值。分类取自原生证据和 SDK 状态。[错误类型和分类](../../../agent/errors.go)

已知不支持或参数非法必须在原生写入前返回确定错误。`outcome_unknown` 表示可能
已经产生原生副作用，不是确定失败；自动重试会破坏回答、输入或资源释放语义。
`Cause` 保留原生错误，但 `Message` 必须脱敏，不包含凭据或 MASS 恢复材料。

## 能力接口

归档通过可选的 `Archiver` 接口提供。[归档接口](../../../agent/capabilities.go)

不支持的能力不实现接口，或返回 `unsupported`。不得用静默 no-op、空成功或伪造
默认值掩盖差异。归档、模型、思考和子 Agent 查询的 provider 专属语义不进入
基础接口；高级调用方可以使用 adapter 具体类型及其原生入口，但不能绕过基础
Session 的权限和关闭规则。

`ConfigController` 是唯一统一的运行时配置能力；基础 Session 不要求实现。
统一层不提供仅模型 controller 或仅模型 setter。原生 `codex`、`claude` 包中的
`SetModel`、`SetThinking`、`SetEffort` 及其原生 `ConfigurationReceipt` 保持
各自合同。

需要子 Agent 查询、关系证据或分页覆盖时，使用对应的原生 SDK。

### 历史查询不进入统一能力面

统一层不定义 `NativeHistory`、`HistoryReader`、`HistoryEvent`、
`HistoryQuery` 或任何等价的跨 provider 历史抽象。原生历史查询继续由
`client/codex`、`client/claude` 和 `client/pi` 的公开 API 拥有，调用方必须理解各自的 metadata、
分页、覆盖、错误和身份语义。

不统一的理由是：

- Codex 暴露 thread/turn/item 原生分页，Claude 暴露 transcript message、
  parent 链、项目 scope 和 coverage，Pi 按保存文件顺序读取记录并保留分支关系。[Pi 历史查询](../../../client/pi/README.md#read-saved-sessions)
- 历史查询返回保存内容，不是 live 通知。把它映射成统一 `Event` 会诱导调用方
  把历史当成当前执行、当前状态或回答权限。
- MASS 需要 replay 来源、加载状态、提交顺序、取消和失败释放；这些是 MASS
  `LoadSession` 的业务语义，不属于通用 Agent 会话。

Codex 的 `NativeClient()` 暴露 Core 自有的同一条已初始化连接。它只在 `Start`
成功后、`Stop` 前可用。调用方借用此连接进行只读查询，关闭与替换由 Core 负责。
调用方可以将其绑定到只查询接口。[Codex Core 源码](../../../agent/codex/core.go)

Claude 没有对应 client，MASS 直接调用 package-level
`claude.ListSessions`、`GetSessionInfo`、`GetSessionMessages` 和子历史查询，
显式传入 RuntimeConfig 与绝对 cwd 产生的 scope。

`NativeClient()` 的规则：

- 只允许 `ServerInfo`、`ListThreads`、`ReadThread`、`ListThreadTurns` 和
  `ListThreadItems` 这些只读方法。不得调用 `Call` 绕过限制，也不得调用
  `ResumeThread`、`StartThread`、`StartTurn`、`InterruptTurn` 或其他会建立、
  附着、控制 Session 的方法。
- 查询不能创建 `agent.Session`、增加 `Session.Events()` 消费者、发布实时
  事件或授予回答权限。
- MASS 不得另建第二个 `codex.Client` 来读取历史；必须复用 Core 的生命周期
  和数据域。
- 未启动或已停止时返回错误，不得按需创建第二条连接。
- MASS 只在 adapter-specific Runtime 内使用它，不把原生 client、原生查询值或
  查询错误类型暴露到 MASS Service、HTTP 或 SSE。
- 返回值和错误的持有、取消、raw 数据及覆盖边界仍由原生查询合同定义。

## MASS 与 SDK 的职责边界

SDK adapter 将原生观察转换成单 Session 实时事件，持有原生交互句柄并核对回答权限。MASS 为每个打开的 Session 绑定运行来源，取得一次事件流，将多个 Session 的事件汇聚到 Driver。MASS 在自己的信封中保留 SDK 的事件身份、时间和 payload，并决定哪些事件持久化。调用方可在 SDK 层单独读取原生历史。将记录导入应用、标识 replay 来源并确认提交进度由 MASS 负责。[MASS 事件合同](https://github.com/zoumo/mass/blob/main/harness/modules/runtime/events.md) · [MASS 历史导入](https://github.com/zoumo/mass/blob/main/harness/modules/service/load.md)

## 验收入口

Core 启停、Session 终止、并发输入、交互结算和配置的可观察结果见[统一 Agent 验收](../../../agent/docs/session.md#验收)。各测试层的证据要求见[共同验收](../../../docs/sdk/validation-cases.md)。
