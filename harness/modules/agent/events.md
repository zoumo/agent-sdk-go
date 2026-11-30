---
type: Contract
title: 统一实时事件
description: 定义单 Session 实时流的交付、终止、事件身份、内容与工具语义。
status: stable
---

# 统一实时事件

调用方在 [Core.Open 或 Core.Resume](design.md#core-接口) 成功后取得该 Session 的实时流。事件说明观察到了什么，输入和回答的回执分别说明原生操作接纳到了哪一步。

## 事件流与统一事件

`EventStream.Next` 由唯一消费者串行调用。[事件流接口](../../../agent/event.go)

- 每个 Session 只有一条事件流和一个消费者。重复调用 `Events()` 返回错误，
  不创建第二条队列、第二个原生订阅或第二个回答权。
- `Events()` 不能启动 Agent，也不能改变原生执行。Session 打开后、调用
  `Events()` 前到达的早期事实必须按原顺序保留在有界原生/身份暂存中，之后从
  同一流交付，不能丢弃或补造。
- 读取等待取消只结束本次等待，不取消 Agent 工作，也不关闭 Session。
- 正常关闭在已接纳事件排空后返回 `io.EOF`；异常终止返回稳定错误，并可继续
  通过 `Done`/`Err` 读取。终止后不自动重连或补历史。
- 统一层只有单 Session 流。多个 Session 的公平汇聚由 MASS Runtime 完成，
  SDK 不提供广播。

![Agent SDK 会话时序图，涵盖首次取流、早到事件、复用现有句柄和终止后重新附着](../../../agent/docs/assets/session-events-sequence.svg)

如果同一 Core 连接上的 thread 已有所有者，Codex 会在发出原生请求前拒绝重复恢复。
Claude 为 `Resume` 启动新进程，恢复结果由原生 Claude CLI 决定。

### Session 附着、关闭与原因稳定性

每个 adapter Session 构造一个 `eventstream.Stream`。原生观察循环由 adapter
启动并负责接收、转换、事件信封和错误映射；转换结果通过 `Publish` 入队，
循环退出时调用 `ObservationEnded(cause)`。共享模块不解析原生数据，也不查询
或结算交互引用。

`Claim` 只允许一次，且不启动原生观察。自然终止发生在首次取流之前时，已经
接纳的事实仍可通过该次 claim 排空；显式 `Close` 一旦开始，后续 claim 返回
`session_closed`。已取得的 reader 保持排空能力。

显式 `Close` 与自然 `ObservationEnded` 竞争同一条清理路径：

1. 首次关闭入口标记 closing，并同步调用一次 `BeginClose`。adapter 在该 hook
   中禁止新的操作并快照未结算交互；此时不发布这些交互的关闭事件。
2. 清理路径调用一次 `CloseNative`，缓存其返回值。adapter 负责停止原生附着或
   Session 自有进程，使观察循环可以退出；不关闭 Core 的共享连接或其他 Session。
3. 等待 `ObservationEnded`，保证观察循环不再调用 `Publish`。自然终止先到时，
   该信号可以早于 `BeginClose` 和 `CloseNative`；显式关闭先到时，清理路径等待
   adapter 报告观察结束，不能由调用方 context 取消跳过此等待。
4. 保留第一次 `ObservationEnded` 提供的非 nil cause。该 cause 为 nil 时，
   才调用 `FinalCause` 从已完成清理的原生状态取得 fallback，并在生成关闭事件
   前固定最终 cause。后续 Close 或 ObservationEnded 不能覆盖它。
5. 调用一次 `CloseEvents`。adapter 按自身原生权威规则结算步骤 1 的快照并生成
   有序关闭事件；共享模块通过 `Publish` 将该批事件追加到已接纳事实之后。
6. 用最终 cause 关闭 event queue。reader 排空后，nil cause 对应 `io.EOF`，
   非 nil cause 对应同一稳定错误；queue close 后不再接受事件。
7. 调用一次 `Release`，从 `corelease` 移除该 Session lease。
8. 关闭 `Done`。观察到 Done 后，`Err` 与 queue 的最终 cause 一致，且该 Session
   不再阻止 `Core.Stop`。事件消费者是否已经排空不影响 lease 释放。

`Session.Close` 等待上述路径完成，重复调用返回同一个 `CloseNative` 清理结果；
该结果与观察终止 cause 分开保存。清理错误不覆盖已确定的观察原因。
`Err` 在 Done 之前可能尚未完成 fallback，调用方须在 Done 后读取稳定最终值。
即使显式关闭与自然终止同时到达，native cleanup、关闭事件、queue close、
lease release 和 Done 都只执行一次。

### 事件信封

[事件信封与校验](../../../agent/event.go)

规则：

- `EventID` 在 adapter 创建统一事件时生成一次，格式为 UUID 字符串。它只标识
  唯一性，不表示顺序，也不能替代 MASS 的历史游标。
- `Time` 优先使用原生事件时间；缺失时由 adapter 生成 UTC 时间。MASS 接收后
  不得替换。
- `SessionID` 是已确认的原生主身份。适配器不能返回无法与事件核对身份的 Session。
- `ItemID` 用于消息、思考和工具等条目事件；会话级通知不虚构 itemId。
- `Payload` 的类型唯一决定 `Event.Type()`，不能任意组合 type 与 payload。
- `Meta` 是可 JSON 编码的 `map[string]any`，保留 adapter 来源、原生 raw、父子
  身份和诊断扩展；不得放凭据、恢复材料或不可编码值。
- 同一 Session 内的已接纳事件保持原生接收顺序。不同 Session 不定义全局顺序。
- 统一层不提供 `Persistent()`、replay、seq 或 Store 规则。

评测和迁移比较时可以忽略随机 `EventID`，但必须比较类型、payload、身份、来源、
未知数据和顺序；不能忽略影响历史或回答权限的字段。

### 事件与 payload

[事件类型](../../../agent/event.go) · [Payload 源码](../../../agent/payloads.go) · [工具分类源码](../../../agent/tool.go)

`agent.Event` 使用 SDK 自己的信封。MASS 消费统一 payload 时为其补充应用侧字段。

每个具体 payload 在所属包内实现固定的 `eventType()`；外部包不能扩展 payload
联合。`user.message`、`agent.message`、`agent.thinking`、`agent.tool_call` 和
`agent.tool_result` 是 MASS 可能持久化的完整事实；SDK 只提供事实，不决定
MASS 是否持久化。

`session.unsupported_native_event` 记录无法映射的实时原生事件。Payload 包含
`agentType` 和完整原生 JSON 对象 `raw`。对象保留未知字段、显式 `null` 和数字精度。
诊断事件发布后，adapter 继续消费原生事件流。

`*_chunk` 只追加，不是累计快照。adapter 不跨事件拼接完整历史，也不用结束后
补造完整消息。工具调用和结果共享 `itemId`，但事件身份不同。完整消息与 chunk
使用相同的 item/message 身份。工具分块不携带完整工具身份，具体例外见
[工具身份、Provider 与 Kind](#工具身份provider-与-kind)。

### 工具身份、Provider 与 Kind

公开 JSON 的工具身份由 `(provider, toolName)` 组成；`kind` 是 SDK 附加的
跨 Agent 动作分类，只用于展示、统计和粗粒度路由提示，不参与权限判断，也不
证明不同 provider 的工具执行行为等价。对应的 Go 字段是 `Provider`、
`ToolName` 和 `Kind`。

`toolName` 必须非空，表示 provider 最具体的原生工具标识，不是跨 provider
规范化的 leaf name。选择顺序固定为：

1. provider 原生显式 `tool` 或 `name` 字段；
2. 可确定的一一对应原生枚举映射；
3. 原生 item type fallback。

只有第 3 种情况使用 fallback。fallback 必须保留原生大小写和拼写，不能把它
描述成模型工具名。Claude 的 `mcp__...` 名称原样保留，不从字符串中剥离 server。

`provider` 表示工具提供方，接受且只接受以下四种形式：

| 值 | 语义 |
|---|---|
| `agent` | Agent runtime 自带的工具 |
| `dynamic` | 应用侧或 runtime 动态注册的工具 |
| `mcp` | 确定是 MCP，但 server 无法可靠确定 |
| `mcp:<server>` | MCP 且 server 已知 |

`mcp:` 非法；`<server>` 必须非空，并保留 `mcp:` 后的全部内容，允许继续
包含 `:`，不得截断或重建。`agent`、`dynamic` 和 `mcp` 是完整值，不能带后缀。
其他 provider 值均非法。新事件必须有非空 `provider`；不增加独立的
`server`、`tool`、`action` 或 `type` payload 字段。MCP 的结构化 server
定位放在 `provider`，而 `toolName` 仍保留 provider 原文。

`kind` 使用 ACP 的取值：

| `kind` | 语义 |
|---|---|
| `read` | 读取文件或数据 |
| `edit` | 修改文件或内容 |
| `delete` | 删除文件或数据 |
| `move` | 移动或重命名 |
| `search` | 搜索信息 |
| `execute` | 运行命令或代码 |
| `think` | 内部推理或规划 |
| `fetch` | 获取外部数据 |
| `switch_mode` | 切换 Session 的 mode 配置 |
| `other` | 其他或无法分类的工具，作为默认值 |

`kind` 只描述动作，不描述资源范围。当前不把 `read`/`edit` 改成
`fs.read`/`fs.write`，也不把 `search` 拆成本地检索和网络检索：

| 工具 | `kind` | 资源范围（仅用于说明，不进入 payload） |
|---|---|---|
| `Grep`、`Glob` | `search` | 本地 |
| `WebSearch` | `search` | 网络 |
| `WebFetch` | `fetch` | 网络 |

`read` 和 `edit` 沿用 ACP 的广义定义：前者表示读取文件或数据，后者表示修改
文件或内容；`fs.*` 会把这些动作错误地限制为文件系统操作。

`search` 表示搜索信息；本地和网络的区别由 `toolName` 或未来单独的 scope
维度表达，不改变 `kind`。`fetch` 表示获取已知外部数据，不能和 `search`
混用。当前没有 scope 字段；如果以后需要做本地/网络权限或路由，再设计独立
的正交字段。

`delete` 和 `move` 当前没有稳定的 Codex/Claude 工具映射；不得从 patch 内容、
命令文本或工具参数推断。`switch_mode` 只用于明确切换 session mode 的工具。

`kind` 按工具本身分类，不解析命令的 `commandActions`、MCP 参数或工具输出。
call 和 result 各自独立要求完整的 `(provider, toolName)` 身份和 `kind`；核心
不从前一事件补造缺失字段。adapter 在观察到 call 时保存身份和分类，result
复制 `provider`、`toolName`、`kind` 而不重新解析原生输出。adapter 测试必须
证明 call/result 的这三个字段相等；其中只有前两个组成工具身份。

#### 工具分块例外

`agent.tool_call_chunk` 是工具事件的身份例外。它的 payload 恰好是
`ToolChunkPayload{ID, Content}`，JSON 只有 `id` 和 `content`，不携带
`kind`、`toolName` 或 `provider`。分块可能早于完整 call 身份出现；调用方按
`id` 关联，不得从部分输入猜测身份。

#### 工具状态边界

工具 `status` 是 provider 原生生命周期的投影，不是工具身份，也不参与
call/result 身份相等判断。支持的值为 `pending`、`in_progress`、`completed`、
`failed`、`declined` 和 `unknown`；call 可以省略 status，result 必须有非空
status。

该枚举不建立跨 provider 的成功语义。Codex 继续使用现有
`in_progress`/`completed`/`failed`/`declined`/`unknown` 投影；Claude 的 call
省略 status，result 只使用 `completed`/`failed`。identity 或 kind 的变化不能
改写 status，status 的变化也不能触发重新分类。

#### JSON schema 与兼容性

`agent.tool_call` 和 `agent.tool_result` 的 JSON payload 都要求 `kind`、
`toolName` 和 `provider`。严格解码拒绝缺失或 null 的身份字段、空
`toolName`、未知 kind、非法 provider、`mcp:` 空后缀，以及旧的 `name` 成员。

#### Provider 映射

Claude 消息与思考的 block 身份见 [Claude 实时条目](../claude/item-identity.md)。工具映射见 [Codex 工具事件映射](../../../agent/codex/docs/tool-events.md)及
[Claude 工具事件映射](../../../agent/claude/docs/session.md#工具事件映射)。

#### 与 ACP adapter 的差异

这里只对齐 ACP 的 `Kind` 枚举，不照搬 ACP adapter 的分类结果。以下是 SDK
有意的差异：

- Codex `commandExecution` 固定为 `execute`；ACP 可能根据 `commandActions`
  分为 `read`、`search` 或 `execute`。
- Codex `mcpToolCall`、`dynamicToolCall`、`functionCallOutput` 固定为
  `other`；ACP 的 Codex adapter 使用 `execute`。
- Claude `WebSearch` 固定为 `search`；ACP 的 Claude adapter 使用 `fetch`。
- Claude `Agent`、`Task` 固定为 `other`；ACP 的 Claude adapter 使用 `think`。

这样可以保持 SDK 分类由工具身份决定，而不随单次参数或命令内容变化。

Codex shell 示例（`source=unifiedExecStartup`）：

```json
{
  "id": "cmd-01",
  "kind": "execute",
  "toolName": "exec_command",
  "provider": "agent",
  "title": "go test ./agent/...",
  "rawInput": {
    "command": "go test ./agent/...",
    "cwd": "/Users/jim/code/zoumo/agent-sdk-go"
  },
  "status": "in_progress"
}
```

若同一 `commandExecution` 的 `source` 为 `agent`、`userShell` 或缺失，则只能
使用 `toolName: "commandExecution"` 这个 fallback，不能伪造
`exec_command`。

统一层暂不定义 adapter 无关的计划语义。Claude 的 `TodoWrite`、
`TaskCreate` 和 `TaskUpdate` 原本就是工具调用，只保留带原生输入的
tool call，不额外生成计划事件或计划缺口。Codex 的独立 plan item、
`item/plan/delta` 和 `turn/plan/updated` 暂不转换为统一事件，也不作为
映射缺口输出。两类原生 Plan 类型和通知继续由各自原生 SDK 保留。依据与后果见
[ADR 0002](../../../docs/adr/0002-no-provider-neutral-plan.md)。

会话状态只报告 `idle`、`running`、`requires_action` 或未知（nil pointer），
不报告 MASS Service 的 opening、closing、archived。只有原生工作开始/结束证据
才能改变工作状态；接受回执和 delta 本身不能作为开始/结束证据。

### 原生诊断

调用方可以通过事件类型区分未知协议分支和已知协议的转换错误。对于无法识别的原生事件，`session.unsupported_native_event` 携带原始对象。例如，Claude 收到一个已知文本 block 却无法确定其身份时，adapter 交付带具体原因的 `session.error`。流是否终止由后续的 `Next`、`Done` 和 `Err` 表达。[Claude 实时条目合同](../claude/item-identity.md)
