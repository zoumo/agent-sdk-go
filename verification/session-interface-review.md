# Session 接口与原生事件复核

复核产品提交 `30035114def7c8a60ecf7ee96ef4669443bef51d`。在该提交运行旧版 `go test -count=1 ./verification/...`，`TestFormalResults` 在七个场景的源码复核处停止。CoreLease 的文件集合和摘要一致，沿用原复核点。

逐项核对旧清单定义的文件集合和 SHA-256。八份清单都与本轮变更前的 `5b9e90b990a90afcff69c777dfe4a6a91a7fc237` 一致。Input 和 Interrupt 标记的 `d61e4bb4` 是当前仓库缺少对象的原复核点，使用摘要逐文件一致的落地基线 `5b9e90b9` 对照。EventStream、InteractionLedger 和 SessionRecovery 已在主干 #231（`1dded7f8`）复核流丢弃：显式丢弃在流锁内阻止后续暂存，清空队列，并在回放完成前记录 `session_closed`。这是原基点已有的行为和摘要，由 `close_backlog_test.go` 覆盖。相对 `5b9e90b9` 的 manifest 文件集合相同。

OpenCode 原清单以 `f3c5ab66` 为产品复核点，两份同时列入摘要的 `formal_behavior_test.go` 由随后建立该场景的 `17dc63db` 引入。两份重放文件自 T02 基点未变。CoreLease 原复核提交 `3d2f6cf2` 对象也不在本地；清单在原基点及当前提交均匹配，保留该记录。

## 实际变化与覆盖范围

- T02（`2750544e`，集成于 `8638b6f1`）把 `CancelBackground` 从 `Session` 移到可选接口 `BackgroundCanceler`。Claude 接入点仅新增编译断言。其实现仍先持锁解析当前凭证，再在原生 `stop_task` 写入前持锁复查；提交结果与工作终态独立。Codex、Pi、Antigravity、OpenCode 移除只返回 `unsupported` 的占位方法。共享快照只删除该错误构造函数。接口发现改由调用方类型断言，实际快照、凭证与派发逻辑不变。
- T04（`dbb7e676`，集成于 `8f38fe94`）将 `copyContentBlock` 导出为 `CopyContentBlock`。复制分支和权限请求快照逐块复制的调用顺序一致。新增调用发生在 Antigravity 投影层，保存可归属的消息块副本，避免流消费者修改预览。该适配器由成功且可归属的原生 `end_turn` 确认预览，再在 Idle 之前交付完整消息。该路径位于显式历史回放模型的批次入口之前，亦不经过 Codex 或 Claude 的 Slot。独立用例 `TestFinalMessageFromPromptChunks` 和 `TestIncompleteMessageStaysPreview` 核对投影边界。

| 场景 | 核对的实现边界 |
|---|---|
| Background | `Background.Replace/Resolve`、列表代次与采样调度未改变。凭证签发、复查和前台隔离沿用原判据。Claude 的真实定向调用由受控对端测试，其他适配器的能力缺席由各自的会话测试核对。 |
| Input | `StartOrSteer`、`Acceptance`、输入占用与原生写入路径未改变。后台控制不参与 Input 的准入和结算。 |
| Interrupt | `Interrupt` 仍在原生写入边界复查前台目标。独立任务停止不登记前台 Attempt。 |
| InteractionLedger | 拷贝函数的实现不变。权限申请登记、快照、回答权领取、原生派发及关闭结算保持既有锁边界。 |
| EventStream | Codex、Claude 和 Pi 的流绑定未改变。交接仍按投影后的整批、信封字节及首错结算。Antigravity 新的消息投影由其适配器用例验证。 |
| OpenCode | 删除的方法从未派发原生请求。打开、重新附着、回复与关闭沿用原有生命周期。 |
| SessionRecovery | Codex 的归档和身份门禁、租约、代次过滤与回放交接未改变。被移除的停止占位方法未参与恢复。 |

七项继续使用原 TLC 状态空间、性质、Lean 目标、Go 重放和变异失败信号。更新范围限于各清单中上述已复核的文件摘要和产品提交，各场景的文件集合保持一致。
