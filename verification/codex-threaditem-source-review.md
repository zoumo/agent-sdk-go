# Codex ThreadItem 共享解析复核

产品复核点 `f2a6b12708816510b4e79afd9dc7abb9afabbbf6`，从 `ee14d24285afbac0a07772a13baadfcc8d7ca2ca` 核对 #248 的三入口迁移及 MCP 输出修正。按清单重新枚举基点，八个场景的文件集合和 SHA-256 均匹配。独立验收在 `e25fa43e` 使用旧清单运行 `TestFormalResults`，以下五项在源码复核处停止，并非模型反例。

| 场景 | 源码与判据 |
| --- | --- |
| EventStream | 实时 [item 通知](../agent/codex/events.go)、[断连补偿](../agent/codex/checkpoint.go)和[历史枚举](../agent/codex/history_pages.go)共享 item 身份和字段。历史游标仍比较完整原生边界；[历史投影](../agent/codex/history_items.go)仍在原位置提交记录或返回首错，实时整批仍在投影后暂存，按完整信封编码计费。新增历史投影、[类型化解析](../agent/codex/thread_items.go)和[工具映射](../agent/codex/tools.go)的显式覆盖。保持 `OrderedPrefix`、`FirstError`、`Capacity` 及 `Handoff`、`NativeHandoff`、`Failure`、`Capacity` 重放；这些重放不证明解析正确。 |
| Input | [通知路由](../agent/codex/events.go)仍以 turn 开始、完成和根线程状态作为前台证据。item 投影不会调用 `beginSubmit`、`beginInject` 或结算输入；补偿读取也不产生输入帧。`Admit`、`Dispatch`、`Settle` 的锁和回执边界不变。[输入重放](../agent/codex/formal_input_test.go)继续检查竞争、未知回执和迟到前台证据。 |
| InteractionLedger | 共享解析只产出消息或工具业务载荷，不产出待答引用。原生请求仍经 [convertRequest / registerInteraction](../agent/codex/interactions.go) 登记，观察发布后才接纳；`serverRequest/resolved` 路由和 Slot 领取、原生派发、关闭及结算不变。[回答重放](../agent/codex/formal_interactionledger_test.go)继续核对领取、原生实收和迟到的确定未发。 |
| Interrupt | item 完成只产出工具结果或内容，不退休工作或写入 Attempt。携带中的历史命令仍需匹配 thread、turn、item 和已观察命令，终态集合仍为 completed、failed、declined；不是中断目标证据。[中断重放](../agent/codex/formal_interrupt_test.go)继续检查代次隔离、未发重试及等待者取消。 |
| SessionRecovery | [重新附着](../agent/codex/session_recovery.go)仍在原边界核对 thread、执行补偿并交接附着。补偿现在通过共享解析取 item 身份及工具状态，仍在原取消检查下执行并过滤未完成项；新增解析及直接工具映射的显式覆盖。历史复核与 `EnableReplay` 顺序、恢复期间输入门禁、租约清理、旧代观察隔离不变。[重放选择](sessionrecovery/manifest.toml)继续检查身份冲突、最后一次元数据失败、重连和旧通知隔离。 |

Input、InteractionLedger、Interrupt 已枚举 `agent/codex` 直属生产文件，故在摘要表新增 `thread_items.go`，无需新增目录或重复文件选择。测试文件不属于生产源码清单。CoreLease、Background、OpenCode 的文件集合与摘要不变。模型、Lean 证明、重放选择、变异和校验器均未更改。

Codex schema 的 `mcpToolCall.result` 和 `error` 各自可省略或为 null，没有互斥限制。共享映射选择非 null 的 `error` 作为输出，优先保留诊断；否则原样保留 `result` 的缺失、null 或值。历史信封仍保留两个字段及完整性标记。该合成样本不证明真实 CLI 会发送双字段。

## 三入口投影一致性返工

产品复核点 `d9e49b88a998e2bc566d172c8cba69a5d7db705b`，返工基点 `75e951898370ca0ec01ec1eb7932de8777ad2fb7`。保留旧清单运行 `TestFormalResults`，下述五个场景均在现有条目的摘要检查处报告 `review required`，无增删文件或模型反例。

按[历史复用、补偿和工具状态契约](../harness/modules/agent/events.md)，三入口使用同一完整 payload 规则，状态取原生阶段，不以输出内容推断业务成功。显式历史的两处可见变化：

1. Reasoning 不再优先正文。[共享解析](../agent/codex/thread_items.go)沿用实时和补偿规则：非空 `summary` 数组优先（包括 `[""]`），否则选 `content`，`reasoningRepresentation` 也取所选来源。双空时实时与补偿仍省略完整消息，历史仍发空白占位，来源按回落规则记为 `content`。原生信封保留两字段；两种增量仍独立按序发送。
2. MCP 历史调用及结果不再因存在 `error` 被改写成 `failed`。例如原生 `completed` 仍显示 `completed`，错误对象仍是输出；原生 `failed` 保持失败。错误优先、null 回退、历史完整性及运行中补偿只发调用均不变。

| 场景 | 本次源码复核 |
| --- | --- |
| EventStream | [实时完成](../agent/codex/events.go)与[历史投影](../agent/codex/history_items.go)消费同一套思考正文；历史 MCP 状态来自[工具映射](../agent/codex/tools.go)。变更发生在构造批次和记录时，不改变首错、接纳次序、回放完成标记或容量算法。容量仍按投影后的完整信封计费。 |
| Input | 实时改动限于完成思考的载荷，MCP 状态仍不作为 Turn 或前台输入证据。未触及原生 turn/status 通知、`beginSubmit`、`beginInject` 或回执锁边界。 |
| InteractionLedger | 更新只产出 `AgentThinking` 和工具业务载荷，不含回答引用。批次接纳、请求登记、`serverRequest/resolved`、派发和结算不变，历史内容不取得回答权。 |
| Interrupt | MCP 输出有诊断不构成原生中断或工作终态证据；未触及 Attempt、原生派发或工作代次。旧命令的匹配和完成条件不变。 |
| SessionRecovery | 已覆盖的共享解析与工具映射只改变思考字段的归属，保留 MCP 的原生状态。[补偿](../agent/codex/checkpoint.go)仍按完成时间和运行状态过滤，并按同一坐标和完整 payload 核对修订。实时与历史消费端的调整不介入线程核对、`EnableReplay`、控制门禁、租约释放或代次隔离，无需扩大本清单。 |

仅更新五份现有清单的产品复核点及对应文件摘要；范围、模型、Lean 证明、重放与故障判据均不变。选择优先级本身由[三入口回归](../agent/codex/thread_items_test.go)和[公开历史回放](../agent/codex/history_test.go)检查，不由模型证明。

## 工具空名回退

产品复核点 `12536644e3e13fbf9cc0f2e6a82a3c18551f79aa`，PR #251 评审基点 `ba1ef293022bfaf81edf27eeb039ea0e4a7adbd5`。保留旧清单运行 `TestFormalResults`，五场景因下述文件的摘要变化报告 `review required`；无源码覆盖范围变化。

[工具身份契约](../harness/modules/agent/events.md#事件与-payload)要求非空工具名称，末级回退到原生类型。空 MCP tool 和无 namespace 的空动态 tool 可以被原生解码；旧实时和补偿信封拒绝空名，历史却已回退。现在由[共享解析](../agent/codex/thread_items.go)在现有显式名称、枚举映射或 namespace 拼接为空时回退原生类型，历史删除专有回退。正常名称和拼接顺序、历史原文、工具状态和输出不变。同样可为空的 functionCallOutput、collabAgentToolCall 复用此规则，不扩大历史支持范围。

| 场景 | 本次源码复核 |
| --- | --- |
| EventStream | 修正信封构造前的工具载荷。可解码的空名通知现在交付业务事件，不再触发转换失败；既有批次接纳、原始信封计费、回放顺序与首错处理不变。 |
| Input | 工具名不参与前台 Turn、提交与注入准入、派发或回执结算。 |
| InteractionLedger | 回退发生于业务调用/结果，不登记请求或创建回答引用，批次接纳及回答权不变。 |
| Interrupt | 回退不改变 kind、原生工作坐标、命令匹配、代次或 Attempt 状态。 |
| SessionRecovery | 已覆盖的共享解析让空名工具可以通过补偿信封校验；补偿仍按原生状态过滤运行中结果、按已有坐标核对。线程核对、控制门禁、代次和租约边界不变。 |

EventStream、Input、InteractionLedger、Interrupt 更新 `thread_items.go` 与 `history_items.go`；SessionRecovery 更新 `thread_items.go`，历史仅删除已经迁入共享解析的回退。模型、Lean 证明、重放选择与故障判据不变。名称、原文、关联、运行中交付语义由[三入口回归](../agent/codex/thread_items_test.go)及[公开回放](../agent/codex/history_test.go)验证。
