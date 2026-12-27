# Codex 补偿命令事件隔离复核

产品复核点 `2aa78d92b1310e7322f8afaac3610650c48ade8e`。比较旧复核点 `3488abbf60a5df78de4bad7aa1c1fcfcdf04eb1b`、主线基点 `47cb8cb54df6c49f917cc9e50fe737262493aee7` 和产品复核点：五份清单的覆盖文件集合相同，旧复核点和基点的摘要都与旧清单一致，产品复核点仅 [checkpoint.go](../agent/codex/checkpoint.go) 的摘要不同。PR #265 首轮的 `TestFormalResults/all` 在源码复核处报告这五项差异，没有运行模型检查。

[补偿投影](../agent/codex/checkpoint.go)只有在同一条保留命令要发出调用和结果时，才用相同的原生字段重新构建结果侧的[命令数据](../agent/codex/tools.go)。此操作发生在发布前，不发 RPC，也不改变事件值、数量、身份或去重。运行中仅发调用的分支、旧轮次仅结算结果的分支不变。

| 场景 | 对应实现与不变式 |
| --- | --- |
| [EventStream](eventstream/README.md) | 补偿批次仍按调用在前、结果在后交给 `publishObserved`，载荷序列化和摘要去重不变。显式回放的 `EnableReplay`、`Stage`、`Handoff` 和故障路径未改，`OrderedPrefix`、`FirstError`、`StageAdmission` 以及原重放仍对应同一边界。 |
| [Input](input/README.md) | 结果投影不调用 `beginSubmit`、`beginInject` 或原生写入，也不生成 Turn 开始、根状态或输入回执证据。`Admit`、`Dispatch`、`Settle` 未动，排他、独立、顺序、可用和注入保留目标判据不变。 |
| [InteractionLedger](interactionledger/README.md) | 工具调用和结果仍不含回答引用；`TryPublishInteractionBatch` 的准入机制、原生请求登记、Slot 领取、派发与结算均不变。投影不新增可领取的请求，`Delivery`、`Isolation`、`Settlement` 及其余回答权判据不变。 |
| [Interrupt](interrupt/README.md) | 已观察命令的 thread/turn/item 匹配、状态和完成结算不变。命令结果不建立中断目标；选择或复用 Attempt、等待者取消、确认未发后的重试、迟到回执和代次隔离仍走原路径。 |
| [SessionRecovery](sessionrecovery/README.md) | `reattach` 仍先核对线程和工作，再执行补偿，之后才在锁内交接附着。取消、关闭、代次隔离、身份与归档校验、回放绑定、租约释放及 `ControlGate`、`NoImplicitInput` 未动。 |

因此只移动五份生产源码复核点并更新对应摘要；不改模型、边界、重放选择、故障对照或门禁。模型不验证两个 Go payload 的引用归属，双向隔离由 [TestCheckpointCommandPayloadIsolation](../agent/codex/checkpoint_internal_test.go) 通过同一 `EventStream.Next` 验证：基点加同一测试在 race 模式 10/10 复现，产品复核点 10/10 通过。未变化的 Background、CoreLease 和 OpenCode 清单在基点和产品复核点的文件集合与摘要也均一致。
