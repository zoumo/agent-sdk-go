# 缓存 token 用量源码复核

产品复核点为 `a5107585a2b84286ae39a2a6c90fa1f282ed1d0f`。对照主干 `5b9e90b990a90afcff69c777dfe4a6a91a7fc237`，各场景清单中的受控文件逐项匹配旧摘要。生产改动来自 `c3f5ca84`，后续提交仅恢复 Claude 测试原名。旧清单运行 `TestFormalResults` 时在摘要检查处停止，未形成模型反例。

| 场景 | 复核结果 |
|---|---|
| EventStream | [Codex](../agent/codex/events.go) 仍按相同身份校验生成单个用量事件或映射缺口。同一组总数合法时才添加可选缓存读写。[载荷](../agent/payloads.go)、[解码](../agent/payload_json.go)和[校验](../agent/payload_validation.go)仅扩展用量分支，已知零与缺失有别。Stage、Handoff、首错和条数上界不变。[暂存](../agent/internal/eventstream/replay.go)仍对完整信封编码计费，新增字段的字节已经计入原上界。 |
| Input | [Claude](../agent/claude/result_usage.go) 继续用原先四项存在且非负的条件生成 turn total，以同一条件聚合 modelUsage。Codex 对 context 和 total 仍各自检查原 totalTokens。两条用量投影均不新增前台工作证据，不变更输入占用、原生写入门或回执结算。 |
| InteractionLedger | Codex、Claude 的用量投影仍不产出可答引用，不承担请求登记、流接纳后的可答标记、Slot 领取、锁外派发或关闭权。共享载荷仅扩展用量类型，不改交互载荷。 |
| Interrupt | 两个适配器仍按既有工作代次、目标和 Attempt 选择或复用中断。用量投影不变更工作代次，不改变原生控制回执、迟到回执和等待者取消。 |

CoreLease、Background、OpenCode 和 SessionRecovery 清单均无受控源码变化，保留各自复核点。四份更新清单只改变 `commit` 与上述文件摘要，模型、证明、搜索范围、覆盖范围、重放和故障对照均不变。

[事件测试](../agent/event_test.go)核对缓存字段和拒绝非法计数。[Codex 投影测试](../agent/codex/token_usage_internal_test.go)与 [Claude 结算测试](../agent/claude/session_internal_test.go)覆盖两条适配器路径。形式化范围仍是既有流交接、输入、中断和交互结算，不涵盖原生 token 算术或跨仓累计。
