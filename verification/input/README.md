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
| `Independent` | 第一笔提交已写完且返回未知后，第二笔独立提交或注入可以直接派发，即使还没有收到状态更新。 |
| `Ordered` | Claude 重复 Idle 不得提前结算在途输入。Codex 在 B 已确认后收到迟到的 A 开始、冲突审批或 A 迟到成功响应，中断目标仍然是 B。两次提交均未知时，A 的开始与完成通知在 B 等待期间或未知回执后到达，仍允许 B 的审批建立中断目标。空闲或前序 Turn 完成后，同 thread 的外部共享 Turn Y 仍可被观察并建立目标。 |
| `Available` | 空闲准入、确定未发、原生拒绝、注入未知或充分的新证据之后，下一笔都可以派发。Claude 已写出但结果未知的提交保留原帧 UUID 和未知接纳，注入没有提交引用。已发后明确拒绝保留 `Sent=true` 和 `NativeAccepted=false`。 |
| `InjectPreservesTarget` | 没有其他工作事件时，注入后执行 `Interrupt` 仍须指向先前的工作。原本无工作时保持无目标。 |

并发写入的本地拒绝都要求 `Sent=false`，原生接纳及记录未知。`StartOrSteer` 返回 `not_applied`、空提交引用和空工作身份，`Inject` 返回 `failed_precondition`。Go 比较完整回执，检查阻塞期间与解除屏障后收到的帧，区分调用方主动写入和自动重发。

## 模型与实现

[Input.tla](Input.tla) 每次选一个适配器、一个 Session、两个各调用一次的写入方，按第一次取得锁的顺序编号。两人独立选择提交或注入，工作身份限 A、B 及外部共享 Turn Y，初始无目标或已有 A。`busy` 合并在途标志，`finished` 对应实现中的 `retired` 终结记录，不再维护 `unknownSubmits` 认领计数。两次调用的阶段、原生收到的帧序列、实际返回值、通知及中断读数另行记录。`ExpectedAtCall` 从第一次调用的阶段和回执判定第二次调用的契约，独立于上述准入标志。它只记录期望，不限制可选动作。

| 动作 | 生产路径和原子边界 |
|---|---|
| `Admit` | 两端 `session.go` 的 `StartOrSteer` 和 `inject.go` 的 `Inject` 在 `session.mu` 内核对并登记占用，或直接返回本地拒绝。Codex 委托 [main_turn.go](../../agent/codex/main_turn.go) 的 `beginSubmit`、`beginInject`。 |
| `Dispatch` | 锁外执行跟踪回调和原生调用。Codex 通过 [Submit](../../client/codex/session.go) 或 [Inject](../../client/codex/session_inject.go) 发 RPC。Claude 通过 [Submit](../../client/claude/session.go) 串行写 user 帧。这里选定后续结果，确定未发不追加帧。 |
| `Notify`、`StartA` | 在第一笔未知提交派发之后安排原生通知。Claude 的 [状态事件](../../agent/claude/events.go) 经 `updateState` 更新版本，可收到 `running`、`idle` 或先后两者。Codex 的 [turn/started](../../agent/codex/events.go) 通过 `observeStarted` 确认 A，允许在 B 准入前、等待中或返回后到达。 |
| `IdleObservation` | Claude 写入中收到重复 Idle 时，[applyStateObservation](../../agent/claude/interactions.go) 保留新输入。Codex 未确认接纳时，后续 Idle 可更新状态并保留迟到审批与共享 Turn 的观察机会，已确认目标仍由 `awaitingStart` 保护。 |
| `Settle` | 原生调用结束后释放写入权。Codex 原生成功立即确认对应调用，迟到响应不复活已空闲或已完成工作，也不覆盖在等待期间已确认的较新外部 Turn。Claude 保留请求归属和用量歧义，后者不影响下一笔输入。 |
| `EarlyReply`、`FinishWrite` | Codex 收到空 ID 响应后调用方取消等待。原生 [callWithOptions](../../client/codex/client.go) 在锁内登记仍在写入的调用，适配器继续检查 `writeDone` 信号，直至 `writeLoop` 从 `WriteFrame` 返回。 |
| `CompleteA`、`ApprovalB` | 两次未知提交遇到 A 开始与完成（或直接完成）时，`observeCompleted` 将 A 记入 `retired`；`acceptRequest` 允许未空闲且未完成的实时待答请求先于 `turn/started` 建立目标 B。Go 回放另查交换顺序、审批先到、A 迟到成功、恢复与写未完成对照。 |
| `LateStart`、`ConflictApproval` | Codex 已确认 B 后收到 A 的迟到开始通知或冲突审批，[observeStarted、acceptRequest](../../agent/codex/main_turn.go) 拒绝替换当前目标 B。 |
| `ExternalStart` | 无本地提交、提交等待期间、空闲或前序 Turn 完成后，同 thread 的外部共享 Turn Y 经 [observeStarted](../../agent/codex/main_turn.go) 建立活跃目标；首个 delta 仅可见不授控制权，由 Go 回放核对。 |
| `ProbeInterrupt` | 第二笔为已结算的注入时，用公开中断操作观察选定目标。无目标时不应有控制帧。模型取选定目标，Go 同时核对控制帧和中断回执。 |

两次调用均返回且必要的中断观察完成时，`Finished` 才允许终点自环。TLC 开启死锁检查，正常搜索得到 1,432 个不同状态，队列清空。28 个可达性反断言覆盖连续未知提交含 `turn/started` 与不含 `turn/started` 的四种完成时序、冲突审批保持 B、零输入/空闲后/完成后的外部共享 Turn Y、提交等待期间外部 Turn 不被迟到成功响应覆盖、写入未返回时的两种竞争、原有四种竞争、通知先后、无通知时的独立提交与注入、迟到开始、各种回执及中断目标保留。`M0-tlc.log` 中这些指定反断言的违反路径是可达证据。

Codex 额外枚举对端收到完整帧并提前响应、写入尚未返回的情况。Claude user 帧无 RPC 接纳响应，明确拒绝分支仅适用 Codex。模型用 `ok` 合并各成功结果，用帧身份区分提交引用，省略跟踪内容、权限、审批目标以外的交互归属、其他生命周期通知和原生层内部排队。模型以一次派发为一步，Go 另查无排队、无重复帧及同轮追加的实际身份。不覆盖关闭、重连、工作 ID 复用、传输故障恢复或无限执行。中断共享另行验证。

## 重放与对照

两组组件集成测试均使用合成对端、`testing/synctest`、带期限的上下文和可回收管道。每次先等到对端取得帧，在响应或写出返回前发起竞争，等待执行稳定后检查竞争调用已返回、没有额外帧，再放行。通知通过会话事件确认已处理。全部走真实适配器和原生客户端。

- [Codex](../../agent/codex/formal_input_test.go) 读取 `turn/start`、`thread/inject_items` 和 `turn/interrupt`。对已写出但无回复的 RPC 取消等待，控制 `turn/started` 与取消的先后。在没有状态更新时分别提交和注入。B 已确认后补入 A 的原始响应和开始通知，再检查中断帧中的目标。另有预先取消、明确 RPC 拒绝、注入未知和后续成功。
- [Claude](../../agent/claude/formal_input_test.go) 在 [writeFrame](../../client/claude/client.go) 的传输 Writer 边界检查 `shouldQuery`、`priority`、UUID 和内容。对端记录完整帧后可单次返回 `len(frame), claude.ErrInputClosed`，让真实客户端产生已写出但结果未知的错误，同时保留观察通道。该替身允许随后写入，用于隔离适配器准入。真实半关闭不会因此恢复可写，普通写错误还可能终止连接。成功路径另查先注入再提交、先提交再注入、实际中断及 `idle` 后的新工作。
- [Pi](../../agent/pi/submission_internal_test.go) 由 SDK 离线组件集成测试覆盖。使用管道分别卡住写入和回执，核对取消后实际写入仍在进行时的拒绝、写完后两种独立请求和迟到响应。Antigravity 由 [TestStartOrSteerCancelsQueuedAndBlockedWrites](../../agent/antigravity/session_test.go) 覆盖写入期间取消及后续提交。两者均在此双适配器模型范围之外。

## 故障对照

| 变体 | 注入的故障与观察 |
|---|---|
| I1 | Codex 注入未登记占用，竞争提交产生额外帧。 |
| I2 | Codex 未知回执阻止后续提交，对端收不到 B。 |
| I3 | Codex 未知回执阻止后续注入，对端收不到注入帧。 |
| I4 | Codex 注入清空中断目标，控制返回 `no_active_work`。 |
| I5 | Claude 把用量归属不明当作输入在途，B 的 user 帧缺失。 |
| I6 | Claude 写入时重复 Idle 使前台提前变为空闲。 |
| I7 | Codex 迟到的 A 开始通知覆盖 B，中断指向 A。 |
| I8 | Codex 在存在已完成 Turn 后拒绝新 Turn 的实时审批，B 审批丢失。 |
| I9 | Codex 忽略尚未结束的写入，竞争请求排队。 |
| I10 | Codex 冲突审批覆盖已确认的活动目标 B。 |
| I11 | Codex 在空闲或前序 Turn 完成后拒绝同 thread 的外部共享 Turn Y。 |
| I12 | Codex 在提交等待期间已有外部 Turn 确认后，迟到成功响应覆盖当前目标。 |

[清单](manifest.toml) 的 `existing` 选择两端组件测试，`tests` 列出必跑的 Go 重放。用 `input/summary.tsv` 对照各变体的 TLC、原测试和重放结果，按编号查看对应日志。无覆盖复验见 `M0-restored.log`。检出结果只适用于所选测试及变体。

源码复核点覆盖两端适配器目录、统一回执、提交跟踪及原生派发相关文件。Codex 恢复时追加开发者指令发生在交付 Session 前，排除在写入竞争之外。维护时按[复核步骤](../README.md#维护复核点)检查清单外的新入口与通知处理，再决定是否调整模型、重放和摘要。
