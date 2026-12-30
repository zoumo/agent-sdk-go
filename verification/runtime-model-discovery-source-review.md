# Core 模型发现源码复核

产品复核点 `7ca799b8a28698d3fc76df425653f69ead8d2aa7`，对照 `ee14d24285afbac0a07772a13baadfcc8d7ca2ca`。原清单在基点全部匹配；候选的 runner 单测在七个场景报告摘要变化。真实入口还报告目录枚举新增的 `models.go`，在源码复核处停止，不是模型反例。CoreLease 旧复核点 `3d2f6cf2` 的对象在本地不可用，以原清单与落地主干基点一致为对照。

[共享入口](../agent/internal/modelcatalog/cache.go)给每个调用（含缓存命中）和实际探测分别做 [Use 预留](../agent/internal/corelease/corelease.go)。外层等待者取消后，已开始的探测仍保留内层占用直到原生操作及清理返回；若 Stop 先获准，迟到探测不能取得资源。缓存锁不跨 Use 或原生调用持有。已无等待者的探测不发布结果；获准停止时清空缓存，之后不能再加入探测。没有新增 Session 登记、核心连接发布或恢复状态。模型仍把请求抽象成既有 `ReserveUse` / `UseDone`，不模拟缓存、新鲜度、提供方条目或进程内部行为。

| 场景 | 对既有性质的影响 |
| --- | --- |
| CoreLease | [Codex 入口](../agent/codex/models.go)在预留内读取 app-server 连接；[释放](../agent/codex/core.go)只在原有关闭前清缓存，原连接与进程释放、Discard 和恢复回调不变。`NoEarlyStop` 覆盖新增 Use 调用，`NoLiveStop`、`ReleaseOnce` 和 `Terminal` 仍成立于原有边界。将 Codex 入口和共享缓存目录纳入源码覆盖。 |
| EventStream | [Claude](../agent/claude/core.go)、[Pi](../agent/pi/core.go)的启动/会话路径仍以原配置、附着和发布处理事件，新增停止回调只清缓存。Pi 的 [RPC 探针](../client/pi/process.go)走无会话持久化分支，正常 Open 仍按原顺序启动读循环、读取状态、核对身份后附着。探针不参加业务流的投影、暂存或交接；`OrderedPrefix`、`FirstError`、`Capacity` 不变。 |
| Input | Codex 模型调用只请求 `model/list`；[Claude 探针](../client/claude/models.go)使用独立控制进程、无 prompt、无业务 Session，不调用前台提交、注入、派发或回执结算。新路径不参与 `Admit`、`Dispatch`、`Settle`。 |
| InteractionLedger | 两个探针不登记根或子请求、不发布回答引用，也不领取或结算 Slot。共享 Codex 连接的响应仍按本次 RPC 关联，不作为 Session 请求证据。 |
| Interrupt | 模型列表的取消只属于调用者或共享探针，不更新工作代次、退休工作或写入 Attempt。Claude 探针清理自己的进程，不停止业务会话。 |
| OpenCode | [模型读取](../agent/opencode/models.go)借用已有 control 客户端，只请求模型清单和默认项；生成代码添加两条模型路由，原 SessionList 请求构造未变。不创建 child、SSE 或 Session owner，也不改代次或迟到 Session 响应处理；[释放回调](../agent/opencode/core.go)清缓存后仍返回原 `releaseConnection` 的结果。 |
| SessionRecovery | Codex 的 Open/Resume、线程身份与元数据核对、回放及附着清理不变；新增 Use 不注册会话，也不引入新的恢复或输入转移。 |
| Background | 受审源码全部匹配，探针不读写任务快照、凭证或采样代次，保留原复核点。 |

[Antigravity 探针](../agent/antigravity/models.go)在 Use 内通过隔离的 ACP 进程取目录，临时原生探测会话不进入 SDK 业务 Session 登记；探针客户端和临时目录在回调内清理。它不改变现有场景的状态转换，也不是这些模型的提供方协议证明。

原目录枚举保留，补录进入其范围的 Codex、Claude、OpenCode 文件；Pi 的 `models.go` 是目录投影，不属于 EventStream 清单。已有模型、Lean 证明、边界、重放选择和变异判据均不变。除 formal 重放外，[共享缓存取消测试](../agent/internal/modelcatalog/cache_test.go)阻塞探测清理，检查最后一个调用者退出后 Stop 仍拒绝；[Codex](../agent/codex/models_test.go)、[Claude](../agent/claude/models_test.go)、[OpenCode](../agent/opencode/models_test.go)、[Pi](../agent/pi/models_test.go)和 [Antigravity](../agent/antigravity/models_test.go)由受控对端另测调用和清理。此记录是源码与验证范围复核，不代替独立评审或人类审批。

## #257 最终模型 ID 校验

产品复核点 `037dc901fe227cfe1c29285366b4538819988a77`，对照 `5a9db753b71d4fbfaaea2f218ba811981a2f1c96`。基点与原 CoreLease 清单一致；产品提交沿用原清单时，检查仅报告共享缓存源码摘要变化。

[共享缓存](../agent/internal/modelcatalog/cache.go)在探测和原生清理返回后、取得缓存锁前，以 [SessionConfig.Validate](../agent/session_config.go) 检查投影后的模型 ID。该校验只读目录值，不领取资源、不调用对端，也不验证目录元数据。失败作为探测错误交给既有的等待者结算路径；缓存发布条件仍要求成功且存在等待者，普通读可继续使用旧快照。原生错误不经过这次校验；被过滤的条目不进入校验范围。

外层和探测的内层 `Use`、取消顺序与原生清理范围不变。若停止获准，外层已无可发布的等待者，迟到校验也不能补发快照；该路径不会登记或注销会话、启动恢复或改变释放回调。`NoEarlyStop`、`NoLiveStop`、`ReleaseOnce` 和 `Terminal` 的转移映射不变，目录内容的有效性由五端离线对端测试验证，不属于 CoreLease 模型。保留源码覆盖范围、模型、Go 重放选择及变异判据。
