# Codex 重连命令结果更正：源码复核

产品复核点 `29bba5abdc9cf53706d03b5639bdf8a93e168383` 对照主线 `5a9db753b71d4fbfaaea2f218ba811981a2f1c96`（#265）。旧复核点 `d41f3c0ab0592c22dcbd32325dd6c28bc5ffebc1` 不在本地对象库；五份旧清单的覆盖和摘要与主线基点一致。产品差异仅 [Codex 通知路由](../agent/codex/events.go) 的命令终态分支。

恢复时已知命令的历史终态会清除待完成身份并标记已结算。原路由据此在内容比较前跳过暂存终态。现在只有已进入补偿窗口的同一 thread、turn、item 的命令终态可以越过该拦截，仍由 [publishObserved](../agent/codex/checkpoint.go) 按条目与完整业务载荷比较。命令增量和窗口外命令仍沿用原判断。历史投影与 #265 调用和结果的独立载荷未改。

| 场景 | 复核边界 |
| --- | --- |
| EventStream | [补偿](../agent/codex/checkpoint.go)先发布历史，随后 [finishHandoff](../agent/codex/session_recovery.go) 按队列顺序交付暂存帧。内容相同时仍只保留一次业务结果，可选原文仍由批次投影处理。事件身份、首错、接纳顺序、整批编码计费和显式回放标记不变。 |
| Input | 放行分支进入 `itemCompleted` 的命令结果投影，不提交输入、不触发原生写出、不取得或结算前台 Turn；状态仍由 Turn 和根线程通知推进。 |
| InteractionLedger | 新交付的命令结果无回答引用，沿用原批次接纳路径。不登记、领取或结算交互，不改变 Session 锁或发布回调。 |
| Interrupt | 命令终态只生成工具结果，不更新 Attempt 或退休前台 Turn。同一目标的派发、重用及代次隔离边界不变。 |
| SessionRecovery | 新增对 `events.go` 的显式覆盖，因为其路由在恢复交接中决定已结算命令是否进入内容比较。身份、权限、取消及连接校验均先于或包围交接；窗口限于 `compensate` 已核对的轮次，交接结束后清除。控制门禁、租约和旧代隔离不变。 |

模型、重放选择和变异判据均未改变。模型不覆盖具体命令输出；[公开事件流回归](../agent/codex/checkpoint_internal_test.go)在首屏与分页、有无原生投影四种配置下检查更正顺序、事件身份、同内容与窗口外去重，并以断线前未收到开始帧为对照。#255 未修改：历史终态结算会忘记待完成命令身份，暂存终态的 [toolResult](../agent/codex/tools.go) 若缺少原生来源，名称回退仍可能影响完整载荷比较。
