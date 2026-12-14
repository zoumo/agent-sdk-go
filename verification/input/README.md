# StartOrSteer 与 Inject 的写入准入

从仓库根目录按[工具准备](../README.md)配置 Go、Java 和 TLC。此场景只运行 TLC 和 Go。

```sh
mise run verify:formal:input
mise run verify:formal:input -- mutations
mise run verify:formal:input -- go-only I3
```

## 判据

依据统一 Agent 设计中的[生命周期与状态、回执](../../harness/modules/agent/design.md#生命周期与状态)及[仅注入上下文](../../harness/modules/agent/design.md#context-inject)。两类操作使用同一 Session。调用使用合法输入，Session 已就绪且支持注入。

| 性质 | 调用方和对端应看到的结果 |
|---|---|
| `Exclusive` | 第一笔在途时，竞争调用立即返回，本次无新帧。每个调用至多产生一个输入帧。 |
| `UnknownBlocked` | 提交已写出但结果未知，未取得充分工作证据时，两种新写入都在本地被拒。Claude 只有 `running` 仍须拒绝。没有确认该笔工作的重复 Idle 或无 Turn 身份 Idle 也不能解除限制。 |
| `Available` | 空闲准入、确定未发、原生拒绝、注入未知或充分的新证据之后，下一笔都可以派发。已发后明确拒绝保留 `Sent=true` 和 `NativeAccepted=false`。 |
| `InjectPreservesTarget` | 没有其他工作事件时，注入后执行 `Interrupt` 仍须指向先前的工作。原本无工作时保持无目标。 |

前两项的本地拒绝都要求 `Sent=false`，原生接纳及记录未知。`StartOrSteer` 返回 `not_applied`、空提交引用和空工作身份，`Inject` 返回 `failed_precondition`。Go 比较完整回执，检查阻塞期间与解除屏障后收到的帧，区分调用方主动写入和自动重发。

## 模型与实现

[Input.tla](Input.tla) 每次选一个适配器、一个 Session、两个各调用一次的写入方，按第一次取得锁的顺序编号。两人独立选择提交或注入，工作身份限 A、B，初始无目标或已有 A。`busy` 合并在途标志，`blocked` 对应提交未知，`version` 和 `snapshot` 记录证据版本。两次调用的阶段、原生收到的帧序列、实际返回值、通知及中断读数另行记录。`ExpectedAtCall` 从第一次调用尚未结算、已返回的未知回执和收到的通知判定第二次调用的契约，独立于上述准入标志。它只记录期望，不限制可选动作。

| 动作 | 生产路径和原子边界 |
|---|---|
| `Admit` | 两端 `session.go` 的 `StartOrSteer` 和 `inject.go` 的 `Inject` 在 `session.mu` 内核对并登记占用，或直接返回本地拒绝。Codex 委托 [main_turn.go](../../agent/codex/main_turn.go) 的 `beginSubmit`、`beginInject`。 |
| `Dispatch` | 锁外执行跟踪回调和原生调用。Codex 通过 [Submit](../../client/codex/session.go) 或 [Inject](../../client/codex/session_inject.go) 发 RPC。Claude 通过 [Submit](../../client/claude/session.go) 串行写 user 帧。这里选定后续结果，确定未发不追加帧。 |
| `Notify` | 在第一笔未知提交派发之后、第二次准入之前，独立安排原生通知在回执前或后到达。Codex 的 [turn/started](../../agent/codex/events.go) 通过 `observeStarted`、`noteWorkEvidence` 确认 A。Claude 的 [状态事件](../../agent/claude/events.go) 经 `updateState` 更新版本，可收到 `running`、`idle` 或先后两者。 |
| `StaleIdle` | Claude 写入在途、上一状态为 Idle 且没有中断时，[applyStateObservation](../../agent/claude/interactions.go) 丢弃重复 Idle。Codex 写入回执未知、无活动 Turn 时，[threadStatusChanged](../../agent/codex/events.go) 依据 `awaitingStart` 丢弃无身份 Idle。模型用通知记录区分是否观察到旧 Idle，准入判据仍从回执和有效通知判断。 |
| `Settle` | 重新持锁结算。Codex [failSubmit / acceptSubmit](../../agent/codex/session.go) 使用入场快照，迟到的未知不能覆盖新的工作证据。Claude [finishInputWrite](../../agent/claude/session.go) 结合版本和当前状态判断，较新的 `idle` 足以解除限制。注入结算仅解除注入占用。 |
| `ProbeInterrupt` | 第二笔为已结算的注入时，用公开中断操作观察选定目标。无目标时不应有控制帧。模型取选定目标，Go 同时核对控制帧和中断回执。 |

两次调用均返回且必要的中断观察完成时，`Finished` 才允许终点自环。TLC 开启死锁检查，正常搜索得到 893 个不同状态，队列清空。14 个可达性反断言覆盖四种竞争、Codex 通知的两种顺序、Claude 恢复及 `running` 拒绝、注入未知、原生拒绝、未发后成功、活动目标保留和两端忽略旧 Idle 后的拒绝。`M0-tlc.log` 中这些指定反断言的违反路径是可达证据。

只枚举完整写出后未知。Claude user 帧无 RPC 接纳响应，明确拒绝分支仅适用 Codex。模型用 `ok` 合并各成功结果，用帧身份区分提交引用，省略跟踪内容、权限、交互归属、其他生命周期通知和原生层内部排队。模型以一次派发为一步，Go 另查无排队、无重复帧及同轮追加的实际身份。不覆盖关闭、重连、工作 ID 复用、传输故障恢复或无限执行。中断共享另行验证。

## 重放与对照

两组组件集成测试均使用合成对端、`testing/synctest`、带期限的上下文和可回收管道。每次先等到对端取得帧，在响应或写出返回前发起竞争，等待执行稳定后检查竞争调用已返回、没有额外帧，再放行。通知通过会话事件确认已处理。全部走真实适配器和原生客户端。

- [Codex](../../agent/codex/formal_input_test.go) 读取 `turn/start`、`thread/inject_items` 和 `turn/interrupt`。对已写出但无回复的 RPC 取消等待，控制 `turn/started` 与取消的先后。已有 A 时也检查未知追加后的拒绝。另有预先取消、明确 RPC 拒绝、注入未知和后续成功。
- [Claude](../../agent/claude/formal_input_test.go) 在 [writeFrame](../../client/claude/client.go) 的传输 Writer 边界检查 `shouldQuery`、`priority`、UUID 和内容。对端记录完整帧后可单次返回 `len(frame), claude.ErrInputClosed`，让真实客户端产生已写出但结果未知的错误，同时保留观察通道。该替身允许随后写入，用于隔离适配器准入。真实半关闭不会因此恢复可写，普通写错误还可能终止连接。成功路径另查先注入再提交、先提交再注入、实际中断及 `idle` 后的新工作。

| 变体 | 单点覆盖及 Go 观察 | TLC 首个反例步数 | 既有组件测试 |
|---|---|---:|---|
| I1 | Codex 注入仅检查占用，漏登记自己。在途时出现第二个 `turn/start`。 | 4 | 漏检 |
| I2 | Codex 已有活动 A 时跳过未知限制。未知追加后又出现 `turn/start`。 | 5 | 漏检 |
| I3 | 删除 `workEpoch` 比较。先收到 `turn/started` 再返回未知，下一次提交被本地拒绝。 | 5 | 命中 |
| I4 | Codex 注入结算清空活动工作。提交 A、注入、再中断返回 `no_active_work`。 | 7 | 漏检 |
| I5 | Claude 写入期间仅更新为 `running` 就放行。未知回执后出现第二个带 UUID 的 user 帧。 | 6 | 命中 |
| I6 | Claude 写入在途收到重复 Idle，未知回执后出现第二个带 UUID 的 user 帧。 | 6 | 漏检 |
| I7 | Codex 无活动 Turn 的未知提交被线程 Idle 清除，随后出现第二个 `turn/start`。 | 6 | 漏检 |

[清单](manifest.toml) 的 `existing` 用顶层名称选取 18 项及其子测试，包含 Codex 的 `submit_state_internal_test.go`、`start_or_steer_internal_test.go`、两端 `inject_internal_test.go` 和 Claude 的并发、未知、状态结算测试。编译覆盖隐藏本场景重放，选择器排除全部 `TestFormal`。依赖干净 VCS 构建身份的 Replay 集成测试不在此基线。该对照只描述这 18 项的覆盖，不能外推到整个 SDK 测试集。

对照中 TLC 与 14 条必跑重放分别对照七个变体。基线仍使用原有的 18 个顶层测试。每条结论均针对注入的故障。复验时从 `Evidence` 目录的 `input/summary.tsv` 查看分母和耗时，按编号对读 `I*-tlc.log`、`I*-existing.log` 与 `I*-replay.log`，确认无覆盖的 `M0-restored.log` 也通过。

源码复核点覆盖两端适配器目录、统一回执、提交跟踪及原生派发相关文件。Codex 恢复时追加开发者指令发生在交付 Session 前，排除在写入竞争之外。维护时按[复核步骤](../README.md#维护复核点)检查清单外的新入口与通知处理，再决定是否调整模型、重放和摘要。
