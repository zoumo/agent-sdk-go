# SDK 形式化验证

从仓库根目录运行，使用 [mise 固定的 Go](../mise.toml)、Git、Java 17+、TLC 和需要证明的场景所用的 Lean。准备及运行均无需 Python、Agent、技能文件或模型服务。

[最低覆盖清单](cmd/verify-formal/manifest.go)中的每个场景都要核对源码、运行 TLC 和 Go 重放。以下三项还要逐个审计 Lean 定理与变异见证。

| 场景 | 检查目标 | Lean 变异见证 |
|---|---|---|
| [corelease](corelease/README.md) | 停止与资源释放 | `witnesses` 合并证明 M1–M6 |
| [interactionledger](interactionledger/README.md) | 回答权和结算 | `witnessA1`–`witnessA5` |
| [interrupt](interrupt/README.md) | 中断复用和迟到响应 | `witnessT1`–`witnessT5` |
| [input](input/README.md) | 输入准入 | 无 |
| [eventstream](eventstream/README.md) | 历史回放与实时流交接 | 无 |
| [opencode](opencode/README.md) | OpenCode 本地/远程 Session 生命周期 | 无 |
| [background](background/README.md) | 后台快照、凭证代次与按需采样生命周期 | 无 |
| [sessionrecovery](sessionrecovery/README.md) | 归档恢复、线程身份与 Session 代次交接 | 无 |

## 工具准备

在线准备一次，使用 Bash、`curl`、`shasum` 和 `unzip`，选择仓库外尚不存在的目录。支持 Linux 和 macOS 的 x86_64、arm64。

```sh
mise install go
mise exec -- go mod download
tools="$HOME/.cache/sdk-formal"
mkdir -p "$(dirname "$tools")"
bash verification/install.sh "$tools"
export TLA2TOOLS="$tools/tla2tools.jar" LEAN_SYSROOT="$tools/lean"
```

[安装器](install.sh)下载 TLC 和 [指定版本的 Lean](lean-toolchain)，核对 [TLC SHA-256](tla2tools.sha256) 和对应平台的 Lean 压缩包摘要后解压。后续在新终端设置 `tools` 并重复 `export` 即可。离线运行使用本地 Go 模块缓存，每次复查 TLC 摘要和 Lean 版本。只验证 Go 时可省略 Java、TLC 和 Lean。

## 运行

在已有提交且 `git status --short` 为空的工作树中运行总入口和变异对照。`interactionledger` 重放及它和 `interrupt` 的原测试会校验内嵌 Replay 的构建身份。共享编排器对每次 `go test` 都传入 `-buildvcs=true`，包括链接工作树。源码复核仍读取当前工作区，可在提交前检查漂移。

| 命令 | 检查范围 |
|---|---|
| `mise exec -- go test -count=1 ./verification/...` | 编排器的单元测试 |
| `mise run verify:formal` | 全部场景的源码、TLC、声明的 Lean 审计和 Go 重放，CI 使用此入口 |
| `mise run verify:formal:<ID>` | 将 `<ID>` 换成上表任一场景，例如 `mise run verify:formal:input`。只核对选定项，不能替代 CI 总入口 |
| `mise run verify:formal:mutations` | 全部场景的正常检查、故障对照和恢复复验 |
| `mise run verify:formal:corelease -- mutations` | 单跑 CoreLease 的完整对照 |
| `mise run verify:formal:corelease -- go-only M1` | 仅用 Go 比较原版和 M1，最后重跑原版 |

## 证据与判读

每次打印 `Evidence` 目录。`FORMAL_RESULTS` 可指定仓库外的新目录，父目录须已存在。复跑时换新路径或取消该变量。`run.log` 记录 Git 提交与工作区、工具版本、分项耗时、结果和路径。各场景在 `<ID>/` 保留以下证据。

* `M0-tlc.log` 包含原版搜索和每个可达性检查的原始输出。搜索须正常结束、不同状态数为正且队列清空。可达检查额外断言目标不会发生，要求 TLC 以指定性质的实际违反路径结束。
* `lean.log` 记录独立编译、定理类型与传递公理审计。Lean 见证在同一轮审计中整体计时。只有本轮审计通过且对应目标有唯一的公理报告时才记为 `witness`，证明编译失败不能算命中。
* `M0-replay.log` 是禁用测试缓存的 Go JSON 输出。故障对照另跑 `M0-existing.log`，用临时 Go overlay 隐藏新增重放。每个变体都从原文件创建覆盖，分别与两组原版测试集合核对。`M0-restored.log` 在无覆盖时复验两组并集。
* `go.tsv` 汇总 Go 对照和耗时。完整对照的 `summary.tsv` 另列目标性质、TLC 结果与耗时、Lean 见证。按变体编号查看 `*-existing.log`、`*-replay.log` 和 `*-tlc.log`。单线程广度优先搜索记录首个反例，只计指定性质。`caught` 要求路径或指定失败测试及输出匹配，`missed` 表示检查完成但未发现故障。只有原版通过、原测试漏检、TLC 和重放均命中才计入增量。

跳过、缺项、超时、编译或工具错误、未完成搜索和非预期失败一律阻塞。原版失败时先对照真实锁边界复现，保留证据。注入故障的检出率只描述对应版本和检查范围。

## 维护复核点

产品复核提交见各场景的清单。跨场景变更见[前后台拆分复核](session-background-work-review.md)、[原生事件复核](native-event-source-review.md)、[Codex ThreadItem 复核](codex-threaditem-source-review.md)、[模型发现源码复核](runtime-model-discovery-source-review.md)、[Codex 补偿命令事件隔离复核](codex-checkpoint-payload-source-review.md)、[Codex 重连命令结果更正复核](codex-command-recovery-source-review.md)和[用户消息与历史恢复复核](user-history-source-review.md)。

合入 main `03f10ca766c0df011438b639b461cf1ce20283de` 后，EventStream、Input、InteractionLedger、Interrupt 和 SessionRecovery 保留两边的源码覆盖。清单的 `commit` 记录模型发现复核点 `7ca799b8`；ThreadItem 复核点 `12536644e3e13fbf9cc0f2e6a82a3c18551f79aa` 的文件与摘要同时保留。ThreadItem 投影与 Core 的模型目录只读探测不共享受审状态；清单摘要核对合并树，模型、重放与变异判据不变。

1. 先保留旧清单执行验证。`directories` 枚举各目录直属的非测试 Go 文件，`files` 补充单个文件。对比当前文件集合和 SHA-256，包括未提交改动。`commit` 只用于追溯，浅克隆也能复验。内容相同不能证明模型与实现等价。
2. 从复核提交起查阅 `git log --full-history -p -M`、未提交差异、设计和调用方。追踪范围外的新增写入、移动和适配器回调。若 squash 后原提交不可用，查找清单一致的落地提交并记录依据。
3. 无关改动记录理由。模型漂移时更新映射、正反例与重放。契约调整先核对独立判据，记录旧承诺、新承诺和依据。真实缺陷保留路径和影响。无法判断时保留原复核点并阻塞。
4. 确认产品提交后人工更新清单的覆盖范围、`sources` 和 `commit`，复跑正常入口及故障对照。验证命令不会刷新摘要。

### Codex RPC 回执映射复核

复核点 `193ccf33f17be14793d87455716f6ed8e0c83daa` 对照基线 `f78cdf6657a3b39cd203d1b42eaf7c19477d868b`。基线与原源码清单一致。[ThreadItem 解析](codex-threaditem-source-review.md)与[模型发现](runtime-model-discovery-source-review.md)的文件及摘要均保留。六份清单指向含客户端写入修正和适配器的同一产品提交。

本次把请求的写出、接纳和明确拒绝证据归到 [RPC 回执映射](../agent/codex/rpc_outcome.go)，不改变写入、接附代次、事件排序、交互回答权或 CoreLease 的 Use 范围。配置与注入在写入中断时不再把未确认写完报告为已发送；其他入口保留既有回执约束。按 ID 归档仍先读取元数据，读取失败或已达目标不写入。SessionRecovery 的 ControlGate 故障对照随本地未发送回执重命名，仍模拟错误地确认请求已发。

[伪 RPC 矩阵](../agent/codex/rpc_outcome_test.go)不发送后续事件，核对各入口的业务结果、调用错误与操作调用次数，包括上一笔回执未知后可发送独立输入。

评审修正的复核点为 `7930a8435f40124dfb88bcb1181522df7ef98bfe`。匹配的 `turn/start` 拒绝响应统一返回 `not_applied` 和保留原始 RPC 错误的 `native_rejected`。矩阵覆盖同码异文案及结构化 review、compact 拒绝，对端收尾另核对完整帧序列和解码终态。Input 的原测试选择改用此拒绝行为用例，Go 重放的恢复用例也核对原始拒绝原因。EventStream、Input、InteractionLedger、Interrupt 和 SessionRecovery 更新源码复核点。CoreLease 的受审源码一致，沿用原复核点。

[客户端写入完成记录](../client/codex/client.go)在 `WriteFrame` 返回后立即发布成功事实，避免读循环先持锁结算断线时把完整写入报告为未知写出；[写入完成回归](../client/codex/write_completion_test.go)同时确认短写仍未确认发送且不重试。此调整只修正既有 `Written` 证据的发布时序，不增加等待、状态、原生调用或重试。

### 实时队列复核

[ADR 0015](../harness/adr/0015-unbounded-live-event-fifo.md) 适用于复核点 `98cc44ff0ab2911b4f9c098a7f73bc8d7c0b5415`。显式回放仍按历史、标记、实时交接并保留首错；EventStream 改为核对有效实时批次不被积压上限拒绝，E5/E6 分别恢复旧条数、字节限制。OpenCode 生命周期仍保留独立附着和终止释放，清单新增动态 FIFO 源码，积压交付由独立 Go 回归覆盖。

Claude 移除恢复 FIFO 的配额后，`claim_session` 仍在原生 ID/CWD 核验前限制尚未归属的原始帧。FIFO 接纳不改变输入许可、中断目标或交互回答权，Input、Interrupt、InteractionLedger 的模型判据不变。SessionRecovery 的显式回放使用相同交接逻辑，不改变恢复与关闭判据。

合流复核点 `d7d31edc65c9ee84fa285f7b9b00e4bfa54b3882` 包含 Codex RPC 评审修复和 main `bd6ee2cc5a6d5e6113c56fb811e423fd428cc243` 的实时 FIFO。EventStream、Input、InteractionLedger、Interrupt 和 SessionRecovery 的清单用该提交追溯双方源码与摘要。EventStream 的回放和故障对照沿用实时队列复核，Input 的原测试继续选用 RPC 拒绝用例，SessionRecovery 的 ControlGate 继续核对未发送回执。

合流复核点 `ce875d400b5a8f4d93ed891bddd251d721e6ea7e` 包含 Codex RPC 回执映射与 main `4608e87236c8b6bca8d478fc473c917add2e1626` 的 Codex/Claude 交互权限统一。EventStream、Input、InteractionLedger、Interrupt 和 SessionRecovery 的清单取双方源码范围的并集并核对合并树摘要；原 RPC 回执判据与交互发布、领取和结算边界同时保留。

### Codex 显式恢复与归档复核

复核点 `7d78767e5c8649885d0abfa0c1cc9fd82c146a67` 包含 `114f7489` 的按 ID 归档。对照 `1bc7b4c8` 的源码清单，原 Session 归档操作迁至 [archive.go](../agent/codex/archive.go)，Input、Interrupt 和 InteractionLedger 增列该文件。归档 RPC 沿用原生所有权检查，独立于用户输入、打断和交互回答。显式恢复在 CoreLease 的 Open 回调内完成配置校验、读取和按需解档，附着前失败释放预留，附着后身份冲突走原有 AbortWithRelease。EventStream 的回放基准改用解档返回的主线程，历史枚举和实时批次交接仍在身份核对后进行。[定向用例](../agent/codex/archive_test.go)检查单次输入、拒绝与身份冲突、回放来源和附着清理。五个模型沿用既有判据。

复核点 `098c6f0b1b07d1146b19e5b1de23b498d29b6cdb` 对照上述提交复查了四项模型。`d6f3db6f` 的旧录制适配只作用于仿真对端。`5cdb79d4` 在 [beforeResume](../agent/codex/history.go) 区分普通恢复的明确拒绝和读取超时。两种失败都发生在 [Core 创建 Session](../agent/codex/core.go) 前。显式回放仍在第二次读取和身份核对成功后调用 `EnableReplay`，所以 EventStream 的首错、顺序和容量判据仍适用。输入准入和交互领取都需要已创建的 Session，读取失败不会占用 Input 的提交权或结算 InteractionLedger 的回答。

[解档响应解码](../client/codex/session_archive.go) 在收到回复后对照读前主线程。身份冲突沿用 `Responded` 协议错误，写出证据属于解档请求。该路径不登记中断尝试，也不更新活动 Turn 或发布中断回执，Interrupt 的代次与复用边界仍适用。错误分类与身份校验由[归档回归测试](../agent/codex/archive_test.go)和[读取超时测试](../agent/codex/errors_test.go)覆盖。

复核点 `099f593adac01f2bb64200a558c926158ae7055e` 对照 `098c6f0b` 补查了[历史枚举结束时的元数据核对](../agent/codex/history_pages.go)，并将该文件纳入 EventStream 清单。[元数据读取](../agent/codex/history.go)统一映射回放三次读取的错误。最后一次失败仍由 [readReplay](../agent/internal/eventstream/replay.go) 在锁内记录首错，交付止于已读历史前缀。模型的 `FirstError` 约束重复读取的结果，错误分类、公开消息和底层原因由[拒绝与超时用例](../agent/codex/history_timing_test.go)核对。此次改动只改变读取错误的表示，Input、InteractionLedger 和 Interrupt 的准入与结算沿用原边界。

### 共享交互登记表复核

#246 将两端的交互登记、发布门槛和有序撤销迁入 [Registry](../agent/internal/interactionledger/registry.go)。[InteractionLedger 映射](interactionledger/README.md#临界区与证据)的领取、锁外派发、未发重试和结算结果不变，A5 仍模拟把单项取消误作批量取消。

EventStream 的批次接纳和回放排序未变，接纳回调仍与 Session 共锁；Input 的提交、注入和重复 Idle 判据不变；Interrupt 的中断目标和回执未变；SessionRecovery 在同一关闭或代次交接点耗尽旧引用，引用数量检查仍包括已登记未发布的请求。这四项仅同步实际复核路径和源码摘要，不改变各模型判据。

### #246 与 #251 合流复核

产品复核点 `a2717ea3c262b5d703759ddae4fc14d87b3c8426` 合入交互集成 `72e4d92c234a801786c126607085958136551523` 与主干 `03f10ca766c0df011438b639b461cf1ce20283de`，最终合流提交只补记此复核点，产品源码不变。两份旧清单分别核对合流源码后均在五个场景报告文件或摘要漂移。保留上述登记表复核和 [ThreadItem 复核](codex-threaditem-source-review.md)；合流取两方源码选择的并集。

| 场景 | 合流后的实现边界与判据 |
| --- | --- |
| EventStream | [实时与补偿发布](../agent/codex/checkpoint.go)仍由完整载荷确定修订，再把投影批次交给 [Stream](../agent/internal/eventstream/eventstream.go)。仅包含待答引用的批次在 Session 锁下完成接纳和 `Registry.Publish`；拒绝暂存不会暴露回答权。历史首错、完整信封计费和交接顺序保持 `FirstError`、`Capacity`、`OrderedPrefix` 的判据。显式覆盖登记表、历史投影、解析和工具映射。 |
| Input | [通知路由](../agent/codex/events.go)仍只用原生工作和请求证据推进目标。根 Idle 的 `awaitingStart` 检查与按线程移除登记同锁；item 完成不等于 turn 完成。共享投影不派发输入，`Admit`、`Dispatch`、`Settle` 不变。保留登记表显式覆盖，新解析进入 Codex 目录覆盖。 |
| InteractionLedger | ThreadItem 只形成业务载荷。请求仍在 Session 锁下登记并在批次接纳后才可领取，原生回答在锁外写入。原生 resolved 只移除命中请求，子线程终态按自身坐标移除，根线程不可用才批量移除；移除方负责结算，迟到未知回执不复活旧引用。模型的 `Isolation`、`Settlement` 和 A5 单项取消锚保持不变，目录同时覆盖登记表和新解析。 |
| Interrupt | 已观察的命令补偿须匹配 thread、turn、item 且原生状态为 completed、failed 或 declined。工具业务结果不退休前台工作，也不更新 Attempt；同目标复用、未发重试和代次隔离不变。Codex 目录新增解析覆盖。 |
| SessionRecovery | 恢复先撤销旧附着登记，验证恢复响应后才补偿，并在交接前保持控制门禁。补偿尊重取消与连接失败，按原生阶段过滤运行中结果，复制事件不会登记待答引用。[组合重放](../agent/codex/session_recovery_test.go)检查补偿顺序以及复用原生请求 ID 时旧引用不可答、新引用可答。显式覆盖登记表、解析及工具映射；恢复身份、回放绑定、隔离和租约判据不变。 |

不改模型、Lean、重放选择和故障判据。有限模型不证明 ThreadItem 字段映射、网络调度或 Go 与模型等价；三入口投影、运行中补偿及响应竞态仍由 Go 用例检查。

### #246 与 #252 合流复核

主干 `f78cdf66` 的[模型发现](runtime-model-discovery-source-review.md)与交互候选 `5a822832` 分别沿用复核点 `7ca799b8` 和 `a2717ea3`。上述五份清单的 `commit` 取交互复核点，`sources` 同时覆盖两端实际源码。模型探测使用 Core 租约，停止时清空模型缓存。探测不登记待回答请求，也不参与 Session 的批次接纳、输入、中断或恢复交接。InteractionLedger 的 A5 继续检查单项撤销误清其他登记的情形。

### #246 与 #253 合流复核

源码复核点 `d8848880ed9c1ef8921e72d851b125aaad8ba202` 合入交互登记表与 [ADR 0015](../harness/adr/0015-unbounded-live-event-fifo.md) 的实时 FIFO。沿用 #246 的交互复核点 `a2717ea3c262b5d703759ddae4fc14d87b3c8426` 和 #253 落地前的复核点 `3488abbf60a5df78de4bad7aa1c1fcfcdf04eb1b`，五份清单取双方源码范围的并集并核对合流源码。

| 场景 | 合流复核 |
| --- | --- |
| EventStream | 有效实时批次按序暂存。取消条数和累计字节积压限制后，编码失败仍保留首错并终止交付。模型采用 `StageAdmission`，E5/E6 恢复旧限额以验证反例。交互批次仍在接纳后发布回答权。 |
| Input | FIFO 交付保留原顺序和输入回执，输入提交、注入和结算沿用原有判据。 |
| InteractionLedger | 报错或已丢弃的事件流仍可拒绝发布，已接纳批次才使登记可回答。单项撤销只移除命中引用，A5 使用新登记表的批量取出模拟误撤。 |
| Interrupt | FIFO 不改变中断目标、Attempt 复用或迟到响应的原生代次判据。 |
| SessionRecovery | Claude 在身份核验失败或等待回复时取消仍中止恢复。已归属的积压按序交付，历史、完成标记、实时批次分段。恢复后旧交互引用继续失效，即使原生 ID 复用。 |

## 新增场景

在 [requiredCases](cmd/verify-formal/manifest.go) 登记 ID，值为必审 Lean 目标列表，无 Lean 时填 `nil`。同步更新上表和 [覆盖测试](cmd/verify-formal/coverage_test.go) 的预期 ID。参考 [CoreLease 清单](corelease/manifest.toml) 和[定向任务](../mise-tasks/verify/formal/corelease)，创建 `verification/<ID>/manifest.toml` 和可执行的 `mise-tasks/verify/formal/<ID>`，定向任务只替换 `-case` 参数。总入口检查 `verification/` 下除 `cmd` 外每个子目录，登记项、目录名和清单 ID 必须一一对应。无需修改 CI 或新增技能。

1. 在场景 README 记录契约出处、锁与回调边界、假设、上界、反例和复查步骤。填入复核点和检查清单。
2. `module` 对应同名 `.tla` 和 `.cfg`。配置采用 `CONSTANT Mutation = 0 INIT Init NEXT Next INVARIANT` 后接 `rules`，`witnesses` 逐个声明可达性反断言。需要证明时增加同名 `.lean` 和 `Audit.lean`，列出 `lean` 目标。每个变体提供 `witness<变体 ID>`。审计须检查目标类型和传递公理、逐项 `#print axioms`，成功后输出 `Axiom audit passed`。
3. `packages`、`replay_files` 填仓库相对路径。`replay` 选择新增 Go 测试，`tests` 列出必须命中的完整测试名。可用 `existing` 正则限定原测试，默认运行包内全部原测试。
4. `mutations` 按字母加从 1 开始的编号排列，数字对应模型的 `Mutation`。每项声明 `rule`、`source`、唯一匹配的替换对 `edits` 以及重放的失败测试和输出正则。原测试有已核实的命中信号时填写对应 `existing`。对照每条性质的正例和负例，检查复验结果和原始日志。

复核点 `10e674e608a9e2f7d39a5fb31087ba8201c7ef3f` 对照 CoreLease 的 `7d78767e` 和其余四项的 `099f593a`。[按 ID 归档和解档](../agent/codex/archive.go)从读取元数据到写入返回持有一次 Use 预留。CoreLease 清单增列该适配器，沿用 ReserveUse、UseDone 和 NoEarlyStop。[停止测试](../agent/codex/archive_stop_test.go)分别阻塞读和写的响应，确认两阶段都拒绝 Stop，成功或失败后均释放占用。[回执测试](../agent/codex/archive_receipt_test.go)单独核对读取超时的未发送证据和写出后结果未知的区别。

[自动恢复](../agent/codex/history.go)发现原生已归档时在 Open 回调中返回失败并释放预留，早于附着、启用回放和派发输入。[普通及回放恢复测试](../agent/codex/archive_test.go)覆盖该分支。成功路径仍按原顺序交接历史和实时事件。上述检查不领取输入、交互回答或中断的执行权，EventStream、Input、InteractionLedger 和 Interrupt 沿用原有判据与边界。

复核点 `3d2f6cf243d0a6b3cc44f220333b19b37860929d` 将独立的 `IsSessionArchived` 查询也纳入 CoreLease 的 ReserveUse 和 UseDone。[查询并发测试](../agent/codex/archive_stop_test.go)在读响应交付前调用 Stop，验证拒绝关闭后仍能取得原结果。该查询只读线程元数据，Input、InteractionLedger 和 Interrupt 的状态转换沿用原判据。

## 2026-12-18 会话状态与中断

复核点 `be397792aada03f6988abf33c9635a2ff91722e9` 删除公共事件、输入和中断回执中的工作身份。Input 与 Interrupt 仍以原生请求帧验证选址、去重和旧响应隔离。回执只比较本次调用结果及接纳证据，T2 对照在等待共享结果时注入错误的取消传播。EventStream 与 InteractionLedger 仍按来源、原生请求及附着范围校验。新增[原生帧测试](../agent/codex/recovery_handoff_internal_test.go)覆盖迟到完成、同 ID 复用及旧附着审批。

## 2026-12-19 后台快照与按需采样

复核点 `d61e4bb41bfabaca52b59e4a6857d03f04b5c0cd`。上一复核点 `7ec70af3` 与主干 `35192076` 的产品代码一致。旧清单在 EventStream 和 InteractionLedger 各报告四处变化，Input 和 Interrupt 各报告三个适配器文件变化。CoreLease 清单中的预留、登记和释放路径均与 `3d2f6cf2` 一致。

`57773cc0` 删除了两端在同一次持有 Session 锁期间读取并立即比较的版本号。[Codex 轮询](../agent/codex/background_terminals.go)在 `terminalOrder` 内取序号，锁外查询，重新持锁后只接纳序号相符的成功列表，并过滤已结束项。明确不支持查询时单独清空。通知和轮询都先持有 `terminalOrder`，再在 `session.mu` 内检查关闭和恢复状态、替换快照，释放内锁后发布。[Claude 后台通知](../agent/claude/background.go)在 Session 锁内归并任务并替换快照。取消先解析凭证，锁外调用 StopTask，写前回调重新持锁解析。[快照](../agent/internal/sessionstatus/background.go)只在上次列表中同键且原生目标相同时复用凭证，清空后同 ID 再现须重新签发。

`c9728280` 和 `6f21daaf` 将[采样](../agent/claude/context_sampling.go)改为启动时初始化生命周期，按需在锁内消耗 pending、登记 inFlight 并传入当时代次。协程复查关闭与代次，锁外以两秒期限请求摘要，结束或跳过时持锁释放占用并重查 pending。模型编辑期间暂停派发。关闭在锁内废弃代次、清 pending 并取消生命周期。[客户端读循环](../client/claude/context_summary.go)在完成等待前将观察与可选原文放入同一 FIFO 记录，已取消的响应可仅保留原文。适配器消费时再次核对代次。

| 场景 | 与模型动作的对应关系 |
|---|---|
| EventStream | [Codex](../agent/codex/checkpoint.go) 将终态引发的快照追加到该帧的业务事件后再投影。轮询独立发布。[Claude](../agent/claude/session.go) 由观察循环投影并发布整批。Stage 从投影后开始，原文仍计入编码预算，Handoff、首错和容量判据沿用。 |
| Input | 后台快照只读前台状态，摘要观察跳过前台状态更新。采样请求独立于提交和注入，Admit、Dispatch 和 Settle 仍以输入占用、原生写入和回执为依据。 |
| InteractionLedger | 后台和用量事件没有可答引用。关闭在同一临界区取走待答登记，锁外结算。采样取消和任务凭证复查均不领取 Slot，也不发布回答结果。 |
| Interrupt | 采样代次和列表序号各自独立。后台停止控制只针对任务，前台目标选择、Attempt 复用、等待者取消和迟到回执仍按原工作代次核对。 |

上述模型沿用原搜索上界、证明、重放和故障对照。模型之外的列表新鲜度与原文字节由[终端测试](../agent/codex/background_terminals_test.go)覆盖，凭证隔离见[快照测试](../agent/internal/sessionstatus/background_test.go)，异常响应后刷新、迟到样本和关闭见[采样测试](../agent/claude/context_sampling_integration_test.go)。

## 独立配置目录复核

合入 #253 后，Interrupt 和 OpenCode 清单改用落地主线 `bd6ee2cc5a6d5e6113c56fb811e423fd428cc243` 作为复核点，承接 `3488abbf60a5df78de4bad7aa1c1fcfcdf04eb1b` 的实时队列复核。Interrupt 保留 Claude 会话身份核验前的原始帧边界。OpenCode 纳入 FIFO 源码、积压结算测试及原有生命周期重放。四份配置源码的摘要仍与 `efdfe228` 一致，配置准备仍在调用方创建会话前完成。两个清单沿用 #253 的性质、重放选择与故障对照。

合入主线后，Interrupt 和 OpenCode 清单以 `f78cdf6657a3b39cd203d1b42eaf7c19477d868b` 为主线复核点。该提交包含 #251 的 ThreadItem 解析和 #252 的模型发现，可从主线追溯两次复核的源码与摘要。两份清单在此基础上各补入下表中属于本场景的两个文件，摘要取自 `efdfe228`。合并树逐项核对了 Interrupt 的 143 个文件和 OpenCode 的 19 个文件。配置准备在调用方启动前显式执行，与运行中的模型查询、消息投影和会话资源释放各自独立。

复核点 `efdfe228fe8af707c3299c4b4fa7e73053872d4b`，对照 `ee14d24285afbac0a07772a13baadfcc8d7ca2ca`。当前仓库缺少原清单复核提交对象；落地提交 `7f39922dee63da0673c84b5b594a9a5851444470` 到对照基点，两场景的已审范围和验证文件无差异。旧清单在四个新增文件处阻断对应场景，未进入模型或重放。

| 新增文件 | 与验证边界的关系 |
|---|---|
| [Claude 配置入口](../client/claude/config_home.go) | 委托 [`claudeconfig.Prepare(DiskOnly)`](../internal/claudeconfig/config.go)，只筛选并写入磁盘配置和凭据。显式准备不触及前台中断目标、Attempt、写门或回执。 |
| [Codex 配置入口](../client/codex/config_home.go) | 委托 [`codexconfig.Prepare(nil)`](../internal/codexconfig/config.go)，复制所选路由、模型目录和文件认证，不改调用进程环境，不进入控制 RPC、Turn 代次或恢复交接。 |
| [OpenCode 配置入口](../client/opencode/config_home.go) | 筛选本地配置及认证，经 [`confighome`](../internal/confighome/files.go) 写入私有目录，失败回滚。调用方显式传入本地启动环境并负责清理；默认 Launch 和远程 Connect 均不隐式准备。不改变 owner、子进程或 control/SSE 资源的获取和释放，也不触及 Session 代次。 |
| [OpenCode JSONC](../client/opencode/config_jsonc.go) | 仅由配置导入调用，在解码前移除注释和尾逗号；不参与原生响应解码、迟到响应接纳或恢复。 |

保留原模型、性质、上界、假设、重放和变异；只登记原扫描目录中的四个文件。委托路径只作源码复核，不把配置筛选、凭据路由、文件系统准备或真实 Agent 行为算入形式验证覆盖。

## 本机安装发现复核

产品复核点 `542af1e217f35e209c606c0df6cb098003bd4b22`，对照落地基线 `5a9db753b71d4fbfaaea2f218ba811981a2f1c96`。原 Input、InteractionLedger 与 Interrupt 复核提交 `d41f3c0a` 在本地不可用；四份旧清单的 76、86、144、21 个源码摘要和文件集合均与落地基线相同。旧清单在 PR #270 的新增发现文件处拒绝通过。在冻结产品提交中，原摘要无变化；Input、InteractionLedger 与 Interrupt 各增列 [Claude](../agent/claude/discovery.go) 和 [Codex](../agent/codex/discovery.go)，OpenCode 增列其[发现入口](../agent/opencode/discovery.go)。

适配器只委托本机路径检查和独立版本子进程，不进入 Core。发现不提交或结算 Input，不登记交互 Slot 或领取回答权，不更新中断代次或 Attempt，不持有 OpenCode 服务 owner、连接、SSE 或 Session。路径信任、程序版本与子进程清理不在这些模型覆盖范围内，另由 SDK 假程序测试。四组模型、证明、重放、故障对照和源码扫描范围均不变。
