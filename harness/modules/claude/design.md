---
type: Module Design
title: Claude 统一适配器
description: 定义 Claude adapter 与原生 Session 之间的身份、实时观察和回答权限边界。
status: stable
sources:
  - id: agent
    resource: /modules/agent/design.md
    title: 统一 Agent 的 Core 与 Session
generated: { by: "codex/gpt-6", at: "2026-12-30T04:36:56Z" }
---

# Claude 统一适配器

Claude adapter 将一个原生 Claude Session 暴露为一个 `agent.Session`。Core 管理 Session 的创建准入，每个 Session 独占 CLI 进程、实时观察流和仍可回答的原生请求。[Core 与 Session 设计](../agent/design.md) · [Claude 原生协议与兼容性](native-protocol.md)

| 操作 | adapter 对调用方的保证 |
| --- | --- |
| 创建或恢复 | 新建时从原生 claim 响应取得 Session ID。恢复时先确认保存材料，再用只读状态查询核对原生 ID 和工作目录，返回前复核 transcript 身份。[身份确认](#身份确认) |
| 观察 | 消息与思考按可识别的原生 content block 交付；一次 response 可以产生多条完整事件。每个工具结果与原调用关联。[实时条目身份](item-identity.md) · [工具身份映射](../agent/events.md#provider-映射) |
| 回答或关闭 | adapter 将原请求绑定到不透明的交互引用。URL 交互在同一 Session 和 MCP 服务的原生完成通知到达后结算；等待期间关闭 Session 会使请求过期。[交互与回答权限](../agent/design.md#交互与回答权限) |

普通 `Resume` 只交付当前附着的新观察。调用方可通过 `ResumeWithReplay` 消费同一附着的历史，通过 `ResumeWithCoverage` 按原生边界补读，也可在原生层独立查询 transcript。[统一历史读取合同](../agent/design.md) · [原生主链选择](../client/history-query.md)

## 用户回显与原问

`Config.ReplayUserMessages` 透传给原生 `Options.ReplayUserMessages`。默认保持原启动参数，显式开启仅向交互进程传 `--replay-user-messages`，不传给版本探针。原生 `Session.CLIVersion()` 返回启动前确认的版本，未探测的调用方自有流返回空串。版本、双向 stream-json、实际开关及操作语义须相互印证。[^agent]

- 对已核实的 Claude Code 2.1.341 默认启动，普通输入无常规回显，可在 `system/init` 之前决定是否[补录](../agent/design.md#结构化用户输入与补录)。`AttemptID` 作为提交 UUID，正常写出只能给出 `written`。出现本次附着的回显反例后停止后续补录。独立的原生用户观察仍可到达。
- 已核实回显模式时优先使用原生副本。按根会话、来源、用途、UUID、父调用和合成标记核对 replay，排除命令、工具结果、子线程（含仅带 `agent_id` 的子来源）、合成输入和中断占位；任一条被排除的记录不生成统一 `user.message`，多条文本块中任一块命中排除条件即整条排除。开启原生事件时仍按原文交付规则处理原帧。未知版本、覆盖参数、冲突或未证实启用的模式均不能据以补录。仅有 UUID 不足以认定作者或结算工作。

## 单条注入的就绪依据

`InjectReadiness` 只采用本次主会话的实时 `system/init` 判断版本支持。回放、子 Agent、旧连接、回显配置及原文开关不能放行注入。缺失或矛盾的版本依据保留 `unknown`。独立到达 init 的启动模式在等待中报告 `not_ready`，普通恢复与按锚点恢复使用同一判据。默认 `--await-claim` 仅凭首问早于 init 的帧序无法确认因果，报告 `unknown`。只有证实当前模式必须首问才能初始化时才置 `RequiresFirstInputForInit`。不得发探测问题。[^agent]

本端仅提供单条 `Inject`。支持时发送 `shouldQuery=false`，后续普通问题单独使用 `priority="next"`、`shouldQuery=true`。空的零轮结果或迟到的 idle 不足以结算后续问题。`MeasureInject` 按同一编码器量算 JSON 帧，负载与信封字节数相同。原生 `Session.MaxFrameBytes()` 返回连接的出站帧上限，无法取得时返回 0。

## 按记录补读

`ResumeWithCoverage` 沿用[恢复身份核验](#身份确认)，按配置目录、工作目录、Session ID 和路径核实保留的活动主链。两次扫描须核对覆盖范围、文件身份及有序记录内容。按 `RecordUUID` 包含锚点重读，保留此前工具调用与随后结果的关联。记录丢失、范围不完整或扫描变化时报告缺口。历史逐块事件与完整用户记录的关系见[用户观察与规范投影](../agent/events.md#用户观察与规范投影)。

[^agent]: [用户消息、补读与注入合同](../agent/design.md)。

## 实时原生事件

统一 Open 和 Resume 默认从同一个原生 FIFO 交付原文。每条当前连接收到的会话帧按接收顺序交付一次。控制响应、重放标记、相同内容的重复帧和被业务投影消耗的内容块边界也保留。显式属于其他 Session 的帧不进入此流。身份探针的合成结果、关系诊断和从 transcript 加载的历史使用各自的交付路径。

符合条件的内容按[统一原生事件合同](../agent/events.md)组成批次。缺少坐标等转换缺口通过 `unsupported` 交付原文，原有 `session.error` 保留。工具结果、子代理关联、用量和终止规则沿用原有业务投影。将 `DisableNativeEvents` 设为 true 会关闭原文交付，控制和业务逻辑仍照常运行。未映射帧仍按其类型记录诊断，诊断省略帧正文。

原生时间转为 UTC 后超出 RFC3339 年份范围时，使用仍可编码的原始偏移保留同一时刻。原文保留帧中的时间字段。

`compact_boundary` 的 `unsupported` 与本次触发的上下文用量失效更新同批交付，`unsupported` 在前。启用上下文采样时，读取方先领取仍在等待的 `set_model` 成功响应，则调用返回成功，并生成一条同源的 `unknown` 用量更新。原文开启时附在该更新上，开关关闭时仍交付用量更新。调用方因取消先退出等待时，迟到回复只按普通控制回复投影。拒绝不会触发失效。关闭上下文采样时，成功回复只按普通控制回复投影。

`get_context_usage` 的当前成功响应含合法 `totalTokens` 时交付一条同源用量更新，显式 null 表示 `unknown`。无法得到合法读数的当前成功响应产生映射缺口，原文开启时交付 `unsupported`。过期或已失去关联的响应只在原文开启时交付 `consumed`。

已归属本次附着的业务记录、原文和映射缺口使用同一无界 FIFO；恢复身份标记不改变这些事件的积压策略。Open 的 `claim_session` 在核实原生 Session ID 和 CWD 前另用 8 MiB 原始帧暂存，只收尚不能确认归属的输入。核验失败不交付暂存帧；核验通过后按序移交并清零预算，之后的慢消费（含显式回放）不占用它。未归属诊断和业务状态的独立限制不变。[ADR 0015](../../adr/0015-unbounded-live-event-fifo.md)

## 后台工作

Claude 的前台状态来自 `session_state_changed`。Idle 清除前台中断目标，保留原生仍列出的后台工作和前台输入能力。自动续跑使用后续原生 Running。Bash 工具结果只结算启动调用，后台任务的完成由原生任务事件或列表确认。

适配器以当前附着的 `background_tasks_changed.tasks` 数组为完整列表，也接受 `task_started` 或 `task_updated` 的明确后台标记。缺失或 null 的列表不清除工作。`task_id`、`run_id` 和 `tool_use_id` 关联任务、执行实例和工具。列表可以早于开始通知。已知旧实例的通知不结算当前实例，后台标记变化不改变子 Agent 的成员关系。未明确后台化的 Agent 不进入列表。

| Claude 原生任务 | SDK 工作 | 引用 |
| --- | --- | --- |
| `local_bash`，含 Bash 与 Monitor | `terminal` | 原生 task ID，非 OS PID |
| `local_agent` | `subagent` | 子 Agent task ID，非父会话 UUID |
| `local_workflow` | `tool_call` | 原生 `tool_use_id`，取得关联后才报告 |

Claude CLI 2.1.341 的已识别 Bash 和 Agent 工具调用可携带取消对象。该对象绑定当前附着、原生 task 和 run，写出前复核权限。Monitor、Workflow 和缺少身份或适用版本证据的任务省略取消对象。原生终态、明确撤销后台标记或完整列表移除该项时，工作移出快照。`Interrupt` 继续使用其前台合同。见[原生定向停止](native-protocol.md#后台任务与定向停止)。

## Session 进程证据

Claude 的[启动声明](../agent/design.md#启动声明)同时用于版本检查和交互进程，启动前缀参数位于 `--version` 或协议参数之前。

Claude 在本地 Session 上提供 [本地子进程生命周期](../agent/design.md#本地子进程生命周期)。每个 Session 只记录自己的显式 `Close`，Core 不提供共享进程句柄。故障清理不登记显式关闭意图。通过 `OpenStreams` 建立的 Session 不提供本地进程证据。

原生 `WaitExit` 由唯一的 `cmd.Wait` 发布。原生 `WaitRelease` 成功前须完成进程和 I/O 清理，以及原生 FIFO 排空。末次清理信号遇到目标已不存在并非错误。其他信号错误保留为释放失败。`Close` 本身不等待读取 FIFO。`Abort` 放弃尚未交付的已接纳记录时，释放结果报告错误。

适配器的唯一原生观察者将记录交给原有统一事件路径。适配器在观察结算、关闭事件交付及 Core 会话登记释放后报告 `WaitRelease`。投影失败保留为释放错误。回放中断和实时事件交付失败按[本地子进程生命周期](../agent/design.md#本地子进程生命周期)分别结算。`WaitExit` 报告的退出结果不当作释放失败。Session 终止路径保留原有语义。

## 会话级 DynamicTools

每次打开或恢复使用本次的 Go 工具集合。集合非空时，适配器启动一个名为 `sdk_dynamic` 的 `type:sdk` server，并在启动前安装原生回调。显式外部 MCP 列表使用同名项时，适配器在启动前返回 `invalid_argument`。权限模式和审批仍由原生端处理。[统一注册规则](../agent/session-options.md#会话级-dynamictools) · [Claude 自定义工具](https://code.claude.com/docs/en/agent-sdk/custom-tools)

适配器随原生 `initialize` 提交工具清单和 `mcpServers` 声明，也应答实时 `initialize`、`notifications/initialized` 和 `tools/list`。claim 路径同时提交 `sdk_mcp_servers` 名称。原生端可以在原生 `initialize` 已返回后才发出实时 `tools/list`。工具清单已提交表示原生端可发现工具，实际发现须核对原生交互。[原生 SDK MCP](native-protocol.md#sdk-mcp-控制请求) · [MCP 初始化传输](../client/session.md#interface-claude-external-mcp)

适配器持有本进程上 `sdk_dynamic` 的原始回答句柄，通过 `ReplyMCP` 返回内层 JSON-RPC 响应。未知工具返回 JSON-RPC `-32602`。handler 的成功和业务失败都返回一个 `text` content block，业务失败设置 `isError: true`。重复的原生控制请求 ID 按原生协议错误处理，handler 最多执行一次。

## 身份确认

新建 Session 在首次业务输入前通过原生 claim 确认工作目录并取得 ID。新建和恢复均用本次 CLI 路径与有效进程环境检查版本，要求稳定版 2.1.341 或更高，即使未配置外部 MCP。保存的 2.1.293 会话数据仍可由合格 CLI 恢复；2.1.293 仅用于历史关系、用量和回放，不是可启动的 CLI 版本。统一恢复须提供目标 Session ID 和绝对工作目录。启动、恢复预检、回放和子会话发现都以本次有效进程环境为准。非空 `CLAUDE_CONFIG_DIR` 选择原生配置目录，相对路径以 Session 工作目录为基准。变量未设置或为空时，使用有效 `HOME` 下的 `.claude`。完整环境不再查询宿主环境，也不回退到其他目录。[独立历史查询](../client/history-query.md)仍使用调用方显式指定的绝对范围。

1. **启动前预检。** 在选中的配置目录和工作目录查询保存的 metadata。须有完整 coverage、目标 ID、同一工作目录和配置树内的普通 transcript 文件。保存其绝对路径和平台文件身份。此时只确认保存材料。保留调用方的 hooks，不注册或应答私有恢复 hook。
2. **核对实时身份。** initialize 后在同一连接使用只读 `get_status`。只有原请求的有效响应才能确认 ID 和 cwd，结果按原生 Receive FIFO 顺序交付。已有 non-replay live init 须与目标一致，匹配的 init 可以重复出现，每次刷新观察元数据，保留原有交付、关系和回答权限。回放或身份矛盾的 init 在返回前导致拒绝，在返回后终止附着，由 `Session.Wait` 报告原因。[只读探针与投影规则](../client/session.md#claude-status-identity-probe)
3. **返回前复核。** 在同一配置范围重新查询 metadata，核对完整 coverage、目标 ID、目录、transcript 绝对路径和平台文件身份。允许正常追加和时间戳变化。复核失败关闭本次进程；清理失败保留为附加原因，主错误类别保持稳定。恢复失败不创建替代 Session、不重试或重发输入。旧附着的回答权不随恢复转移。

已选定范围的 metadata 预检失败返回 `agent.Error`，其错误链中的 `ResumePreflightError.Source` 给出本次实际选中的 `id`、`cwd` 和 `configDir`，以及已知的候选 `path`。仅当配置根和工作目录有效，且初始查找确认 `projects`、对应项目或目标 transcript 缺失时，`agent.Error.Reason` 才为 `resume_preflight_missing`。配置根缺失、工作目录无效、权限错误、不支持的文件布局、读取中观察到的变更及身份错误都不证明材料缺失。调用方读取该原因和来源，不另行查找目录。

## 恢复身份验收

各场景分别核对公开结果和原生交互。合成 metadata 和受控对端能验证 SDK 的拒绝时机、帧关联与资源释放；真实 CLI 兼容性需有独立执行证据。请求失败、超时或断线归为 `unavailable`，已取得的 status、init 或复核材料含无效或矛盾身份时归为 `native_rejected`。

| 场景 | 公开操作与独立预期 |
|---|---|
| 预检拒绝 | missing、partial、ambiguous、cwd 不符和非普通 transcript 分别在启动前返回 `failed_precondition`；fake peer 未收到原生 Session 启动或 RPC。 |
| 匹配 status | 关联的 `get_status` 响应含唯一精确 ID 和同目录 cwd；无需 init/callback/user frame，metadata 复核后返回同一 Session。 |
| 仅 init 或 lifecycle | status 没有有效响应时，单独 init、callback 或 hook lifecycle 都不能完成身份；超时以 `unavailable` 关闭。 |
| 错误 status | ID/cwd 错误、缺失或重复身份行、重复 JSON 成员、相对 cwd 均以 `native_rejected` 拒绝；无关 request_id 不能完成探针。 |
| init 交错 | 早到、迟到及重复 init 均核对 ID/cwd；匹配的重复 init 刷新能力元数据，回放或身份矛盾失败。status 先确认后，迟到的匹配 init 同样可刷新。 |
| 私有数据 | 账户与配置等 status 行仅随原始控制响应出现在 `Event.Native`。身份投影、业务事件元数据、错误和日志均省略这些行。 |
| 恢复后漂移 | 身份确认后 transcript 被替换、Path 或文件身份变化、coverage 不完整或 cwd 变化时，以 `native_rejected` 关闭进程且不返回 Session。 |
| 版本门禁 | 版本查询无法执行时返回 `unavailable`，结果不是稳定 CLI >= 2.1.341 时返回 `unsupported`；新建和恢复均在启动 Session 进程前失败。历史 2.1.293 会话数据由合格 CLI 恢复，不降低启动门槛。 |
| 调用方 Hooks | 原样保留调用方 hooks JSON，不追加 SDK 私有 matcher；原生可选 SessionStartProbe 的独立合同不变。 |

## 恢复并读取保留的主链

`ResumeWithReplay` 使用普通恢复的身份确认和进程清理流程，并在启动前对同一原生范围执行一次有界的 `GetSessionMessages` 查询。返回的 `ReplaySource().Native` 提供 `id`、`cwd`、`configDir` 和 transcript 的绝对 `path`。

- **范围与结束条件。** 范围为 `all_retained_main_history`。沿原生选出的主链与工具关联正序交付。压缩边界的 `parentUuid` 为空时，首条可见记录可以是带 `isCompactSummary` 的 user 消息。保留摘要文本和原始标记。读取上限为 10,000 条可见消息，并沿用原生文件大小、行数和记录数限制。空链交付完成事件。
- **身份与内容。** 每个可见 block 保留记录 UUID、父 UUID、完整 JSONL 记录和可用的原生时间。文本与思考优先采用可证明的 response ID 与 block index。envelope 的 `apiBlockIndex` 是本条记录的起始坐标，block 自带坐标时须一致。缺少坐标或 response ID 的历史使用记录 UUID 与 block 序号。空文本、签名和隐藏思考不产生可见文本。已中止的 assistant 记录、无效坐标和无法转换的内容导致读取失败。
- **工具关联。** 工具使用 `tool_use.id`，结果须引用保留主链上唯一且尚未结算的调用。调用状态记为 `unknown`，仅在存在结果时交付完成或失败。结果按 `is_error`、`truncated` 及 block 的 `content` 报告状态和保留范围。区分输出缺失、显式 null、空字符串及空数组。其他原生字段保存在记录原文中。
- **验证与交付。** 开始交付时，查询完整的有界主链并复核恢复前的有序原始记录。交付使用这次查询返回的记录，每 100 条检查源文件身份、大小和修改时间。全部交付后再次查询，核对扫描范围和每条保留记录的原始字节。成功结果的 `verification` 为 `ordered_raw_uuid_revalidation`。完成事件的 `meta.queries` 统计恢复前、交付前和交付后的全量查询，`meta.coverage` 报告最后一次查询的字节数、行数和记录数。内容事件的 `meta.query` 报告交付前的查询证据。独立读取只能发现观察到的变化，`atomic` 为 false。出现漂移或取消时，调用方保有 Session 以及已消费的前缀。
