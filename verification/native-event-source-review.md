# 原生事件合并后的形式化验证复核

## 统一事件解码

从 `418ae672` 到 `84669b936b6df813eaf4aa9a7cdfa60083a041ff`，EventStream 清单内只有 `agent/event_json.go` 变化。旧清单的 `TestFormalResults/selected` 在该文件摘要检查处停止。[原生事件合同](../harness/modules/agent/events.md#原生事件)改为按统一事件规则解码字段，取消重复成员和大小写的专门检查。[信封测试](../agent/native_event_test.go)验证扩展字段、数值精度、数组顺序和有效 Unicode，并检查含重复成员和孤立代理项的原文之后仍能读取业务事件。

变化限于 `Event.UnmarshalJSON` 和载荷解码。实时批次仍由 `Stream.Publish` 交付，[历史交接暂存](../agent/internal/eventstream/replay.go)仍通过 `json.Marshal` 按完整信封计费。顺序、首错和容量判据、模型、重放与变异用例保持不变。

## 第三次发布复审修复

产品复核点为 `418ae6724172fba184c3667337edc78f9e4abb3a`，包含严格解码（`705d7cb9`、`d65f3319`）和 ACP 控制观察接纳（`61a51dea`、`418ae672`）。从上一轮集成点 `5ae4b680` 核对生产文件及调用边界。旧清单运行 `TestFormalResults` 和 `verify:formal` 时，EventStream 和 InteractionLedger 在源码摘要检查处停止。CoreLease、Input 和 Interrupt 通过正常入口。

| 场景 | 源码与模型对应 |
|---|---|
| EventStream | 严格字段检查仅进入 `Event.UnmarshalJSON`。投影完成后的整批暂存仍调用 `json.Marshal`，按含 `native.raw` 的完整信封计费。交接顺序、容量和首错判据继续适用。更新 `agent/event_json.go` 和 `agent/content.go` 的摘要。 |
| InteractionLedger | 共享的 `agent/content.go` 移除了仅供旧 Native 解码使用的辅助函数。交互值解码、回答权领取、派发、回执及关闭发布路径沿用原实现。只更新该文件的摘要。 |
| CoreLease | ACP 的控制帧分类和积压计数发生在原生客户端。共享租约和已核对的 Codex 登记、丢弃和释放路径沿用原复核点。 |
| Input | ACP 启动、配置和 Prompt 回执在 ACP 原生客户端内处理。模型覆盖的 Codex 和 Claude 输入写入门、占用和前台工作证据沿用原复核点。 |
| Interrupt | ACP 请求取消的匹配和去重发生在 ACP 原生客户端。模型覆盖的 Codex 和 Claude 中断目标、Attempt 和结算路径沿用原复核点。 |

ACP 入站分派和事件交付各提供一个额外控制位置，仍按原始帧长度共用各自的字节预算。它们位于 EventStream 的投影后批次和 InteractionLedger 的 Codex、Claude 交互模型之外。[ACP 启动测试](../agent/antigravity/native_startup_test.go)覆盖单槽下更新先于附着回复，[ACP 传输测试](../client/antigravity/transport_test.go)覆盖待答权限匹配取消、配置回执和字节边界。[原生信封测试](../agent/native_event_test.go)覆盖拒绝重复字段及大小写别名，以及 `native.raw` 内部重复成员的保真。五项模型、Lean 目标、重放及故障判据继续适用。

## 第二轮复审修复

产品复核点为 `a06c57ce47dd32a2c4c57f578c67d995daa52b28`，包含 ACP 启动和未知更新（`a06c57ce`）、Claude 取消结算和时间投影（`9cf81600`）、Pi 增量坐标（`efa31a6d`）。在该提交用旧清单运行 `TestFormalResults` 和 `verify:formal`，EventStream、Input、InteractionLedger、Interrupt 均报告源码漂移。CoreLease 的源码、TLC、Lean 和 Go 重放通过。

| 场景 | 本轮源码与模型对应 |
|---|---|
| CoreLease | 模型跟踪共享租约和 Codex Core 的登记、丢弃及释放。ACP 在 `leases.Open` 的打开回调内分段读取启动回复，失败仍由该回调关闭客户端。正常的观察循环仍在成功登记后启动。共享租约和 Codex 接入点沿用原复核点。 |
| EventStream | Claude 读循环先从待答表领取回复，再把成功的模型变更观察写入原生 FIFO，最后给调用方送回结算。调用方先移除待答项时，迟到的回复仅按普通控制回复处理。观察成功入队时，适配器仍在同一批内发布 `unknown` 用量及可选原文。原生时间转为 UTC 后越过 RFC3339 年界时，使用可编码的原偏移保留同一时刻。Pi 从解码中区分显式 `0` 与缺失或 `null`，后两种仍交付块 0 的增量，开启原文时以 `unsupported` 开头。模型从已投影批次开始，`Stage` 仍计整批条数和完整 JSON 字节，`Handoff` 和首错判据继续适用。清单补列 Pi 的坐标字段定义和 Claude 的 elicitation 缺口分支。 |
| Input | `settleOnRead` 只为带回调的 `set_model` 启用。该回调和用量失效只改采样状态，沿观察分支跳过前台状态投影。输入写入门、占用与未知回执，以及解除占用所需的 Idle / Running 证据仍对应原动作。 |
| InteractionLedger | Claude 的 elicitation 完成通知仍按服务器和请求 ID 匹配已登记的交互，再沿原路径发布关闭。兜底分支把原有缺口信封直接返回给流，去掉恒为 nil 的错误值。模型回执的待答表是出站控制请求表，原生权限登记及统一 Slot 的领取、锁外派发、结算和关闭发布权沿原路径。 |
| Interrupt | 中断请求从同一个原生待答表取回对应回执。`settleOnRead` 对中断为 false，写入门的目标复查、Attempt 登记和等待取消走原路径。读循环仍按请求 ID 领取回执，模型变更观察与时间兜底均不提供前台工作证据。 |

ACP 的启动前缀逐次在现有原生帧和字节预算内接纳。适配器读到并投影当前匹配回复后才派发下一项启动 RPC。显式关闭原文时跳过该启动读取步骤。未知实时更新保留帧与会话身份，仅解析其类型标签，已知更新和独立历史读取沿用原解码。ACP 的启动预算与解析位于这五项模型的覆盖范围外，由[受控启动测试](../agent/antigravity/native_startup_test.go)核对。

[Claude 回执与取消测试](../agent/claude/sampling_native_integration_test.go)在双开关下覆盖读循环先结算、调用方先退出，以及取消已触发但读循环先拿到待答项。[Claude Open 和 Resume 测试](../agent/claude/native_events_integration_test.go)覆盖年界原文与后续帧。[Pi 增量测试](../agent/pi/native_events_test.go)核对文本和思考增量的显式零值、缺失、null、后继帧和缺口计数。现有模型、Lean 目标和 Go 重放继续核对各自性质。适配器测试覆盖模型之前的解析和投影。Claude 的真实 CLI 助手帧断言纳入编译检查，运行结果留待单独验收。MASS 订阅和持久化由跨仓验收覆盖。

## 发布复审修复

本轮产品复核点为 `c809535dfde471d6ce61417d1368c9426d3cd5f1`，包含 ACP 会话归属与缺口修复 `c151969c`、Claude 诊断预算与采样顺序修复 `c809535d`、原生对象校验修复 `0a61ca4e`。以旧清单运行 `TestFormalResults` 和正常入口，EventStream、Input、InteractionLedger、Interrupt 在源码检查处报告漂移，CoreLease 的源码、TLC、Lean 和重放均通过。

| 场景 | 本轮源码与模型对应 |
|---|---|
| CoreLease | 本轮未改动租约包或 Codex Core。登记、使用、丢弃及停止仍走原动作，沿用已通过复验的复核点。 |
| EventStream | 新的 Claude `set_model` 准入回调随请求登记。读循环在返回匹配的成功回执前将观察记录纳入原生 FIFO，适配器消费该记录并把 `unknown` 用量和可选原文一次投影入流。过期采样仍为 `consumed`，当前无合法读数的成功采样产生 `unsupported`。身份确认前的业务与观察预算在原生 FIFO 接纳时计算，先于模型的 `Stage`。合法对象前仅跳过 JSON 允许的空白，尾部由 `json.Valid` 校验。已接纳原文仍计入完整事件编码。模型从投影完的批次开始，交接、首错、条数和字节判据沿用。清单新增适配器和原生客户端的 `session_config.go`，涵盖配置写入到观察入队的入口。 |
| Input | Claude 的采样代次和模型变更计数仅用于调度上下文样本。转换分支不进入 `updateState`，写入时仍只为原有只读观察跳过业务写入跟踪。输入占用、回执和前台 Idle / Running 证据沿用原入口。 |
| InteractionLedger | Claude 观察记录与权限记录同队列交付，单独计算启动预算。模型变更的回执争用只结算采样计数。原生权限登记、流接纳后标记可答、Slot 占用及结算保持相同的锁边界。 |
| Interrupt | Claude 新增的回执观察仅在 `set_model` 携带准入回调时登记。中断仍在原写入门检查目标与 Attempt，经原 waiter 返回控制回执。观察 FIFO 的新分支不参与目标或工作代次更新。 |

Antigravity ACP 不提供 `ResumeWithReplay`，其接收和归属判定位于这五项模型之外。首个成功附着响应由读循环按线序观察，适配器按当前身份过滤附着响应及重复帧。匹配的外来 Prompt 回执继续结算请求，其原文在投影前清除。无关联且缺少名称的工具更新报告映射缺口。离线证据见 [Antigravity Open、Resume 与工具缺口](../agent/antigravity/native_events_test.go) 和 [Prompt 线序](../agent/antigravity/session_test.go)。

Claude 的[启动暂存入口](../agent/claude/native_events_integration_test.go)和[客户端容量测试](../client/claude/session_native_regression_test.go)分别检查双开关下的 FIFO 业务交付与容量边界。[采样与模型变更测试](../agent/claude/sampling_native_integration_test.go)覆盖同源用量、失效样本、取消、重入和映射缺口诊断。[对象校验测试](../agent/native_event_test.go)直接比较校验与编码行为。现有 EventStream 重放继续覆盖投影批次的交接及原文字节预算。本轮沿用五项模型、证明、重放和变异判据。

## 首次原生事件集成复核

集成复核点 `70d1cd52` 相对 `5c088ece` 的唯一生产代码变化是 Claude `acceptLiveFrameLocked` 用德摩根定律展开拒绝条件。关闭原文时仍只为启用缺口观察的 `LiveUnmapped` 保留诊断。EventStream、Input、InteractionLedger 和 Interrupt 的动作与判据不变，四份清单记录该复核点。CoreLease 未引用此文件。

产品复核点 `5c088ece956198a17f354ccce6c45c26767e66fc`。在 #218 的 `27042a55` 上复现 `TestFormalResults` 失败。合入主干 #217（`9ef8cf79`）及 Claude、Antigravity 修复后，旧清单在五项场景仍报告源码漂移。两版均在运行模型、审计和 Go 重放之前被源码检查拦截。

主干 #217 已纳入前后台拆分、重连时的后台 Terminal 核对，以及 Claude 提交未返回时的有效 Idle。四项旧清单的 `24cf3c47` 来自 squash 前的产品提交。其生产文件与 `9ef8cf79` 一致，旧摘要与旧复核点逐文件相符。先前的模型和回放证据见[主干复核记录](session-background-work-review.md)。当前集成 `1ce953b5` 和 `1f62c4c4` 保留了 Input 的 I6、I7 及其可达检查和 Go 重放。

| 场景 | 实现与模型对应 |
|---|---|
| CoreLease | 从 `a0728c26` 核对 CoreLease 目录和 Codex Core。`attachSession` 在原回调内向构造器传入开关。租约仍在打开回调外登记，失败候选仍走原释放路径。资源接管、使用、丢弃和释放动作继续对应 TLC 与 Lean。 |
| EventStream | 适配器先生成原生和业务事件的整批，再沿原 `TryPublishInteractionBatch` 进入 `stageReplayLive` 或实时队列。Codex 重叠去重后的原文、后台终态快照和 Claude 采样响应都在投影时处理，合成历史补偿没有实时原文。Claude 将身份确认之前的原生暂存移到客户端，成功后仍通过绑定好的流交付。TLC 从投影完的批次开始，原有条数和编码权重覆盖原生事件增加的一条记录及额外字节。新增真实投影的交接重放，并在现有字节边界测试中用 `native.raw` 填充编码。通过临时 Go overlay 从计量中移除 `Native` 后，`BytesOver` 检出多一字节的批次被错误接纳。 |
| Input | Codex 的 `turnStarted` 和 `turnCompleted` 保留证据更新，去掉附在 Meta 的原文。后台 Terminal 快照仍只读取前台状态。Claude 新增帧类型从同一观察队列进入适配器，其中采样和诊断记录不更新前台 epoch。原来的锁内占用、原生派发、未知回执与有效 Idle / Running 证据仍对应 `Input` 的动作。 |
| InteractionLedger | 原生权限请求仍由原生客户端登记，适配器持锁登记统一引用，流接纳后才标记可答。原文和缺口只影响输出批次。回复路径仍在 Session 锁内领取、锁外派发，取走登记后等待原 Slot 结算。Codex 的回答和原生确认可分别取得关闭发布权，已有 Go 重放核对两种顺序及仅一次关闭。Lean 和 TLC 的结算投影只记录统一关闭结果。 |
| Interrupt | Codex 确认活动 Turn、同 Turn 恢复、有效 Idle 撤销及同代复用走原入口。Claude 仍使用写入门的准入回调，锁内复查目标及 Attempt。控制响应附加观察记录后仍经原 waiter 返回，观察记录不写前台目标。TLC 的接收、响应和结算动作与 Lean 的回执折叠仍覆盖原中断判据。 |

复核包含 `9d259b12` 至 `27042a55` 的四端投影、`9ef8cf79` 的主干变更、两次集成及随后合入的 `eb61e2c0`、`e1807253`。EventStream 清单纳入共享信封构造、Claude 原生暂存及采样发布入口。InteractionLedger 清单纳入原文投影及请求事件复制。原有模型、搜索上界、证明目标和故障判据继续适用。 Codex 的原测试与重放共用结算断言，辅助定义留在原测试文件中，使变异对照隐藏重放时原测试仍可编译。

Claude 原生启动暂存是统一回放暂存之前的独立队列，使用各自的帧预算，由 Claude 启动容量和失败测试核对。Codex 后台列表新鲜度、取消授权及跨 Turn 归并仍由适配器测试核对。Pi 和 Antigravity 的会话归属、原生交付及交互路径由各自离线对端测试核对，Input、InteractionLedger 和 Interrupt 的适配器模型仍以 Codex 和 Claude 为范围。
