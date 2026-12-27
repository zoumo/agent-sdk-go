# 复查交互回答权和结算顺序

按[统一指南](../README.md)准备工具。在有 Git 提交的干净 SDK 工作树中执行。两个适配器的合成对端会核对嵌入式 Replay 的构建身份，共享编排器沿用 SDK 离线测试的 `-buildvcs=true`。

```sh
mise run verify:formal:interactionledger
mise run verify:formal:interactionledger -- mutations
mise run verify:formal:interactionledger -- go-only A2
```

依据[交互与回答权限](../../harness/modules/agent/design.md#交互与回答权限)和[查询待答交互](../../harness/modules/agent/design.md#查询待答交互)。观察每条请求的领取、对端实收、关闭次数和结果。校验失败没有提交，确定未送达才允许对仍有效的引用重试，派发未知时对端可能已经收到。`PendingInteractions` 只提供可见性证据，最终以 `Answer` 和原生帧核对资格。

## 临界区与证据

| 步骤 | 真实边界 | 模型与外部观察 |
|---|---|---|
| 登记和 `Validate` | [Codex](../../agent/codex/interactions.go) 和 [Claude](../../agent/claude/interactions.go) 仍先检查原生归属。在同一个 Session 锁内，[Registry](../../agent/internal/interactionledger/registry.go) 分配引用，维护原生 ID 索引和登记顺序。投影失败撤销登记，批次接纳成功后才调用 `Publish`。 | 从已发布、有效的许可请求开始。无效选项被拒绝，保留原引用。 |
| `Claim` | `answerInteraction` 或 `Answer` 持锁检查当前登记、原生有效性和答案，在解锁前调用 [Slot.Claim](../../agent/internal/interactionledger/interactionledger.go)。 | `Exclusive` 记录每请求在途的回答者。`Isolation` 按成功领取、回执、通知与关闭历史判断仍有资格的请求是否被拒绝。 |
| `Dispatch` | 解锁后调用 `reply(ctx)`。原生写入见 [Codex 请求](../../client/codex/requests.go) 和 [Claude 权限](../../client/claude/permissions.go)。 | `Delivery` 按对端收到的提交计数。成功计一次，未发计零次，未知枚举零次或一次。 |
| `Receipt` | 重新加锁，分别 `CompleteSent`、`ReleaseNotSent`、`CompleteTerminal`。已移除时仍需唤醒等待者，剩余登记决定谁能发布关闭。 | `UnknownConsumed`、`NoReopen` 从历史回执和移除事件核对下一次成功领取。Claude 原生请求已取消时，未发也按终态处理。 |
| `Notify`、`Close` | Codex 按 `serverRequest/resolved` 的原生 ID 和线程，Claude 按 `control_cancel_request` 的原生 ID 决定撤销对象；持锁调用 Registry `Remove` 同时移除两个索引。关闭、恢复或状态变化按适配器选定范围调用 `Take`，按登记顺序在锁外结算。Claude 已接受 URL 的完成通知仍由适配器处理。 | `registered` 保留当前登记，`owners` 记录取走请求的结算方。通知只针对主请求，`Isolation` 也检查相邻请求的关闭原因。 |
| `Publish`、`ComponentResolve`、`Repeat` | 释放 Session 锁后，`Resolve` 在回答未完成时释放 Slot 锁等待，醒来后读取终态、已发结果或调用方的回退值，缓存首次结果。 | `Settlement` 检查发布历史、次数、结果和原因，`StableResult` 用不同回退值重读。直接发布的未知结果也按同一外部事件归并。 |

独立原生事件不含回答引用。`TryPublishInteractionBatch` 仍从同批业务请求提取引用，在接纳成功后标记可答。TLC 的 `Publish` 和 Lean 的 `resolve` 观察统一关闭结果。原文出现的位置与批次内容由 Go 重放核对。

共用登记表不改变已发布请求的模型转移或结算优先级。发布前不可答、原生 ID 复用和恢复不属于模型的初始状态或搜索边界，由 [登记表测试](../../agent/internal/interactionledger/registry_test.go)、[Codex 发布](../../agent/codex/interaction_routing_internal_test.go)和[恢复](../../agent/codex/session_recovery_test.go)、[Claude 发布](../../agent/claude/event_isolation_test.go)和[恢复](../../agent/claude/interactions_integration_test.go)从组件及公开 Session 入口核对。删除登记后，旧引用既不能被迟到的发布恢复，也不能经同一个原生 ID 指向新请求。

## 搜索与证明

[TLC](InteractionLedger.tla) 分别搜索 Slot、Codex、Claude。两名回答者各自同时最多执行一次操作。主请求最多两次成功领取，另一次在途争抢和一次事后拒绝可单独观察。适配器还有一条可独立领取一次的相邻请求，成功发送或在移除后未发。最多一次本地校验失败、一次主请求原生通知、一次 Session 关闭和一次主请求重读。Slot 另可在未发并结算后重复一次 `ReleaseNotSent`。省略等待期间的无效轮询，`Publish` 在等待结束后线性化。所有结算方已完成、在途操作已结束且主请求已重读时，已关闭的适配器或独立 Slot 可以通过 `Done` 停止。

基线广度优先搜索得到 47,901 个不同状态，深度 19，队列清空，无死锁。`M0-tlc.log` 另用七个反断言要求找到争抢后成功、校验失败及未发后成功、通知先于未知回执、移除后未发、关闭期间结算及重读、取消后相邻请求成功、迟到的重复未发等路径。`history` 记录观察，性质不读取 `slots`。

[Lean](InteractionLedger.lean) 的 `preserved`、`allTraces` 以成功领取与完成的差额、未知回执、首次与末次读值为归纳依据。`exclusive`、`unknownConsumed`、`stable` 分别证明任意有限序列的互斥，以及未知或已结算后的任意后缀都不能再领取，重读结果稳定。`isolated` 单独证明任意取消序列保留未涉及的引用。`witnessA1` 至 `witnessA5` 从初始状态执行具体故障转移。[审计](Audit.lean) 检查定理类型、所属模块及整个模块的传递公理，只允许 `propext`、`Classical.choice`、`Quot.sound`。

Lean 把两名回答者投影为单个 Slot 的事件序列，`claim`、`sent`、`unsent`、`unknown` 对应领取和回执。`resolve` 在等待期间不产生读值，恢复时再取结果。原因用自然数标识。取消按引用独立建模。Lean 省略校验、锁外传输、登记表与 Slot 的组合调度、Session 批量关闭及原生实收计数。假设引用在本次附着内唯一且不复用，回执属于当前领取，未发证据可靠，等待的回答最终结束，临界区原子。迟到的重复回执只用于测试已结算 Slot 的防御行为。未证明无限执行的活性、Go 内存模型、真实网络、URL 完成、重连或 Go 到模型的等价性。

## 重放和对照

[Slot](../../agent/internal/interactionledger/formal_interactionledger_test.go) 观察四条组件路径，用 `synctest.Wait` 确认等待阻塞。[Codex](../../agent/codex/formal_interactionledger_test.go) 用写前、写后和原生通知屏障控制顺序。[Claude](../../agent/claude/formal_interactionledger_test.go) 在两条请求均发布后放行取消。两端均核对合成对端严格匹配的完整帧、写入计数、关闭事件和最终 EOF。

| 适配器轨迹 | 实收 | 关闭观察 |
|---|---:|---|
| Codex 无效选项、写前撤销、原引用重试、原生确认 | 1 | `answered / native_resolved` |
| Codex 写入后暂扣返回值，放行原生确认 | 1 | `failed / answer_outcome_unknown`。观察者取得结算权时，原文位于关闭及状态批次的开头。回答方先结算时，观察者单独交付原文。 |
| Codex 领取后阻塞写前检查，等公开调用报告引用已移除，再恢复写前检查 | 0 | `cancelled / native_resolved`，迟到的 `NotSent` 不恢复登记 |
| Claude 取消第一条，回答第二条后关会话 | 1 | 第一条 `cancelled / native_cancel`，第二条 `answered / session_closed` |

[清单](manifest.toml) 固定原测试选择器，排除所有 `TestFormal`，保留匹配顶层测试的全部子测试。基线为 25 个顶层原测试，含子测试共 34 项，新增 8 项，撤销覆盖后复验 42 项。检查 `summary.tsv`、`A*-tlc.log` 和两组 Go 日志。各变体独立使用临时 Go overlay，TLC 只报告首个违反。

| 故障 | 最短反例与 Go 证据 | 原测试 |
|---|---|---|
| A1 未知后恢复 | 领取、派发、未知回执、再次领取。Slot 接受第二次领取。适配器已移除引用。 | 命中 |
| A2 迟到未发 | 领取、未送达、未发回执、结算、重复未发回执、再次领取。Slot 错误重开。 | 漏检 |
| A3 重复领取 | 两次领取同时在途。适配器还会在锁内先检查 `State`。 | 命中 |
| A4 覆盖首次结算 | 两次 `Resolve` 传入不同回退值，第二次返回新值。适配器先取走登记，不会因此重复发布。 | 命中 |
| A5 误关相邻请求 | Claude 取消第一条后第二条被拒绝。重放还读到两条 `native_cancel`，实收为零。旧双取消测试可能提前观察到登记消失，或在预期 EOF 时读到额外事件。 | 命中 |

TLC 和 Go 重放各命中 5/5，Lean 提供 5 个可检查见证。唯一增量 A2 局限于组件。真实适配器先移除登记，等待中的 `Resolve` 要到回执结束才返回，同一回答不会产生两次未发回执。没有适配器层增量，也没有由故障注入推断出的原版缺陷。

按[维护步骤](../README.md#维护复核点)核对两个适配器与 Slot 目录、原生请求、传输、交互值、引用分配和流关闭的清单摘要。另查新增的登记表写入、Slot 调用和原生派发分类。Pi 和 Antigravity 也使用 Slot，本场景未重放它们。摘要变化时先审查契约与路径，保留原始失败证据。
