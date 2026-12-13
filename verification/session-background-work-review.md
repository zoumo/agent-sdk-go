# Session 前后台拆分后的形式化验证复核

产品复核点 `539ee5e01473ececab46d3ab2057f32a587915bd`。首轮产品基点为 `52e8f9a3`。四项场景的旧复核点为 `1384d225`，其摘要与 `f2b2323d` 合入时的相关产品文件相符。旧清单运行 `verify:formal` 和 `TestFormalResults`，均在 eventstream、input、interactionledger、interrupt 的源码检查处阻塞。CoreLease 正常完成 TLC、Lean 审计和 9 条 Go 重放。

| 场景 | 已核实的路径、判据及边界 |
|---|---|
| CoreLease | 从 `a0728c26` 检查 `agent/internal/corelease` 和 Codex Core。生产文件相同，新增重放随 `f2b2323d` 落地。保留复核点。 |
| EventStream | `7dc0214a` 将拒绝未知 JSON 字段改为允许扩展，保留已知冲突字段检查。`582f730c` 将状态的旧 `null` 解码为 `unknown` 并补空数组，新增实时快照可使实际编码字节数增长。历史转换、流锁、队列、首错和实际编码计量逻辑相同。E5/E6 仍按实际编码测恰好满额和跨限。Codex `10340822` 与 `f2eac0bb` 增加流的生产路径，均经过同一暂存及交接边界。模型从已选历史和流收到的批次开始，适配器的历史选择、跨 Turn 去重和新快照兼容性由各自测试核对。 |
| Input | `582f730c` 保留提交与注入的锁内独占、锁外派发和版本结算。旧模型只枚举 Codex 的 `turn/started` 与 Claude 的 running 和有效 Idle。根据 [ADR 0010](../harness/adr/0010-session-status-snapshot.md) 的前台归属规则及两端的状态处理，在原有事件交错上加入两条无效 Idle：Claude 已知 Idle 后在新写入未回执时收到重复 Idle，Codex 尚未取得工作身份且写入未知时收到线程 Idle。两条都不能成为解除写入限制的证据。独立判据仍从通知历史和未知回执判断下一次写入。正例验证随后取得充分证据后可写，I6/I7 分别破坏生产守卫。 |
| InteractionLedger | Claude 从先取走交互、发布关闭、再更新状态，改为在 `applyStateObservation` 一次持锁内取走交互并更新状态，再在锁外结算和发布。等待 URL 回答时仍先释放锁再重查。当前模型的 `Notify` 和 `Close` 分别映射原生定向取消和显式关闭，未把状态广播建成新的 `Notify` 路径。Codex 新批次 helper 继续通过 `TryPublishInteractionBatch` 在原锁边界登记可答引用。两端的 Slot 领取、派发和结算规则相同。 |
| Interrupt | Codex `threadStatusChanged` 的无身份 Idle 仅在通过 `awaitingStart` 检查后才进入 `observeIdle`。已失活旧 Turn 的迟到完成不为新在途或未知写入增加 epoch。Claude 的重复 Idle 守卫在锁内更新前执行，已有 Interrupt Attempt 时仍可按有效 Idle 撤销目标。模型的 `Retire` 代表有效失活，场景从已有可中断目标或审批/恢复交接开始。将新守卫映射到 input 的证据检查及适配器状态测试。Attempt 所有权、准入回调、同代共享、等待取消、恢复保留和关闭的原判据仍适用。 |

`42117824` 定义新状态及后台行为，保留既有中断回执。`7144cf35` 的后台原生任务写入使用独立的 `stop_task` 控制和授权回调，`f2eac0bb` 的后台查询使用独立的 `thread/backgroundTerminals/list`，两端均未新增提交准入、交互领取或前台中断登记写入。这个复核没有为后台取消授权、后台列表时序或跨 Turn 工具结果建立形式化性质。`5f6c2bd7` 对 Pi 和 Antigravity 的变更只有测试。状态相关的产品变更来自 `582f730c`，其中 Pi 显式回放绑定和流释放维持原路径，Antigravity 的 Prompt 结算使用自身适配器的临界区。

复核范围包含上述产品提交和对应集成提交 `79d12016`、`2f3daaea`、`e75d14bd`、`26a76424`、`d9ef0706`、`52e8f9a3`。在 EventStream 清单追加状态 JSON 类型、快照及新生产者的依赖，在 InteractionLedger 清单追加回答值解码路径和快照所用文件。保留原有编排器、审计目标、其余模型边界和故障判据。

## Codex 恢复期间的 Idle

首轮在 `52e8f9a3` 复现 `TestSessionRecoveryWorkHandoff/idle`。恢复响应已确认活动 T3，翻页补偿期间收到的较新 Idle 未通过 `awaitingStart`，恢复结束后仍向 T3 发送 `turn/interrupt`。同轮 `TestSessionRecoveryRunningTransitions` 还以指针比较新版的状态值。两条失败都重复出现三次。

产品修复 `8c384394` 及集成 `539ee5e0` 在 `reattach` 确认活动 Turn 时设置 `confirmedByResume`，取消目标随有效 Idle 清理。重复 Running 的发布抑制仍由独立标记负责。两标记随 Turn 身份变更清除。恢复响应前已入队的 Idle 仍由 `superseded` 丢弃。Interrupt 模型的 `link` 组仍验证同 Turn 恢复后的共享回执，交接中有效 Idle 撤销目标由产品的 `TestSessionRecoveryWorkHandoff` 核对，其中 `early-idle` 验证被更新快照覆盖的 Idle 仍保留 T3。Input 模型从没有恢复快照的同一附着开始，新增的无身份 Idle 反例仍适用。

## Codex 重连后的后台 Terminal 复核

本轮复核点为 `8b4cc822cbb8f31dddf58723e73f4813d3004bea`。从 `539ee5e0` 核对三个受影响文件的完整历史，包含 `0108e598`、`06881763`、`829eb30f` 和 `8b4cc822`。旧清单运行 `verify:formal` 时，CoreLease 通过 TLC、Lean 和 9 条 Go 重放，其余四项均因 `background_terminals.go`、`session.go`、`session_recovery.go` 的源码摘要变化在模型搜索前停止。

`receiveUntilTerminal` 先停止并等候旧轮询结束，再执行恢复交接。新轮询在交接后启动，查询在 `terminalOrder` 锁外，结果只在该锁内且序号仍匹配时替换后台列表。已知 Terminal 只携带观察数据，断线时保留。完整列表、终态通知或明确无列表能力可清除旧条目。交接期命令完成先记入 `settled`，待 `finishHandoff` 解除恢复状态后应用。超时和分页失败保留旧观察。已有 `TestBackgroundTerminalReconnectReconcilesIdleSnapshot` 从公开状态和事件流验证这些分支。

| 场景 | 本轮核实的模型边界 |
|---|---|
| CoreLease | 变更位于 Session 观察循环和交接。资源接管、使用、丢弃和释放路径及清单摘要一致，保留原复核点。 |
| EventStream | 终态移除和权威列表可以多产生一条状态事件。仍在原来序列化的观察路径调用 `pushEvents` 并交给同一批次发布入口，暂存、编码计量、重放交接和封流规则相同。模型从接到的批次开始，后台列表的新鲜度和前台快照选取由适配器测试覆盖。 |
| Input | `publishTerminals` 只读取 `foregroundStateLocked`，更新后台列表并生成同态快照。有效工作证据、在途占用和未知回执的结算路径相同。 |
| InteractionLedger | 后台快照经同一批次入口发布，状态事件不含可答引用。断线过期仍在 Session 锁内取走交互，锁外结算和发布。交互领取、准入与 Slot 生命周期相同。 |
| Interrupt | 轮询和后台终态只读前台状态。恢复后的 Turn 确认、同 Turn 的 Attempt 保留、有效 Idle 失活和回执结算路径相同。 |

四项清单只更新已复核的三个文件摘要与复核点。模型、上界、重放、故障判据沿用原定义。后台轮询、交接期通知时序和原生服务兼容性仍在这些模型的范围之外。

## Claude 写入返回前的有效 Idle

本轮复核点为 `24cf3c473848636357b4ba6b706ca5318ecdb3ee`。从上一复核点 `8b4cc822` 检查 Claude Session、输入准入和观察路径的历史。旧清单运行 `verify:formal` 时，CoreLease 通过 TLC、Lean 和 9 条 Go 重放，其余四项仅因 `agent/claude/session.go` 摘要变化停止。

在 `5caa9fa9` 上扩展 `TestFormalInputClaudeEvidence/IdleFirst` 后，连续三次观察到原生 Idle 事件先交付，随后 `Status()` 和后台通知仍报告 Running。修复在持有 `session.mu` 时记录本次提交的准入版本，让两个快照入口沿用写入结算的有效 Idle 判定。Go 重放检查两处均报告 Idle、后台任务仍可见、后台通知无工作结算、在途写入仍独占，以及结算后新提交可派发并报告 Running。`TestFormalInputClaudeDuplicateIdle` 检查重复 Idle 后新提交仍报告 Running。

| 场景 | 本轮核实的模型边界 |
|---|---|
| CoreLease | 资源接管、使用、丢弃与释放路径的摘要一致，保留原复核点。 |
| EventStream | 状态 payload 使用已有 Idle 枚举值，仍通过同一批次入口发布。模型从已生成的批次开始，前台快照值由 IdleFirst 的 Go 重放核对。 |
| Input | 读状态复用版本判定。在途标记、派发、重复 Idle 守卫及迟到回执结算走原路径。模型覆盖准入与结算，写出返回前的状态快照由 Go 重放核对。 |
| InteractionLedger | 状态读取仍在 Session 锁内，后台通知没有可答引用。交互领取、准入和 Slot 结算走原路径。 |
| Interrupt | 有效 Idle 继续通过 `updateStateLocked` 撤销目标与 Attempt。状态读取只影响快照，控制写入与共享结算走原路径。 |

四项清单更新复核点及 Claude Session 的源码摘要。模型、上界与故障判据沿用原定义。
