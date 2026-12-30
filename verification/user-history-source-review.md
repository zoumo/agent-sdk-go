# 用户消息与历史恢复源码复核

复核点 `1c6ce98652c3caf6ed5c0693814b6cb77ad98c0b`，上接分支合流提交 `36ffead793b005f7bea84c4e58e4e9126f00ce15`，相对主线 `81da4aa039569506f6c9db47f341fe245012cbfc` 包含原生首次用户消息、历史注入、显式覆盖恢复和 Claude Release 上下文修复。旧清单在复核点分别报告 CoreLease 1 个、EventStream 12 个、Input 20 个摘要变化和 6 个目录文件新增、InteractionLedger 20+6、Interrupt 20+8、SessionRecovery 5 个摘要变化；均先停在源码核对，未进入模型、Lean 或重放。

六组模型的动作、规则、Lean 目标、TLA 上界、Go 重放选择器和故障对照保持不变。下表记录本轮源码集合变化和对应边界。

| 场景 | 复核后的源码集合 | 主要变化 |
|---|---|---|
| CoreLease | 8 个文件，新增 `agent/codex/history_recovery.go` | `agent/codex/core.go` 只保存初始化能力；覆盖恢复使用同一 `leases.Open` 回调、附着预留和 `AbortWithRelease` |
| EventStream | 60 个文件，增列共享用户/覆盖契约、Claude 回放启动与历史转换/覆盖/Release、Codex 核心与覆盖恢复 | 显式回放投影、元数据和释放点保持原顺序与首错边界；覆盖恢复直接经普通流发布，不属于 `EnableReplay` 模型路径 |
| Input | 88 个文件，增列共享注入/提交契约和两端帧上限读取 | `SubmitUserInput` 委托原提交入口，`InjectHistory` 共用原注入占用；就绪探测和编码测量只读，Release 等待只影响清理 |
| InteractionLedger | 94 个文件，无新增显式文件 | 六份新适配器文件由目录覆盖；拒绝上下文传递、用户投影和恢复事件均不改变登记、领取、派发或结算 |
| Interrupt | 154 个文件，无新增显式文件 | 六份新适配器文件和两份客户端帧上限由目录覆盖；新提交/注入入口沿用目标与写入门，覆盖恢复不登记中断尝试 |
| SessionRecovery | 19 个文件，增列覆盖恢复与状态门禁路径 | 覆盖恢复共享租约、归档和身份复核，但不调用 `EnableReplay`；显式恢复的九条规则和 M1–M6 不变 |

## Claude Release 上下文

[`newSession`](../agent/claude/session.go) 接收打开调用的上下文，[`Release` 钩子](../agent/claude/session.go) 经 [`waitRelease`](../agent/claude/process.go) 调用 `WaitRelease(context.WithoutCancel(ctx))`。`WithoutCancel` 保留上下文值并移除父取消信号和期限；本地进程仍按原方式等待 `session.stream.Done()`，由 `Release` 在 `CloseEvents` 之后执行，等待结束后才调用 `provider.sessionClosed`。因此父上下文取消或超时不能把清理提前报告为完成，清理错误与回放交付错误仍按原顺序合并。

[单元测试](../agent/claude/process_internal_test.go) 使用已取消和已过期的父上下文，受控 `WaitRelease` 在释放屏障关闭前必须保持阻塞，关闭后才返回 `nil`。原上下文直接传给 `WaitRelease` 时会立即取得取消或期限错误，测试可检出。

## CoreLease

[`agent/codex/core.go`](../agent/codex/core.go) 只把 `initialize` 的 `optOutNotificationMethods` 和 `serverInfo` 保存为只读能力和会话元数据，不改变租约状态转换或回调。新增的 [`agent/codex/history_recovery.go`](../agent/codex/history_recovery.go) 在 `p.leases.Open` 回调内执行原来相同的 `owner.beginAttachment`、线程 ID 预留、上下文取消检查、元数据和身份复核，失败时以 `AbortWithRelease` 清理并按确认结果标记 `released`；打开失败仍删除预留并结束附着。停止在半途打开期间继续被 `opening` 占用拒绝，成功附着后仍登记为存活会话，停止获准后迟到候选仍被丢弃。

`NoEarlyStop`、`NoLiveStop`、`ReleaseOnce` 和 `Terminal` 继续对应原 `reserve`、登记、清理和释放动作；Lean `preserved`、`allTraces`、`refuseBusy`、`admitIdle`、`terminal`、`witnesses` 及 M1–M6 无需调整。

## EventStream

Claude 的显式回放入口增加配置与启动标志传递，[`acceptsReplayUserMessage`](../agent/claude/user_messages.go) 只在回放用户帧满足当前启动配置和标记约束时投影为统一用户事件，意外回放帧直接忽略；[`events.go`](../agent/claude/events.go) 只在主用量帧记录初始化版本，冲突版本持续标记，避免子代理或重复初始化污染注入就绪。历史转换在 [`history_messages.go`](../agent/claude/history_messages.go) 暂存单条用户记录的已验证块，先交付已接受前缀再返回后续块错误，并为重放用户事件补充合成来源、命令、中断和客户端标识元数据。`history.go` 增加配置目录元数据，`config.go` 与 [Claude 客户端](../client/claude/client.go) 只在交互启动时传递 `--replay-user-messages`，不改变版本探测。上述投影仍在完整事件编码前完成，编码错误、首错、历史前缀和交接顺序继续适用 `OrderedPrefix`、`FirstError`、`StageAdmission`。

Codex 的 [`checkpoint.go`](../agent/codex/checkpoint.go) 把完整载荷摘要扩展为带 `clientId` 的 `factVersion`：新客户端标识必须送达宿主，但缺少标识的重复观察不能撤回已交付证据；显式覆盖也启用事实合并，补偿投影复制 `serverInfo` 以保持 `nativeHome`。`events.go`、`history_items.go`、`thread_items.go` 增加 `nativeType`、`clientId`、`historyMode` 和 `nativeHome` 元数据，`core.go` 保存只读 `serverInfo`。事件批次的编码计费、接纳和交接逻辑未变。

新增的 [`Claude`](../agent/claude/history_recovery.go) 与 [`Codex`](../agent/codex/history_recovery.go) 覆盖恢复先在普通会话流中按历史、缺口、缓冲实时的顺序发布，不调用 `EnableReplay`，因此不纳入显式回放模型的 `ReplayBound` 绑定路径；新增覆盖测试核对覆盖报告、稳定读取、元数据、锚点和缺口事件。显式 `ResumeWithReplay` 的流组件仍按原模型检查，`agent/claude/process.go` 只同步 Release 等待点。模型、重放和 E1–E6 未改。

## Input

两端 [`SubmitUserInput`](../agent/user_messages.go) 先校验并编码原始内容和前缀，再委托原 `StartOrSteer` 写入门；Claude 将尝试 ID 作为帧 UUID，Codex 传递 `clientUserMessageId`，占用、版本和前台状态更新仍由同一锁内路径完成。Claude 只在原生确认不支持本地回显时合成 `input.submitted`，Codex 不声明本地提交事实。就绪查询只读已观察的版本、回执或当前附着状态，不发送探测写入；编码测量只计算 JSON 和保守 RPC 信封字节，不写原生流。

[`InjectHistory`](../agent/codex/history_inject.go) 校验历史消息、检查帧上限并调用原 `mainTurn.beginInject`/`endInject`；Claude 注入继续使用原 `injecting` 占用。Claude `Inject` 改为只有原生确认已写出才设置 `Sent=true`，未知写出保持空接纳，符合现有回执证据边界。`result_usage.go` 的零轮空结果只结算前台用量与上下文采样，不推进或清除输入目标；Release 等待发生在流关闭后，不进入准入。新增共享契约与两端 `MaxFrameBytes` 只读入口已纳入清单。

`Exclusive`、`Independent`、`Ordered`、`Available` 和 `InjectPreservesTarget` 的原动作与反例保持有效；模型、重放及 I1–I12 未改，新增历史注入协议、就绪状态和编码边界由 Go 测试覆盖。

## InteractionLedger

[`Registry`](../agent/internal/interactionledger/registry.go) 与 Slot 未改。Claude 拒绝不支持请求时优先使用原生请求生命周期上下文，缺失时使用传入的打开/会话上下文，仍只拒绝未登记的原生请求，不产生可答引用。重放用户帧、注入历史、覆盖恢复报告和 `session.error` 缺口事件均不登记交互；覆盖期间缓冲的原生请求若存在，仍经 `projectReceived` 和 `pushEvents` 走原有批次接纳与 `Publish` 门槛，不绕过领取或结算。Codex 的新增元数据和 `clientId` 只影响业务事件，不改变原生 ID 索引或移除范围。

新增六份适配器文件由 `agent/claude` 和 `agent/codex` 目录自动覆盖，客户端清单摘要已更新。模型性质、Lean `preserved`/`allTraces` 与 `witnessA1`–`witnessA5` 保持不变。

## Interrupt

两者的 `startOrSteerWithID`/`startOrSteerWithClientID` 与 `SubmitUserInput` 共用原 `submitting`/`mainTurn.beginSubmit` 占用和 `activeSubmit` 赋值；竞争或关闭时仍不改变目标。Claude 与 Codex 的 `Inject`/`InjectHistory` 共用原注入占用并保持原目标；帧上限检查在写入前执行，不登记中断或更新活动 Turn。Claude 初始化版本只更新 `stopTaskVersion` 和注入就绪，回放用户帧只进入事件投影，用量结算不影响工作代次；覆盖恢复打开会话时仍使用原租约、附着和关闭路径，没有新的中断尝试。Release 等待只延迟清理完成，不改变 Attempt 复用、取消或迟到回执；两端 `MaxFrameBytes` 只读。

六份新适配器文件和客户端上限文件由目录覆盖。`DispatchOnce`、`WaiterIsolation`、`GenerationIsolation`、`RetryUnsent`、`ControlEvidence`、Lean 及 T1–T5 不变。

## SessionRecovery

[`ResumeWithCoverage`](../agent/codex/history_recovery.go) 在 `p.leases.Open` 内执行 `beforeResume` 归档门禁、附着预留、身份和元数据复核，以及权限确认，失败和冲突仍走 `AbortWithRelease`、线程 ID 删除和进程附着清理；身份确认前不返回会话。它不调用 `EnableReplay`，而是从 `thread/resume` 开始缓存实时事件，完成分页或旧版双读校验后桥接历史、缺口和缓冲事件，并在接收循环按剩余重叠数推进检查点。显式 `ResumeWithReplay` 继续在第二次读取和 `sameHistoryThread` 成功后调用 `EnableReplay`，因此 `ReplayBound` 仍只约束显式绑定路径；`SingleOwner`、`LeaseClean`、`IdentityBound`、`ArchiveGate`、`ReleaseOnce` 和代次隔离的共享路径未变。

新增的 [`history_inject.go`](../agent/codex/history_inject.go)、[`user_messages.go`](../agent/codex/user_messages.go) 和原 [`inject.go`](../agent/codex/inject.go) 在恢复门禁上仍拒绝操作，`SubmitUserInput` 委托带相同 `recoveringLocked` 检查的提交入口；[`agent/user_messages.go`](../agent/user_messages.go) 定义覆盖报告、锚点和恢复接口，不提供绕过门禁的路径。上述文件已加入显式源码集合。

模型九条规则、Lean 目标、重放和 M1–M6 保持不变；覆盖恢复是新增的显式读取与普通流交接路径，由离线覆盖恢复和用户消息测试核对，不声称由 `EnableReplay` 模型证明。
