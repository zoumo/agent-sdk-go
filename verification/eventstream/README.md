# 复查显式回放与实时流交接

按[统一指南](../README.md)准备工具，在 SDK 根目录运行。正常检查只需 Go、Git、Java 和固定的 TLC。本场景没有 Lean 证明。

```sh
mise run verify:formal:eventstream
mise run verify:formal:eventstream -- mutations
mise run verify:formal:eventstream -- go-only E3
```

## 契约与观察

依据[历史回放流契约](../../harness/modules/agent/events.md#历史回放流)和 [EventStream.Next](../../agent/event.go)，唯一消费者应读到全部已选历史、一个 `session.replay_completed`，随后按原身份和顺序读到实时事件。完成前失败保留已交付前缀，后续读取稳定返回首错。完成后取消只结束一次等待。

[模型](EventStream.tla)把历史身份记为 `-1`、`-2`，完成标记为 `0`，实时身份按生产者顺序为 `1` 至 `3`。`published` 按原批次记录接纳的输入，`offered` 保留交接前各次尝试的编码权重，包含触发溢出的整批。`seen`、`replies` 和 `canceledAt` 记录消费者的事件、终止结果和取消等待时的交付位置。

| 性质 | 如何判断 | 可达正例 | 负例 |
|---|---|---|---|
| `OrderedPrefix` | 每次交付都是契约序列的前缀，EOF 时须完整相等。一次等待取消只能发生在标记之后，不能引起回放失败。 | 空历史排空、两条历史加满额暂存和交接后发布、取消等待再接收 | E1–E3 |
| `FirstError` | 首次故障时独立冻结已交付前缀和故障身份。此后不得再有事件，两次 `Next` 均与首错比较。 | 已交付一条历史后读取失败，再关闭并重复读取 | E4 |
| `Capacity` | 枚举合法输入重量序列，独立核对是否报告溢出，涵盖两种恰好满额的顺序。 | 两条合计三单位可成功交接，三条各一单位或两条各两单位均稳定返回溢出 | E5、E6 |

## 实现边界

* [replay.go](../../agent/internal/eventstream/replay.go) 的 `EnableReplay` 在任何发布和消费之前完成。`StartOrAdvance` 抽象首次 `Next` 启动读取或后续 `Next` 允许 `emit` 继续。`readReplay` 在锁外读取并通过无缓冲通道传值。`Receive` 后到 `DeliverHistory` 或 `Handoff` 重新持锁之间仍能发生发布、取消、关闭或观察结束。
* [NativeSource.Batch](../../agent/internal/eventenvelope/native.go) 将原生输入投影为零条、一条或多条交付事件，再交给流。模型中的批次是投影后的批次，每条独立原生事件占一个位置。权重含完整信封的 JSON 字节，包括 `native.raw`。
* [eventstream.go](../../agent/internal/eventstream/eventstream.go) 的 `publish` 先调用准备钩子。`Stage` 对应 `stageReplayLive` 在 `Stream.mu` 下检查并暂存整批。条数先检查，JSON 大小在同一临界区逐条累计，任一条超限都会终止回放。模型将批内检查合并，Go 单测覆盖最后一条跨限。
* `Handoff` 在同一临界区将暂存事件推入[实时队列](../../internal/queue/queue.go)、清空暂存并发布完成状态。将成功事件的交付线性化在持锁结算处，锁外记录钩子仍可在 `Next` 返回前暂停。`PublishLive` 按队列接纳顺序建模，`Seal` 代表 `finish` 关闭队列，`Pop` 可继续排空。`WaitLive` 后允许发布与取消竞争。
* `ReadFailure`、`CancelRead`、`Close`、`ObserveEnd` 和溢出进入 `fail`。`SecondFault` 再触发一次不同的关闭或观察结束，`ReadError` 从实现保留的 `cause` 取值。Go 另核对工作协程退出、`BeginClose` 后观察结束、阻塞读取解除及 `Done`。读取器和钩子须配合取消或返回。

每次搜索从已取流、尚未读取开始，允许零至两条历史、最多三条实时事件和一次普通等待取消。暂存限两条、三单位。单条权重为一或二，三条同批必超条数，合并为全一的代表输入。正常排空后或失败重复读取两次后，`End` 允许自环。TLC 保持死锁检查开启。基线为 2,640 个不同状态、三个不变式、六个可达见证，搜索队列清空。

## Go 重放与故障对照

[18 条重放](../../agent/internal/eventstream/formal_eventstream_test.go)使用真实 `Stream`、受控历史回调和合成事件。`Handoff` 在第二条历史交付后阻塞标记生成，再在标记记录回调内发布下一条实时事件，核对完整事件和排空结果。`NativeHandoff` 先暂存带部分映射缺口的原生批次，交接后发布原文附着在业务事件上的批次，核对历史来源、完成标记及两批顺序。`Failure/convert` 将缺少来源证据的记录交给真实 [historyreader.Events](../../agent/internal/historyreader/reader.go)。`Capacity` 按实际 `json.Marshal` 结果用 `native.raw` 填充并复测字节数，单批及跨批达到 1,024 条或 16 MiB，再分别多一条或一个字节。跨限时同时核对整批拒绝、`ReplayDeliveryErr` 和消费者的 `replay_buffer_overflow`。

[清单](manifest.toml)将原测试固定为 `^TestReplay`，编译覆盖隐藏新增文件。每个变体单独应用，结果只适用于该选择。对照证据目录中 `eventstream/E*-tlc.log` 的最短路径和 `E*-replay.log` 的消费结果。

| 变体 | 最短路径与 Go 观察 | 原测试 |
|---|---|---|
| E1 | 单条暂存，启动读取、接收、交接时先交付实时事件，下次才收到标记。 | 命中 |
| E2 | 同样的空历史交接跳过标记，第一次 `Pop` 得到实时事件。`Empty` 在标记钩子发布后续事件，连续两次都读到实时内容。 | 漏检 |
| E3 | 两条同批暂存，倒序写入该批。标记后首次 `Pop` 读到 `live-2`。跨批顺序仍按同一性质检查。 | 漏检 |
| E4 | 实时观察先报错，显式关闭再次失败，首次 `Next` 得到关闭错误。 | 命中 |
| E5 | 一批两条各一单位，恰好满额就拒绝。Go 单批 1,024 条被拒。 | 漏检 |
| E6 | 一批两条合计三单位，恰好满额就拒绝。Go 单批 16 MiB 被拒。 | 漏检 |

`summary.tsv` 和 `go.tsv` 给出逐项判定与耗时。原版、撤销覆盖后的并集均须通过。原测试通过且指定 TLC 性质与 Go 语义信号均命中才算增量。只改 Go 的 `go-only` 做编译覆盖对照，未运行 TLC。实际文件变更由正常入口的源码复核另行阻塞。

复核覆盖流、队列、历史转换、信封与编码、错误分类及三个适配器的回放绑定和释放点。适配器接入点用于提示源码漂移。检查限于显式 `ResumeWithReplay` 的流组件，假设历史选择正确、身份唯一、队列接纳原子、串行消费、正常关闭可完成。未验证原生解析、自动重连补偿、独立 Replay 产品、调度活性、Go 内存模型或模型与 Go 的等价性。
