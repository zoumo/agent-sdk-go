# main 合并后的 formal 源码复核

产品复核点为 `f2def165a544dcecdb5d68e466318461ef9599ef`。该提交把 SDK 分支 `833c067154f18ac28c8fddfcbb3ceaa7e09c1c39` 与 main `d5467a2d23f67e4738d70ec5935c1e923c0186d0` 合并，保留双方产品和合同变更。

本次对照双方既有复核记录，并重新枚举合并树中的八份 `verification/*/manifest.toml`。清单共列出 185 个不同的受审源码文件，文件集合和 SHA-256 全部与合并树匹配。

| 场景 | 合并后的源码边界 |
| --- | --- |
| EventStream | 分支事件投影与 main 缓存用量扩展均保留。后者只增加用量字段，不改变流排序、暂存或字节预算语义。[分支事件复核](native-event-source-review.md) · [缓存用量复核](token-cache-source-review.md) |
| Input | 分支输入与回执边界保留。Claude、Codex 的缓存用量投影不形成新的前台工作证据，准入与结算不变。 |
| InteractionLedger | 分支交互归属与关闭边界保留。用量投影不增加可答引用，不改变 Slot 领取或锁外派发。 |
| Interrupt | 分支工作代次和目标选择保留。缓存用量投影不改变中断目标、Attempt 复用或迟到回执处理。 |

四份清单的 `commit` 记录产品复核点 `f2def165`，`sources` 保持合并树摘要。本轮不修改 TLC 模型、Lean 证明、性质或变异判据。
