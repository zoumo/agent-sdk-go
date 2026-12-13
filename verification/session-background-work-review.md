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
