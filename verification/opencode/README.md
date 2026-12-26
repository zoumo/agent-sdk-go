# OpenCode 生命周期验证

该场景覆盖 `agent/opencode` 和 `client/opencode` 的本地与远程 Session 生命周期。模型表达 owner、child/control/SSE 资源、Session generation、断线恢复、迟到 response 与关闭释放。

`Mutation` 逐项模拟重复启动、启动取消泄漏、错误 transport 复用、迟到 response 接纳、local/remote transport 混用和关闭泄漏。Go replay 绑定当前实现中的启动、取消、断流、恢复、迟到响应和关闭契约。

验证保持 offline，Go 测试使用当前 synthetic peer 体系，不启动真实 OpenCode，也不生成新录制。OpenCode 当前没有自动重连，断线后的恢复只表示显式 Resume 或终止路径。

共享 SSE reader 按归属写入各 Session 的动态 FIFO。断线时，`finishRead` 用连接错误关闭各 Session 的队列，观察循环排空已接纳前缀后报告原错误。显式关闭和附着失败释放未交接的入站数据。

生命周期模型不枚举事件积压大小。Go 重放要求 [TestInboundQueueDrainsOnDisconnectAndAbortsOnClose](../../agent/opencode/settlement_test.go) 的断线和关闭两个分支都通过，分别核对有序排空与错误传播、显式关闭与队列释放。`TestResumeMergesBufferedEvents`、`TestSlowConsumerIsolated` 和 `TestBacklogSettlesAdmittedRequests` 另行检查跨阈值交付、隔离与结算。
