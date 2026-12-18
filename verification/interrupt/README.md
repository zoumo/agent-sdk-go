# OncePerTarget 的中断证据与工作隔离

依据 [Session 中断回执](../../harness/modules/agent/design.md#中断回执) 和 [ADR 0009](../../harness/adr/0009-interrupt-acceptance.md)。对启用复用的调用，每代工作最多一个可能已发送的请求。只有明确未发送才允许重试。控制获确认后仍需等待独立的工作终态。相同 Turn ID 可以指向先后两代工作。

## 复查

按[统一入口](../README.md)准备工具，在 SDK 根目录运行。原测试使用内嵌 Replay 校验构建身份，故变异对照需要干净的提交。共享编排器显式使用 `-buildvcs=true`，链接工作树也会写入 Go 构建信息。

```sh
mise run verify:formal:interrupt
mise run verify:formal:interrupt -- mutations
mise run verify:formal:interrupt -- go-only T4
mise exec -- go test -race -count=10 -run '^TestFormalInterrupt' ./agent/codex ./agent/claude
```

[清单](manifest.toml)冻结了适配器、中断仲裁、Claude 准入回调和原生客户端各目录的直属生产 Go 文件，另列公共回执及错误定义。范围包括部分无关文件，以便发现新增写入点。保留现有摘要先跑检查，按[复核流程](../README.md#维护复核点)追踪新包、生成类型和跨目录调用。摘要相同只表明已审文件未漂移。

## 从契约到检查

| 要求 | 执行边界 | 独立观察 |
|---|---|---|
| 同一工作共享、仅明确未发可重试 | [Codex](../../agent/codex/session.go) 与 [Claude](../../agent/claude/session.go) 的 `Interrupt` 在 `session.mu` 内选择目标并登记；[`Attempt.Reusable`](../../agent/internal/interrupt/attempt.go) 区分在途与已结算 | 按工作代次统计原生收到的控制，保留请求编号、发送与接纳证据、返回错误 |
| 单独取消等待 | 解锁后 `Wait` 选择调用方取消或 `done`，派发者独立执行原生调用，`Finish` 拷贝回执并关闭 `done` | 对端暂扣响应，取消第一个等待者，确认另一个与派发者仍未返回，再比较二者结果 |
| 跨代隔离 | [`setActiveTurn`、`acceptRequest`、`acceptSubmit`](../../agent/codex/main_turn.go) 和 Claude `updateState` 在锁内处理工作证据，锁外回执仅结算原 Attempt | 从完成或 idle 事件及新提交确定代次，新请求先被拒绝或取消，旧请求后确认，再读新证据 |
| 恢复、关闭与写入 | [恢复交接](../../agent/codex/session_recovery.go) 在锁内保留同一活动 Turn 的 Attempt。Claude [写入门](../../client/claude/client.go) 内执行[准入回调](../../internal/claudecontrol/interrupt.go)，再次持锁校验目标 | 恢复与关闭后默认调用拒发，原有共享证据可读。Claude 占住写入门、观察 idle 后放行，旧控制未发，后续先读到新输入 |

`unsent` 表示 `Sent=false`。`uncertain` 表示写入已尝试但完整写出未知。`written` 表示已完整写出且结果未知。后两者及等待取消均报告 `outcome_unknown`，只有 `written` 给出 `Sent=true`。`rejected` 和 `ack` 的 `Sent=true`，`NativeAccepted` 分别为 false 和 true。其他情况接纳未知。`NativeRecorded` 始终未知。Go 按完整 `InterruptReceipt` 比较，另查错误码、原因或复用的错误对象。

## 有限模型

[Interrupt.tla](Interrupt.tla) 以 `work` 的 1、2 表示**观察到的工作实例**，0 表示没有已确认的中断目标。Codex 根线程 active 而没有 Turn ID 时前台仍可处于运行或待答状态。`slot` 是实现中的缓存引用。`calls` 记录登记时的实例、目标、连接状态与原生结论，`frames` 按到达顺序记录对端实际收到的请求编号，`published` 记录发布次序与返回值。`Read` 是一次终点探测，检查可见的请求归属及结果。性质不决定 `Register` 或 `Authorize` 是否可执行。

`Register` 合并锁内选定与登记，随后分开探索 `Authorize`、`Receive`、`Respond` 和 `Finish`。`Respond` 表示原生调用返回，包括没有协议响应的写入或等待失败。`uncertain` 取最危险的情况，即对端已接收而发送端无法确认。`NotSent` 允许准入前失败，也覆盖 Claude 失活后的拒发。`Join`、`Cancel` 和 `Deliver` 对应共享等待。两个通道同时就绪时的选择不作确定性承诺。

为控制 CI 成本，初态分为五组，组内按动作交错搜索，未对全部输入做笛卡尔积。

| 初态 | 事件上界 | 可达性反断言 |
|---|---|---|
| `codex`、`claude` | 一次失活、一次替换，Codex 两代都叫 A，Claude 为 A、B。最多三次登记，允许一次明确未发送后的重试及 Claude 失活拒发 | `NeverRetried`、`NeverReplaced`、`NeverRetired` |
| `wait` | 一个派发者、两个等待者、一次等待取消，覆盖在途及发布窗口 | `NeverShared` |
| `link` | 审批先确认工作、输入回执、同轮追加、一次断开、同 Turn 恢复、关闭 | `NeverRecovered`、`NeverClosed`、`NeverBlocked` |
| `default` | 两次独立控制与一次共享控制，成功响应 | `NeverIndependent` |

观察探测后，或登记预算用尽且所有请求与等待已完成时，`End` 允许保持原状态。TLC 开启死锁检查，单线程广度优先搜索，正常搜索须清空队列。可达检查每次追加一条反断言，要求出现该条反例。各步及具体结果见 `interrupt/M0-tlc.log`。不证明无界活性、网络行为、调度公平性或整个恢复协议。

## Lean 证明范围

[Interrupt.lean](Interrupt.lean) 按自然数代次保存抽象历史，每次登记增加 `issued`，仅匹配在途编号的显式未发送增加 `negatives`。`allTraces` 对任意有限事件列表证明每代 `issued = negatives + exposure`，未进入的代次为空。`dispatchOnce` 推出每代最多一个未被否定的派发。`waiterIsolation` 证明取消只改变指定等待者的标记。`freshWork` 证明新代可派发且旧代不变，`lateFinish` 证明结算不改其他代次，`retryUnsent` 证明明确未发后确实重新登记。

假设代次单调、编号不溢出、每次登记关联独立结算、锁内登记与通道发布各自原子。`select` 把选择和登记视为一个动作，`finish` 折叠写入、原生接收、响应和发布，`replace` 折叠失活及同 ID 再启。取消只建模共享等待者。默认控制、准入复查、断线、关闭、同代追加与审批、字段映射及错误对象由 TLC 或 Go 检查。未证明 Go 到模型的精化关系。

[Audit.lean](Audit.lean) 独立核对目标类型与来源，遍历模块声明的传递公理，仅允许 `propext`、`Classical.choice`、`Quot.sound`。`witnessT1` 至 `witnessT5` 通过内核计算具体异常状态，编译失败不计作命中。

## 故障与真实重放

[Codex 重放](../../agent/codex/formal_interrupt_test.go) 用受控传输记录 `turn/interrupt` 的线程、Turn 和请求 ID。T1 对已观察帧返回写入错误，模拟写入完成信号丢失。[Claude 重放](../../agent/claude/formal_interrupt_test.go) 使用双向管道逐帧确认 `interrupt` 和请求 ID，目标从用户提交及返回值核对。管道未读时取消原生写入，核对 EOF。`synctest.Wait` 使阻塞与已返回可区分，超时 context 和关闭动作负责回收。所有输入均为离线合成。

| 变体 | 故障 | 预期可观察差异 |
|---|---|---|
| T1 | 将未知当作未发 | `DispatchOnce` 违反，同代出现第二帧 |
| T2 | 等待者取消共享请求 | `WaiterIsolation` 违反，无对端响应时另一个等待者提前返回 |
| T3 | 仅按 ID 复用 | `GenerationIsolation` 违反，新工作缺少控制帧 |
| T4 | 旧回执覆盖当前缓存 | `GenerationIsolation` 违反，新请求已登记但尚未获准写入时，再次读取取得旧成功 |
| T5 | 永久保存明确未发 | `RetryUnsent` 违反，重试缺少控制帧 |

T4 绑定 `TestFormalInterruptCodexRegisteredReplacement`，重放最短九步 `Register → Authorize → Receive → Retire → Replace → Register → Respond → Finish → Read`。两代 Turn 都叫 `T3`。适配器登记新请求并释放 `session.mu` 后，[原生客户端](../../client/codex/client.go) 在 `callWithOptions` 中用 `context.WithTimeout` 读取 `Deadline`，测试在此暂停。对端只收到第一帧，确认旧请求后再调用 `Interrupt`。仅当此时仍只有一帧且再次调用返回完整旧成功回执、无错误时，才计为 T4 命中。

原版的再次调用应等待新请求。解除屏障后，对端收到编号不同的第二帧并拒绝它，两个调用取得相同拒绝回执和同一错误对象。另保留 `PendingReplacement` 和 `Replacement` 两条较长路径，分别在第二帧已收到、第二次请求已结算后确认旧请求。

`existing` 选择原有中断、输入和相关控制用例，匹配顶层名称并保留子测试。原测试通过 overlay 隐藏新增文件，选择器排除所有 `TestFormal`。T3 在 `TestInterruptReusedTurnAfterCompletion/response_first` 中漏掉第二帧，严格对端在清理时报告 `failed`。T5 在 `TestControlOperationsReturnNativeAcceptance` 中把预取消错误返回给正常重试。对照 `interrupt/summary.tsv`、`T*-tlc.log`、`T*-existing.log` 和 `T*-replay.log` 核实实验增量。`M0-restored.log` 记录撤销覆盖后的原版复验。变体结果仅说明故障注入的检出能力。
