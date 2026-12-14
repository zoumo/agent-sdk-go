# 原生事件合并后的形式化验证复核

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
