# Agent SDK 共享术语

本表定义 Agent SDK 与 Replay 的会话、观察、权限、历史查询、录制及验收用语，用于区分相近概念。中英文名称表示同一术语，`Avoid` 列出在该含义下容易混淆的称呼。

## 术语

### 会话与执行

**Agent Core（Agent 核心，`Core`）**: 统一 Agent 层中管理启停、打开和恢复 Session 的 Agent 级 adapter owner，与描述工具来源的 Tool Provider 不同。
_Avoid_: Provider（指 Agent 级 owner 时）、Tool Provider、根客户端

**Session（会话）**: 跨多次输入和执行持续存在的原生交互上下文。一次执行结果是会话内的事实，不是会话本身。
_Avoid_: 任务、单次执行、Turn（指整个 Session 时）

**Session configuration（会话配置）**: 统一层可在打开、恢复（`SessionConfig`）或运行时（`ConfigChange`，配置 ID 仅限 `model` 和 `effort`）传递的主 Session 模型与推理强度。
_Avoid_: 全部原生 Session 配置、权限设置、跨 provider 思考预算

**Process environment（Core 进程环境）**: 构造 Core 时配置的子进程环境。Codex app-server 与 Claude CLI 以 `Env` 作为完整基底：`nil` 继承当前宿主进程环境，非 `nil`（含显式空切片）整体替换基底；Pi 始终先继承当前宿主进程环境，再依次叠加 `Core.Env` 与 Session `ProcessEnv`，因此 Pi 的 `Core.Env` 是叠加层而非白名单，即使非 `nil` 也不会移除未列出的宿主环境变量（包括宿主凭据）。Claude 与 Pi 的 Session 级覆盖另由 `ProcessEnv` 表达。见[进程环境与 shell 环境](harness/modules/agent/session-options.md#进程环境与-shell-环境)。
_Avoid_: ShellEnv、全部 Session 配置

**Session process environment（Session 进程环境，`ProcessEnv`）**: Claude 与 Pi Session 各自独占进程的 additive、set-only 环境 overlay，在 `Open`/`Resume` 时合成并影响该进程及其子进程（Claude 叠加在 Core 完整基底之上；Pi 叠加在宿主进程环境与 `Core.Env` 之上）。Codex 共享 app-server，不支持 Session 级 `ProcessEnv`。见[打开与恢复配置](harness/modules/agent/design.md#打开与恢复配置)。
_Avoid_: ShellEnv、per-prompt env、Codex app-server 环境

**Session shell environment（Session shell 环境，`ShellEnv`）**: Session 创建或恢复时声明的 additive、set-only 环境覆盖，只影响 provider 启动的 shell / unified-exec 类子进程。Codex 支持；Pi 在 macOS/Linux 且未禁用本地工具时通过会话扩展作用于 bash 工具；Claude 因无 shell-only 入口而明确不支持。见[打开与恢复配置](harness/modules/agent/design.md#打开与恢复配置)。
_Avoid_: `ProcessEnv`、Claude settings `env`、任意子进程环境

**Native Agent behavior（原生 Agent 行为）**: 由 Codex、Claude CLI 或 Pi 自身定义并执行的行为。SDK 映射输入并接收观察结果，但不拥有、模拟或保证原生 span 创建、turn trace 复用、进程环境继承或并发隔离。
_Avoid_: SDK 合同、adapter 保证、跨 provider 一致语义

**Prompt trace context（Prompt 追踪上下文）**: 通过 Go `context` 与单次 `StartOrSteer` 关联的 W3C trace carrier，用作 SDK 本地 span 的 parent，并由宣告 `promptTrace` 的 Session 以 best-effort 方式映射到原生提交。它不是通用 per-prompt env，不进入 `Input` 或持久状态，也不保证原生 turn 拆分或子进程 trace 隔离。详规见[单次输入的 trace](harness/modules/agent/session-options.md#单次输入的-trace)。
_Avoid_: 通用 per-prompt env、整个 turn 的 trace、跨 provider trace 隔离

**SDK trace span（SDK 追踪 span）**: 可选 `Tracer` 为一次 `StartOrSteer` 创建的本地操作 span，仅覆盖输入接纳与原生提交调用，不覆盖 turn 完成、审批等待或 provider 内部执行。
_Avoid_: 执行 span、turn 完成 span、provider 内部 span

**Config acceptance（配置接受回执）**: `ConfigReceipt` 记录的派发与原生接受阶段。成功只表示原生接受了控制请求，不表示配置当前已生效；统一层不缓存或推断当前配置状态。
_Avoid_: 生效值、当前值、完整配置快照

**Main conversation（主会话）**: 本次打开或恢复的原生会话，也是普通输入的默认目标。
_Avoid_: 最近发出事件的 Agent（指输入目标时）

**Submission（输入提交）**: 通过原生操作发送输入的动作及其提交结果。提交结果与输入被接受、执行完成是不同事实。
_Avoid_: 任务完成、执行成功（仅有提交结果时）

**Start or steer（启动或并入输入）**: 统一输入操作：把输入交给原生 Session，由适配器按原生语义开始新工作、并入当前工作或返回未应用；不排队、不等待空闲、不持久化输入，也不自动重试。
_Avoid_: Submit、Steer（指统一输入操作时）、排队提交、等待空闲后发送

**Completion（执行结果）** 指原生会话中一次执行的结果或完成边界。前台是否已空闲、后台工作是否已终止、附着是否仍有效，各自依赖相应的观测证据。
_Avoid_: 全部结束、Session 结束、全局空闲

**Foreground Idle（前台空闲，`StateIdle`）** 表示当前附着的前台处于空闲状态。Session 此时可以仍有已知后台工作，宿主需另行判断是否可回收。见[实时状态快照](harness/adr/0010-session-status-snapshot.md)。
_Avoid_: Completion、全部工作结束、可回收

**Background work（后台工作）** 指原生端明确报告在后台运行或等待，且 SDK 能关联到具体实例的进程、工具工作或子会话。完结一次前台执行本身不会移除该实例。见[原生后台发现](harness/adr/0011-native-background-discovery.md)。
_Avoid_: 任意跨 Turn 工作、全部子任务、所有存活进程

**Child session association（子会话关联）** 由原生证据建立，描述子会话与父级或观察范围的关系。独立后台执行须由原生另行证明，结束后台工作也不会抹除已观察到的关联。见[子 Agent 观察](harness/modules/client/child-observation.md)。
_Avoid_: 后台执行、控制权、创建事实（仅确认关联时）

**Context inject（上下文注入）**: 通过可选 `Injector.Inject` 追加用户上下文且不请求新的模型响应；原生何时消费与接受回执分开表达，不创建平台输入队列。见[仅注入上下文](harness/modules/agent/design.md#context-inject)。
_Avoid_: Prompt、Start or steer、排队输入、system prompt 更新

**Recovery（观察恢复）**: 出现断线或观察缺口后，通过显式原生操作或应用动作继续观察的过程。
_Avoid_: 自动重连、无缝续接、完整事件回放（泛指观察恢复时）

**Archive（归档）**: 原生会话存储生命周期中的隐藏状态；归档保留 transcript 和保存内容，不等于删除，也不是 Resume、Close 或观察订阅操作。
_Avoid_: 删除、清空历史、停止 Session

**Unarchive（恢复归档）**: 把已归档的保存会话恢复为未归档状态的显式原生操作；它不 Resume、不建立附着，也不启动执行。
_Avoid_: 恢复会话、重连、运行历史

**Native observation identity（原生观察身份）**: 原生协议在其自身作用域内标识一次观察上下文的身份。
_Avoid_: 执行身份、跨协议统一周期

**Native execution identity（原生执行身份）**: 原生协议在其自身作用域内标识一次执行的身份。
_Avoid_: 观察身份、跨协议统一 Turn

### 事件与观察证据

**Delivery identity（交付身份）** 指一次统一事件的 `eventId`。同一次交付重试写入沿用原值。

**Item identity（条目身份）** 由 `sessionId`、`type` 和不透明的 `itemId` 共同确定，标识可以整条更新的记录。每个分块独立成条。

**Business correlation（业务关联）** 通过 `messageId` 关联消息或思考，通过 `toolCallId` 关联工具输入、调用、结果及相关审批。原生坐标提供来源证据，当前 `InteractionRef` 才能用于回答。见[事件合同](harness/modules/agent/events.md#事件信封)。

**Connection reception（连接接收）**: 连接取得一条原生记录的事实，此时记录所属的 Session 可能尚未确定。
_Avoid_: Session 接收（仅确认连接取得记录时）

**Session reception（Session 接收）**: 基于当时可用的原生成员证据，将记录接纳为某个 Session 观察内容的事实。
_Avoid_: 连接接收、应用已消费

**Isolated diagnostic material（隔离诊断材料）**: 接收时尚未确认 Session 归属、作为诊断保留的连接记录。
_Avoid_: Session 事件历史、可回答请求

**Session observation membership（观察成员关系）**: 原生证据确认某个 Agent 的事件属于一个 Session 观察范围的关系；成员关系与已知父级或完整父链是不同事实。
_Avoid_: 父子关系、根路径可达（泛指成员关系时）

**Observed association（已观察关联）**: 原生证据已确认的成员关系或其他关联事实；发现关联与确认新建 Agent 是不同事实。
_Avoid_: 创建事实、父子关系（未确认相应事实时）

**Created evidence（创建证据）**: 原生材料中明确支持某个 Agent 被创建这一事实的证据。
_Avoid_: 首次看到、发现已有记录

**Root membership（根路径归属）**: 一个身份通过已确认的父级关系连接到选定观察根的事实；它只描述已知父链，不等同于全部观察成员关系。
_Avoid_: 观察成员关系、回答权限

**Unknown parent（父级未知）**: 某个身份的直接父级或其通向观察根的父级关系尚未得到证实的状态。
_Avoid_: 根的直接子级、不属于 Session（仅缺少父级证据时）

**Gap（观察缺口）**: 因原生证据、身份归属、可用观察能力或资源边界而无法确认完整覆盖的区间或范围。
_Avoid_: 没有活动、任务已停止（仅存在缺口时）

### 工具调用

**Tool identity（工具身份）**: 由工具提供方和 provider 原生工具名共同确定的身份，公开表示为 `(provider, toolName)`；`kind` 不是身份的一部分。详规见[工具身份、Provider 与 Kind](harness/modules/agent/events.md#工具身份provider-与-kind)。
_Avoid_: 工具类别、展示标题

**Tool name（工具名）**: provider 能提供的最具体非空原生工具标识（显式模型工具名或原生 item type fallback），不承诺跨 provider 相同。
_Avoid_: 统一 leaf name、工具动作类别

**Tool provider（工具提供方）**: 工具来源分类，取值为 `agent`、`dynamic`、`mcp` 或 `mcp:<server>`（已知 server 时并入该字段，不另设 payload server 字段）。
_Avoid_: 事件来源、Agent Core、Session owner

**Tool kind（工具类别）**: SDK 按 ACP 词汇附加的跨 Agent 动作分类，仅用于展示、统计和粗粒度路由提示，不表示权限或行为等价。
_Avoid_: 原生工具名、审批类别

**Tool status（工具状态）**: 工具 call 或 result 上由 provider 原生生命周期投影得到的状态，不用于推断工具身份，也不统一跨 provider 成功语义。
_Avoid_: 工具类别、Session 状态、执行结果

**Tool chunk（工具调用分块）**: 与工具调用 ID 关联的部分原生输入分块（`{toolCallId, content}`），不单独承载完整工具身份，且可能早于完整 call 出现。
_Avoid_: 完整工具调用、工具结果

### 子 Agent 输出

**Agent output settings（Agent 输出设置）**: 决定原生运行时输出哪些子 Agent 内容的设置。
_Avoid_: SDK 交付策略、展示过滤

**Child detail events（子详细事件）**: 可归属于子 Agent 的文本、思考和工具进度内容；父工具结果、关系事实、终态通知和实际审批请求是其他类别的事实。
_Avoid_: 全部子事件、子任务结果

**Internal result return（内部结果回父）**: 原生编排把子任务结果提供给父 Agent 的过程，与应用消费观察事件是不同路径。
_Avoid_: SDK 收到子事件、应用转发子事件

### 交互权限

**Approval controller（审批控制方）**: 拥有某个实时原生请求的原始回答权限的一方。
_Avoid_: 观察方、父 Agent（仅凭关系推定控制方时）

**Observer（观察方）**: 能够查看交互事实、但不因观察而取得请求回答权限的一方。
_Avoid_: 审批控制方、权限持有方

**Original answer handle（原始回答句柄）**: 绑定实际原生审批或问答请求、代表其回答权限与有效状态的操作对象。
_Avoid_: 请求文本、工具调用记录、关系记录

### 保存内容与查询

**Metadata（会话元数据）**: 保存会话的身份、标题、预览、时间和可用状态等描述信息。
_Avoid_: 完整消息、正在运行的证明

**Saved content（保存内容）**: 原生存储保留的会话消息、执行条目或其他内容记录。
_Avoid_: 原始事件日志、实时交互请求

**Raw event log（原始事件日志）**: 记录原始协议交互（通知、增量、审批、hook 等）的日志，与保存的会话内容或 transcript 原文是不同材料。
_Avoid_: 保存内容、完整事件日志（未确认捕获完整性时）

**Query coverage（查询覆盖）**: 一次查询在所声明范围内实际完成的发现、采样或内容读取范围。
_Avoid_: 全部历史、完整存储快照

### MCP 配置

**External MCP server（外部 MCP server）**: 由原生 CLI 启动或通过 URL 连接的 MCP server，与应用在 SDK 内直接回答 `mcp_message` 的 application-hosted MCP server 不同。见[外部 MCP 服务](harness/modules/agent/session-options.md#外部-mcp-服务)。
_Avoid_: SDK MCP server（指外部 server 时）、普通工具

**Runtime MCP defaults（Runtime MCP 默认项）**: 调用方在构造 Core 前从 Runtime 配置解析的外部 MCP 声明；Session 声明可按 name 整体覆盖同名默认项。
_Avoid_: native ambient MCP、用户配置、项目配置

**Native ambient MCP（原生 ambient MCP）**: 原生 CLI 从用户、项目、企业或其他外部设置自行发现的 MCP 配置；Session 或 Runtime 声明不保证整体替换或删除同名项。
_Avoid_: Runtime MCP 默认项、Session MCP

### 故事、验证与采集

**User story（用户故事）**: SDK 使用者的一个真实、完整的使用目标，由一组验证 case 共同验收。
_Avoid_: 单个 case、采集批次

**Validation case（验证 case）**: 归属于一个用户故事、可独立录制和回放的完整使用流程，由同一流程中的多条断言共同验收。
_Avoid_: 单条断言、专项故障测试、一次录制

**Capture attempt（采集尝试）**: 某个 provider 对一个验证 case 的一次实际采集，记录本次采集的版本、批次、plan、原始协议、业务报告和收尾证据。
_Avoid_: case 身份、故事身份

**Simulation / Simulation testing（仿真 / 仿真测试）**: 以真实 Agent 录制为依据，通过 Replay mock 回放交互以验证用户故事的测试方式；消费者报告业务验收，Replay 报告协议回放。人工构造的错误与竞态归组件或组件集成测试。
_Avoid_: 故障注入测试、任意合成协议测试（泛指仿真测试时）

### 回放协议

**Agent type（agent 类型）**: `codex`、`claude` 或 `pi` 等具体原生 Agent（CLI 使用 `--agent`，源能唯一确定时自动推断）。

**Agent binding（agent 绑定）**: 某个 agent type 对 case 的原生参数、执行路径、required/optional 和限制。

**Connection（连接）**: 一次录制中的独立原生协议通道，例如 `main` 或远端流程的 `probe`。

**Strict replay（严格回放）**: 按录制顺序校验客户端和服务端原生帧，要求关联 ID、未知字段、完整消费和 EOF 一致。见[严格回放](harness/modules/replay/mock.md#严格回放)。

**Receipt（回执）**: 一个连接或进程的持久结果，记录协议状态、退出、清理和失败诊断。

### Fixture 与命令

**Fixture（fixture / prepared fixture）**: 由 `prepare` 创建、由调用方管理和删除的隔离环境与持久数据根（`--fixture-dir`），可承载多个 record/mock execution 和 verification；不是原生 Agent session 或配置目录。见[Fixture 生命周期](harness/modules/replay/fixture.md#fixture-生命周期)。
_Avoid_: 原生 session、Agent home 目录

**Native Agent session（原生 session）**: Agent 或 SDK 自己定义和管理的会话（如 wire `session_id`、`SessionStart`、`*.jsonl` 历史文件），不属于工具 fixture。

**Initial source（初始来源）**: `prepare` 选择的 `--case`、`--plan` 或 `--recording`，决定初始材料与录制环境，不限制后续动作。

**prepare**: 唯一提供 source 选择的命令：校验来源、建立隔离环境并复制材料到 fixture，不启动客户端、SDK、driver 或真实 Agent。见[prepare](harness/modules/replay/fixture.md#prepare)。

**Tool source（工具来源）**: `prepare` 记录的判别式工具入口身份：`executable` 表示已安装 CLI，`embedded` 表示可导入 Go 库（记录模块路径与 build info，非 main 测试二进制允许显式 exact pin 的 `EmbeddedIdentity`）。见[内嵌工具身份与持久化合同](harness/modules/replay/mock.md#内嵌工具身份与持久化合同)。
_Avoid_: 把 module path 当作可执行命令

**agent record**: 在 fixture 中显式启动真实 Agent 采集原生交互；成功后封存新 material 并原子替换 current recording，提交前失败保留证据而不替换 current。见[agent record](harness/modules/replay/record.md#agent-record)。

**Official driver（官方驱动）**: 使用本仓库指定的官方 SDK 执行 case 的程序，负责业务操作、断言和 SDK 收尾。

**official record**: 编排官方 driver 通过公开 `agent record` 采集真实 Agent 交互并关联业务事实，不拥有协议 execution。见[official record](harness/modules/replay/verification.md#official-record)。

**official verify**: 驱动官方 driver 调用公开 `agent mock`，核对业务报告与该次 mock execution 的协议、EOF、退出和清理证据并绑定精确 material 哈希，不修改 current。见[official verify](harness/modules/replay/verification.md#official-verify)。

**agent mock**: 在 fixture 中用 current recording 替代真实 Agent 作为严格协议对端；不要求 current 已经 verify。见[agent mock](harness/modules/replay/mock.md#agent-mock)。

**export**: 将 current recording 封闭的 material core 原字节复制到 fixture 外（导出根即 material 根）；不改变 fixture，不导出 execution/receipt，也不产生 verified 结论。见[export](harness/modules/replay/material.md#export)。

**Consumer（消费者）**: 通过公开 Go 库或 installed CLI/mock 进程接口运行自身测试的一方，拥有业务断言与测试编排。

**Consumer capture（消费者录制）**: 外部消费者通过 `prepare --plan` 与 `agent record` 代理真实 Agent 保存的录制，不是官方 case 录制。

**Action execution（action 执行）**: fixture 中使用独立可写 overlay 的一次 record 或 mock 执行，由 `execution.json` 描述。见[多个 action execution](harness/modules/replay/fixture.md#多个-action-execution)。

**Connection status（连接状态）**: 单个 connection 在 execution 中的持久状态（`pending`、`running`、`passed`、`failed`），不代表同一 execution 的其他连接。

**Execution status（执行状态）**: 一次 execution 全部声明连接的汇总状态：`open`（仍有 `pending`/`running`）、`passed`（全部通过）或 `failed`（任一失败）。

**Action result（action 结果）**: record 或 mock 返回的连接与 execution 状态、终态标志、材料身份与证据路径；单连接 `passed` 不等于 `ExecutionComplete`。

**Execution start（执行启动快照）**: `StartMockAgent` 认领连接并写入 running 状态后返回的只读运行时快照（含实际 overlay 路径、有效环境与连接身份），不是 `prepare` 的路由模板。见[启动 handle](harness/modules/replay/mock.md#启动-handle)。

**Full consumption（完整消费）**: 服务端录制帧和已到达请求完成检查与握手 barrier 后、额外客户端字节和 EOF 检查前触发的唯一事件，仅用于允许 SDK 半关闭输入，不能替代 `Wait`。见[进程内流](harness/modules/replay/mock.md#进程内流)。
_Avoid_: EOF、清理完成、execution 成功

**In-process mock（进程内 mock）**: 通过 `StartMockAgent` 与 `StartMockAgentStreams` 在同一进程内运行严格回放，创建正常 execution、receipt 与 report，但不启动独立进程或产生退出码。见[进程内流](harness/modules/replay/mock.md#进程内流)。

**Execution report（执行报告）**: Replay 校验 execution 持久化证据后生成的 typed 报告，覆盖全部声明连接并区分单连接与整次 execution 状态，避免调用方解析内部 JSON。见[ExecutionReport](harness/modules/replay/mock.md#executionreport)。

**Record source（录制来源）**: `prepare` 固化的 plan、协议项目和来源身份；每次 `agent record` 复用同一 record source，不随 current recording 切换而变化。

**Current recording（当前录制）**: fixture 当前选中的唯一 `materialId` 及封存 core 哈希，作为 `verify`、`mock` 与 `export` 的输入；`record` 成功提交时原子替换。

### 材料与发布

**Recording package（录制证据包）**: 以唯一 `materialId` 标识的持久证据包，包含 material 及独立的录制、执行和验证事实；发布的 case 只保留 material。见[数据布局与所有权](harness/modules/replay/material.md#数据布局与所有权)。

**Material（材料 / material core）**: 录制证据包内完整、不可变的回放输入（含派生/原始 plan、manifest、raw、绑定历史与来源闭包），可直接用于 `mock` 或 `export`。

**Consumer material（消费者材料）**: 由 plan source 的 `record` 生成的外部材料，可用于同一 fixture 的 `mock` 或 `export`，不进入官方验证、默认 case 库或内置快照。

**Verification（验证证据）**: 对精确 material 执行 `official verify` 的结果，绑定 material 哈希、case/binding、工具、driver、实际 SDK 身份及本次 mock execution 引用，不可转移到其他材料。

**Admission eligibility（入仓资格）**: 精确官方 case material 同时具备官方业务验证、来源、隔离、材料闭包和哈希证据，可提交默认 case 库的状态。见[信任与入仓](harness/modules/replay/verification.md#信任与入仓)。

**Admission（采用）**: 将具备入仓资格的材料显式归档并写入固定索引和默认材料库的动作；采用成功不代表内容已获公开发布授权。提交边界见[封存、发布与恢复](harness/modules/replay/record.md#封存发布与恢复)。

**Fixed index（固定索引）**: [`replay/data/index.json`](replay/data/index.json)，列出每个 agentType/case 的材料、采用状态、验证结果和缺口。

**Builtin snapshot（内置快照）**: 从固定索引选择 `admitted` 且 `verification=passed` 的材料，压入二进制并由 manifest 哈希绑定。

**Synthetic material（合成材料）**: 人工构造、仅用于协议或错误路径测试的输入，不是录制证据，也不计入用户故事验收。

**Evidence level（证据层）**: 验证结果所依据的执行来源（源录制、实际官方 SDK 回放、当前 Go SDK 仿真、当前真实 Agent 接点），每类证据仅支持其对应执行范围内的结论。
测试层级按被测对象和主要断言划分，见[SDK 与 Replay 的测试分层](harness/principles/testing.md)。
