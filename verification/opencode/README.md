# OpenCode 生命周期验证

该场景覆盖 `agent/opencode` 和 `client/opencode` 的本地与远程 Session 生命周期。模型表达 owner、child/control/SSE 资源、Session generation、断线恢复、迟到 response 与关闭释放。

`Mutation` 逐项模拟重复启动、启动取消泄漏、错误 transport 复用、迟到 response 接纳、local/remote transport 混用和关闭泄漏。Go replay 绑定当前实现中的启动、取消、断流、恢复、迟到响应和关闭契约。

验证保持 offline，Go 测试使用当前 synthetic peer 体系，不启动真实 OpenCode，也不生成新录制。OpenCode 当前没有自动重连，断线后的恢复只表示显式 Resume 或终止路径。

共享 SSE reader 按归属写入各 Session 的动态 FIFO。断线时，`finishRead` 用连接错误关闭各 Session 的队列，观察循环排空已接纳前缀后报告原错误。显式关闭和附着失败释放未交接的入站数据。

生命周期模型不枚举事件积压大小。Go 重放要求 [TestInboundQueueDrainsOnDisconnectAndAbortsOnClose](../../agent/opencode/settlement_test.go) 的断线和关闭两个分支都通过，分别核对有序排空与错误传播、显式关闭与队列释放。`TestResumeMergesBufferedEvents`、`TestSlowConsumerIsolated` 和 `TestBacklogSettlesAdmittedRequests` 另行检查跨阈值交付、隔离与结算。

## 模型目录位置复核

复核点 `575e3073fa6715a11cac4798406a41b037899f1b`。旧复核提交 `3488abbf60a5df78de4bad7aa1c1fcfcdf04eb1b` 的对象不可用，以源文件清单全部匹配的主线 `47cb8cb54df6c49f917cc9e50fe737262493aee7` 对照。清单内只有原生和统一层的两个 `models.go` 改动，文件覆盖范围不变。

[原生组合读取](../../client/opencode/models.go)仍在现有 control 客户端依次发出相同的 GET 请求，目录不一致时只把结果判为协议错误，不创建、切换或关闭 child、control、SSE 或 Session。它不经过附着、恢复、事件分发或 Session 回执路径；请求目录比较与 `LateResponseIsolated` 的 Session 代次比较是两件事。owner、资源数、local/remote transport 和关闭释放的模型动作均不变，六条不变量及可达检查、重放和变异判据沿用。

[适配器](../../agent/opencode/models.go)仍在[共享目录探测](../../agent/internal/modelcatalog/cache.go)的同一次内层 `Use` 完成两个请求；响应体清理后才返回，成功、错位或取消均经同一释放路径归还预留。CoreLease 的 `ReserveUse` / `UseDone` 与 `NoEarlyStop` 判据不变。目录身份、冷查重试和失败刷新保留旧快照是模型范围外的结果合同，由[受控 HTTP 回归](../../agent/opencode/models_test.go)直接检查。
