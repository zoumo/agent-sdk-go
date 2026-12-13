---
name: verify-corelease
description: 修改或检查 CoreLease 的预留、迟到清理、会话登记、停止、共享连接重连或 Codex Discard 时，验证 Stop 安全性并重放反例。
---

# 复查 CoreLease 停止安全性

Sync commit: `a0728c2607967bffff2cf0718b6a35394fc316ef`

在 SDK 根目录按[测试指南](../../../docs/testing.md#check-corelease-stop-safety)准备 mise、Go 1.27.4、Java、Python 3.11+、TLC 2.19 和 Lean 4.34.1。`verification/corelease/install.sh` 固定发布来源及 SHA-256。每次运行保留打印的仓库外证据目录。

```sh
mise run verify:corelease
mise run verify:corelease -- mutations
```

先检查 `run.log` 的提交与本地改动。`M0-tlc.log` 必须搜索完毕、队列为空、四条性质和死锁检查通过，并找到七个可达性见证。`lean.log` 须编译并通过 `Audit.lean` 的类型与传递公理检查，仅允许 `propext`、`Classical.choice`、`Quot.sound`。`M0-replay.log` 是真实 Go 的 `lifecycle_test.go` 重放。任何跳过、未结束搜索、超时、工具错误或缺少证据都不能算通过。

## 性质与范围

判据来自[统一 Agent 设计](../../../harness/modules/agent/design.md)的 Core 接口、打开失败的证据、共享连接恢复与等待终态条款。除注明外，函数位于 `agent/internal/corelease/corelease.go`。

| 性质 | 代码与后果 | 反例 |
|---|---|---|
| INV-01 `NoEarlyStop` | `reserve`、`Open`、`Use` 和 `agent/codex/core.go` 的 `New` 中 `Discard`。`Stop` 须拒绝未结算操作，否则回调或清理失去资源。 | M1 清理前减计数、M2 结算清零、M3 忽略占用 |
| INV-02 `NoLiveStop` | `Open` 登记与结算同锁，`SessionClosed` 注销。`Stop` 忽略登记会中断存活会话。 | M4 忽略会话 |
| INV-03 `ReleaseOnce` | `Stop` 复用首次结果，释放失败也不能再次释放资源。 | M5 重复 release |
| INV-04 `Terminal` | `Stop`、`Start`、`resourceLocked` 与 `connection.go` 的 `checkShared`、`reconnect`。停止获准后迟到候选不得恢复服务。 | M6 取消发布前的状态检查 |

`verification/corelease/CoreLease.tla` 从已启动的 Core 开始，限两个操作身份、两个会话、两代连接、一次断线恢复、两次停止。`CoreLease.lean` 在自然数上证明任意有限事件序列的计数守恒及四条性质。`preserved` 支持 `allTraces`，另查 `refuseBusy`、`admitIdle`、`terminal` 和六个指定的 `witnesses`。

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

每次用 `/statechart` 阅读 TLA+ 结果和 Lean 定理依赖。将 `CoreLease.tla`、`CoreLease.cfg` 复制到仓库外，逐个将副本里的 `Mutation = 0` 替换为对应编号 1 至 6。核对状态数、最短路径、未检查规则和证明缺口。超过绘图上限时保留报告。命令行门禁独立运行，负例的 `M*-tlc.log` 只记录首个违反，其他规则按未检查处理。

从零重放只改 Go 的 M1，保持原模型不变。

```sh
mise run verify:corelease
results=$(mktemp -d)
mise exec -- python3 verification/corelease/mutations.py "$results" M1
mise run verify:corelease
```

`M1-replay.log` 中，Open 预留、断线、锁外进入 Discard、Stop 获准是最短四步。恢复任务退出后才观察到 `busy Stop=<nil> releases=1`，此时清理仍受屏障阻挡。正常版拒绝并保持零次释放。临时 `go test -overlay` 在子进程结束后失效，`M0-restored.log` 验证撤销。

查看 `summary.tsv` 和 `go.tsv`。只有原包测试通过、TLC 命中指定性质、相同路径在变异 Go 中违反且原版通过才算增量。Lean 见证由人工指定，按整组计时。故障注入只说明检查能力。原版失败时逐步核对真实锁边界，路径不可达则修正模型，可达则报告引入提交、路径及影响。保留证据和原性质，不改产品。

## 同步

按 `/maintain-formal-verification-skill` 先运行旧验证。以下 SHA-256 清单覆盖 CoreLease 包全部非测试 Go 文件和 Codex 回调所在文件，浅克隆和 squash 后仍按内容比较。匹配只说明这些文件未变。

```text
703ec07af80ea637ba096faface2a100accb5e61b3400d236c918bc2e22fd8d6  agent/codex/core.go
9a30d2885148ba629a980ddecb08baaaa1b2ccbab95d4471b454879e2b3e7dc1  agent/internal/corelease/connection.go
361cd0ac5e72df7bf124b5b82a92d80f7c5d8d6bfd85e1c24f87d3b31bf20f96  agent/internal/corelease/corelease.go
```

1. 从同步提交到待验提交逐条读 `git log --full-history -p -M` 的提交说明和差异，包括合并、移动、设计、适配器和未提交改动。若 squash 后原提交不可用，从主线找清单一致的落地提交并记录依据。历史不足以确认时报告 `blocked`。
2. 全仓追踪 `opening`、`sessions`、`state`、`shared`、`recovery`、`release`、`Discard` 和 `NewShared` 的读写、回调与新增调用者。区分无影响改动、模型漂移、契约调整和真实缺陷。仅在有明确设计、测试或提交证据时调整性质，记录旧承诺、新承诺和依据。
3. 对齐每个转移、范围和重放后再试正反例。仅在已复核对应产品提交后更新本文件的清单与同步提交，再从两个入口复验。逐项报告 `in sync`、`updated`、`bug` 或 `blocked`。阻塞时保留旧同步点。
