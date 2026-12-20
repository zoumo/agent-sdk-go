# SessionRecovery

该场景验证 Codex 归档读取、线程身份复核、CoreLease 预留、EventStream 回放和恢复代次交接之间的安全性质。模型把恢复压缩为有限状态机，重点对应 `beforeResume`、`afterResume`、`recoverAttachment`、`Core.Open`/`Stop`、`EnableReplay` 以及 observation generation fence。

## 性质

`SingleOwner` 保证每个 native thread 只有一个 owner。`LeaseClean`、`ReleaseOnce` 检查失败、冲突和关闭路径的租约清理。`IdentityBound` 与 `ReplayBound` 检查身份复核后才绑定回放。`ControlGate` 和 `NoImplicitInput` 检查恢复未完成前不接受控制且不隐式写入。`GenerationIsolation` 隔离旧代次迟到事件。`ArchiveGate` 检查 `RequireUnarchived` 门禁。

## 变异

M1 提前回放，M2 删除身份复核，M3 重复释放，M4 绕过恢复期输入门禁，M5 绕过归档门禁，M6 删除代次过滤。TLC 对每个变异搜索最短反例，Go replay 测试通过源码契约断言保持与当前实现绑定。

## 边界与未覆盖

模型不承诺网络分区、WebSocket/stdio 传输顺序、Codex 原生服务持久化或原子性、进程退出回收、调度公平性及持续故障下最终恢复。取消和超时被视为非确定动作。Go replay 使用受控测试对端，不启动真实 Agent，也不创建新录制。
