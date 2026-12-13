# 复查 CoreLease 停止安全性

按[统一指南](../README.md)准备工具，在 SDK 根目录运行。场景的检查项、故障注入和复核点见 [manifest.toml](manifest.toml)。

```sh
mise run verify:formal:corelease
mise run verify:formal:corelease -- mutations
```

先检查 `run.log` 的提交与本地改动，再查看证据目录中的 `corelease/`。`M0-tlc.log` 必须搜索完毕、队列为空、四条性质和死锁检查通过，并找到七个可达性见证。`lean.log` 须编译并通过 [Audit.lean](Audit.lean) 的类型与传递公理检查，仅允许 `propext`、`Classical.choice`、`Quot.sound`。`M0-replay.log` 是真实 Go 的 [lifecycle_test.go](../../agent/internal/corelease/lifecycle_test.go) 九条重放。

## 性质与范围

判据来自[统一 Agent 设计](../../harness/modules/agent/design.md)的 Core 接口、打开失败的证据、共享连接恢复与等待终态条款。除注明外，函数位于 [corelease.go](../../agent/internal/corelease/corelease.go)。

| 性质 | 代码与后果 | 反例 |
|---|---|---|
| INV-01 `NoEarlyStop` | `reserve`、`Open`、`Use` 和 `agent/codex/core.go` 的 `New` 中 `Discard`。`Stop` 须拒绝未结算操作，否则回调或清理失去资源。 | M1 清理前减计数、M2 结算清零、M3 忽略占用 |
| INV-02 `NoLiveStop` | `Open` 登记与结算同锁，`SessionClosed` 注销。`Stop` 忽略登记会中断存活会话。 | M4 忽略会话 |
| INV-03 `ReleaseOnce` | `Stop` 复用首次结果，释放失败也不能再次释放资源。 | M5 重复 release |
| INV-04 `Terminal` | `Stop`、`Start`、`resourceLocked` 与 `connection.go` 的 `checkShared`、`reconnect`。停止获准后迟到候选不得恢复服务。 | M6 取消发布前的状态检查 |

持锁预留后在锁外执行 Open 或 Use 回调。迟到的 Open 成功时，锁外 Discard 期间仍保留占用，重新加锁后才结算。停止获准、等待恢复结束与释放分步观察。模型独立记录操作、会话、获准停止及释放，允许错误实现走到反例。

[CoreLease.tla](CoreLease.tla) 从已启动的 Core 开始，限两个操作身份、两个会话、两代连接、一次断线恢复、两次停止。合法终点通过 `Done` 自环。可达检查分别覆盖正常释放、清理中拒绝后重试、重复失败、拒绝 Use、拒绝活跃会话、恢复成功和丢弃迟到候选。[CoreLease.lean](CoreLease.lean) 在自然数上证明任意有限事件序列的计数守恒及四条性质。`preserved` 支持 `allTraces`，另查 `refuseBusy`、`admitIdle`、`terminal` 和六个指定的 `witnesses`。

| TLA+ 步骤 | Lean 事件及差异 |
|---|---|
| `ReserveOpen`、`ReserveUse`、`UseDone`、`OpenFailed` | `reserve`、`useDone`、`failed`，不区分预留种类和身份 |
| `Register`、`SessionClosed` | `register`、`close`，以数量代替身份集合 |
| `Disconnect`、`BeginDiscard`、`EndDiscard` | `disconnect`、`discard`、`cleaned`，由事件选择清理，省略代次判断 |
| `RefuseStop`、`AdmitStop`、`RepeatStop`、`Release` | `stop`，通常合并释放，恢复中进入 `stopping`，不区分释放错误和等待者 |
| `CandidateReady`、`RecoveryFailure` | `candidate`、`giveUp`，已取消时由 `candidate` 或 `cancelRecovery` 完成释放 |
| `Done`、启动可用性 | 允许有限序列结束，`start` 不改变状态，终态由 `Admitted` 保持 |

假定互斥区原子、回调按约返回、Discard 返回错误、成功会话身份唯一、计数不溢出。清理结束只指回调返回。未证明 Go 与模型等价、网络或进程行为、调度活性、退避精度或 Go 内存模型。

## 重放与判读

对照 [CoreLease.cfg](CoreLease.cfg) 和每个负例的 `M*-tlc.log`，核对状态数、最短路径和证明缺口。每次只记录首个违反，其他规则按未检查处理。

从零重放只改 Go 的 M1，保持原模型不变。

```sh
mise run verify:formal:corelease -- go-only M1
```

`M1-replay.log` 中，Open 预留、断线、锁外进入 Discard、Stop 获准是最短四步。恢复任务退出后才观察到 `busy Stop=<nil> releases=1`，此时清理仍受屏障阻挡。正常版拒绝并保持零次释放。临时 `go test -overlay` 在子进程结束后失效，`M0-restored.log` 验证撤销。

查看 `summary.tsv` 和 `go.tsv`。只有原包测试通过、TLC 命中指定性质、相同路径在变异 Go 中违反且原版通过才算增量。Lean 见证由人工指定，按整组计时。故障注入只说明检查能力。原版失败时逐步核对真实锁边界，路径不可达则修正模型，可达则报告引入提交、路径及影响。保留证据和原性质，不改产品。

## 同步

按[维护步骤](../README.md#维护复核点)检查 CoreLease 包全部非测试 Go 文件和 [Codex 回调](../../agent/codex/core.go)。全仓追踪 `opening`、`sessions`、`state`、`shared`、`recovery`、`release`、`Discard` 和 `NewShared` 的读写、回调与新增调用者。
