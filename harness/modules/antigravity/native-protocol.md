---
type: Module Design
title: Antigravity ACP 原生协议
description: 定义 Antigravity ACP v1 的协议基线、进程隔离、兼容边界与升级验收。
status: stable
sources:
  - id: cli-acp
    resource: https://antigravity.google/docs/ide/extensions/acp
    title: Antigravity ACP
  - id: cli-release
    resource: https://github.com/google-antigravity/antigravity-cli/releases/tag/1.6.2
    title: Antigravity CLI 1.6.2
  - id: binding
    resource: https://github.com/ironpark/acp-go/tree/7750a1c829810660cede13153762090bb0d636e7
    title: acp-go v0.9.0
  - id: schema
    resource: https://github.com/ironpark/acp-go/blob/7750a1c829810660cede13153762090bb0d636e7/schema/typescript/REVISION
    title: ACP schema revision
generated: { by: "codex/gpt-6", at: "2026-12-01T16:57:50Z" }
---

# Antigravity ACP 原生协议

`client/antigravity` 管理 ACP v1 连接、原生会话和交互句柄。`agent/antigravity` 将其中可表达的行为映射到统一接口。[Provider 能力矩阵](../agent/provider-matrix.md) · [Session 配置](../agent/session-options.md)

## 协议来源与版本

- CLI 验收区间为 macOS arm64 上的 `agy acp 1.6.1` 至 `1.6.2`，最新验证基线为 1.6.2。[^cli-release] 本地进程通过 stdio 交换逐行 JSON-RPC 2.0 消息。`initialize` 请求 ACP 协议版本 1，响应版本不同则关闭连接。SDK 不按 CLI 版本字符串启用可选能力。其他操作系统与 ACP v2 未纳入此区间。[^cli-acp]
- Go 绑定固定为 `github.com/ironpark/acp-go@v0.9.0`，采用 MIT 许可。带注解的 tag 对象 `60e4a4cfc4a1fc5a15bee86b730846bfdd436c09` 指向提交 `7750a1c829810660cede13153762090bb0d636e7`。绑定类型只在原生客户端内部使用。[^binding]
- ACP v1 schema 使用 `1.38.0`，修订为 `757d4abe4a7486dd60302bbd148b746ab0c99644`。[^schema]

## 进程与连接

统一适配器按[启动声明](../agent/design.md#启动声明)选择程序、参数、工作目录与环境。启动前缀参数位于 `acp` 之前。

统一适配器每次 `Open` 或 `Resume` 启动独立的 `agy acp` 进程。原生 `Start` 拥有子进程，`Attach` 拥有字节流，`Connect` 拥有调用方提供的分帧传输。每个客户端最多附着一个 Session。发送附着请求后若结果无法确认，也不得复用客户端绑定另一 Session。关闭时释放连接并回收其拥有的子进程。

SDK 不修改 `~/.gemini/antigravity-cli/settings.json`、`~/.gemini/config/*` 或工作区 `.agents/*`，也不传入 `--agent`。会话配置通过启动参数、子进程环境和 ACP 请求表达。额外目录可通过原生 `additionalDirectories` 或启动参数 `--add-dir` 提供。统一适配器使用请求字段。macOS 基线中，加入目录增加工作区可见性和读取范围。启用 `--sandbox` 时，shell 写入仍受沙箱限制。

传输默认限制单帧为 8 MiB。待领取的匹配回复、未答反向请求各自受 128 帧和 32 MiB 的默认限制；128 也限制在途 RPC 数量。`LoadSessionHistory` 单独限制所读取历史消息的累计字节。实时 dispatch 与 `Receive` 不设积压限额，不占用上述预算；匹配回复用于事件交付的副本也不占用预算。单帧、待领取回复或反向请求超限时关闭连接，`Receive` 先交付已接纳的事件，再返回终止原因。写入通知只在整帧写出后触发。

启用会话原生事件观察时，附着成功回复、配置与 Prompt 回复、会话相关的 `$/cancel_request` 与业务事件按接收顺序交付。重复或未匹配请求的取消通知也可观察。控制帧的观察副本与实时通知遵循同一[无界 FIFO 策略](../../adr/0015-unbounded-live-event-fifo.md)。原始匹配回复和未答反向请求仍各自计入对应的业务预算。

### Session 进程证据

原生客户端在 `Start` 后提供 `LocalProcess`。`Attach` 和 `Connect` 不提供进程证据。统一适配器的 `Open` 和 `Resume` 仅为拥有进程的 Session 提供[本地子进程生命周期](../agent/design.md#本地子进程生命周期)。关闭或终止一个 Session 的进程不会改变同一 Core 中的其他 Session。

单独的 stdout EOF 会结束 ACP 事件流。子进程仍可存活，调用方可随后显式 `Close`。收到无效 ACP 帧等连接故障时，SDK 主动关闭 stdin 并限时回收子进程，保留故障原因。

拥有子进程的统一 Session 在原生清理结算且进程退出已确认后归还 Core 占用，随后 `Session.Wait` 报告终态。强制终止失败或等待超时时，`Close` 和 `WaitRelease` 返回已记录的清理错误。Core 仍保留该 Session 的占用，直到收到确切的退出结果。晚到的退出结果可解除占用，先前的清理错误仍可读取。外部传输的 Session 在完成连接清理后归还 Core 占用。

`WaitExit` 只在进程等待取得退出状态时返回退出结果。等待未取得退出状态时，`WaitExit` 和 `WaitRelease` 均返回错误。SDK 在接纳显式关闭时先登记意图，再关闭 stdin。子进程自然退出或在关闭宽限期内退出时，`Close` 保留原生退出诊断，即使调用方等到 `Session.Wait` 确认终止后才关闭。SDK 超时强制终止子进程时，`Close` 报告清理结果，`WaitExit` 保留终止诊断。SDK 在子进程退出后继续排空 stdout。排空超时会使 `WaitRelease` 失败。

原生 `WaitRelease` 成功要求子进程已回收、管道已关闭，且 `Receive` 已取走全部接纳的事件。统一适配器通过原有观察循环完成该交付，并结束统一事件流。调用方无需先消费统一事件。输出未完整交付时，`WaitRelease` 不返回成功。

### 进程环境

原生 `ProcessOptions.Env` 遵循[进程环境声明](../client/design.md#process-environment-declarations)。可执行文件的定位不属于子进程环境，调用方可用绝对 `Command` 路径指定二进制。

统一适配器在构造 Core 时复制 `Config.Launch.Env`，按[统一 Session 配置](../agent/session-options.md#进程环境与-shell-环境)合成本次环境。`GeminiDir` 仍映射为原生 `--gemini-dir`。打开、恢复、原生列表查询和历史读取均由使用所选启动配置的 ACP 进程执行。SDK 不直接读会话目录，也不在选定来源缺失目标时改用宿主环境或其他来源重试。

## 原生操作与统一能力边界

| 操作 | 兼容语义 |
| --- | --- |
| `initialize`、`authenticate` | 原生客户端提供版本协商和按方法 ID 认证。统一适配器调用 `initialize`，配置 `AuthMethod` 时也调用 `authenticate`。认证凭据由原生进程从其环境或配置中读取。 |
| `session/new`、`session/resume` | 确认主 Session ID。恢复响应没有非空 ID 时沿用请求 ID，返回其他 ID 时报告协议错误。 |
| `session/load`、`session/list`、`session/close` | 原生客户端提供加载、分页列举和远端关闭请求。`session/load` 将对端发出的历史更新交给 `Receive`。这些更新缺少统一回放所需的记录 ID、父链与游标。客户端生命周期仍由 `Close` 结束。 |
| `LoadSessionHistory` | 记录请求与响应之间的用户和助手更新，按线序返回。反向请求使读取失败。消息帧总字节数受 `MaxPendingBytes` 限制。 |
| `session/prompt`、`session/cancel` | 前一个 prompt 尚未返回时可继续提交。已接纳的 prompt 由连接管理，提交 context 取消不会隐式发送 `session/cancel`。`Interrupt` 即使在本地撤回了尚未写出的排队 prompt，仍会尽可能向对端发送 `session/cancel`，由底层 Agent 决定具体取消行为。统一输入回执只报告写出，最终 `stopReason` 从原生响应观察。 |
| `session/set_mode`、`session/set_config_option` | 模式来自附着响应。配置选项保留原生 ID 与字面值，按原生响应报告接受或拒绝。 |
| `session/request_permission` | 连接使用原请求 ID 回答。统一层只公开 `allow_once`、`reject_once` 对应的选项，并允许取消请求。包含其他选项时报告映射缺口。开启原生事件时，先交付一条 `unsupported`，随后交付仍可回答的审批。 |
| `elicitation/create` | 客户端声明表单能力后可以接收表单，并以原请求 ID 回答。统一表单接受字符串、布尔值、数字和字符串数组。URL elicitation 未接入。 |

Core 报告适配器可处理音频的能力。Open 和 Resume 后，只有 `initialize` 响应声明 `agentCapabilities.promptCapabilities.audio` 的 Session 才接受音频。未声明或为 `false` 时，统一适配器以 `content_block_unsupported` 拒绝该输入，不发送 `session/prompt`。音频使用 ACP `audio`。PDF 和视频作为 `EmbeddedResource` 发送实际的 MIME 类型和内容。`embeddedContext` 不保证模型能读取任意 MIME，也不改变传输限制。

资源链接作为文本引用进入模型上下文。CLI 不自动获取链接正文，统一适配器拒绝含 icons 的链接。省略 `clientCapabilities.elicitation.form` 时，CLI 仍可调用 `ask_question`，并将提问降级成文本。因此统一适配器拒绝显式关闭内置提问。原生缺少可用的本地工具限制映射，统一适配器拒绝开启该限制。

缺失 Session 的原生拒绝保留为错误原因。SDK 不因原生错误码变化而重试或创建替代 Session。

统一适配器提供 `ConfigController` 和[主会话历史读取](../agent/design.md#读取主会话消息)。统一子 Agent 观察、`ReplayCore`、`Injector` 和 `Archiver` 未接入。

## 前台结算与后台工作

ACP v1 的工具更新与助手文字可在同一个 Prompt 内交错。统一适配器按接收顺序投影这些更新。工具开始、工具结果和文字均不结算前台。最后一个活动 `session/prompt` 由其响应结算后，统一适配器才报告 `idle`。`Interrupt` 继续经 `session/cancel` 发送，写出回执不结算 Prompt。

现有 ACP v1 接口未报告独立后台工作及其控制能力。统一状态查询和状态事件均给出 `background: []`。桌面应用轨迹和宿主进程观察不参与后台发现。统一 Session 不实现 `BackgroundCanceler`，不发送 ACP 请求或通知。[统一状态与中断合同](../agent/design.md#生命周期与状态)

## 扩展字段与原始帧

- `initialize` 优先读取 ACP 的 `loadSession` 和 `sessionCapabilities`。相应字段缺失时接受 `load_session` 和 `session_capabilities`。保留 `agentCapabilities._meta.antigravity` 下的扩展能力。
- 保留 Session 响应的 `models` 及工具更新的 `name`、`args`。统一工具投影优先使用 `rawInput`，缺失时回退到 `args`。
- 按需加载的 MCP 调用保留原生工具名 `call_mcp_tool`。原生输入确认 `ServerName` 和 `ToolName` 时，统一工具来源为 `mcp:<ServerName>`。
- `_meta.antigravity.autoReview` 声明 CLI 可在工具调用或审批请求上提供逐次自动审查结果或转人工的原因。SDK 不将这些细节映射为统一事件字段。这一声明不表示当前 Session 可选 `auto`，也不改变[权限预设](../agent/design.md#权限预设)。
- 在类型分派前保留原始 JSON-RPC 帧。原生客户端的 `Raw` 提供完整帧，包含未知字段。可读取身份与类型的未知更新继续交付。统一适配器按[原生事件合同](../agent/events.md#原生事件)投影当前会话的更新、反向请求、控制通知和 RPC 回复。成功附着后，按接收顺序交付已有会话归属的附着前帧、首次 `session/new` 或 `session/resume` 成功回复及后续帧。附着前没有会话归属的帧和独立的 `session/load` 历史读取不进入实时流。没有类型分支的请求和通知按 `params.sessionId` 核对会话，回复按 `result.sessionId` 核对。匹配的 Prompt 回复继续结算请求，明示其他会话的回复不交付原文。当前会话重复或迟到的响应各自保留原文，已结算的业务事件只发布一次。
- 最后一个已发起的 Prompt 结束时，按交互过期、Turn 用量、Idle 状态的顺序发布同批事件。原生响应只交付一份。SDK 本地中断或关闭所产生的交互结算没有原生响应来源。

## 升级验收

对照 CLI、绑定和 ACP schema 的新旧版本，核对握手、方法、扩展字段和交互形状。用受控对端验证附着身份、未知字段、收发上限、并发 prompt、审批与表单、配置失败回执、原始帧透传和进程回收。运行离线示例、消费者门禁和竞态测试。

取得单独授权后，用隔离配置和受控模型验证目标 CLI 的资源链接、表单降级、附加目录与沙箱、权限模式和 Session 恢复。分别记录离线兼容性和实际 CLI 行为，再更新版本基线。[测试分层](../../principles/testing.md)

[^cli-acp]: Antigravity CLI 的 ACP 模式。
[^cli-release]: Antigravity CLI 1.6.2 的发布说明；区间下限 1.6.1 的发布说明见历史版本。
[^binding]: 固定 Go 绑定的源码与许可证。
[^schema]: 绑定所用 ACP schema 的上游修订。
