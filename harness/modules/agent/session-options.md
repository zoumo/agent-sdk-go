---
type: Module Design
title: 统一 Session 配置与提交追踪
status: stable
generated: { by: "codex/gpt-6", at: "2026-12-01T16:57:50Z" }
description: 定义打开、恢复和更新 Session 时的配置合成、原生映射、回执与提交追踪。
---

# 统一 Session 配置与提交追踪

调用方在每次打开或恢复主会话时提供完整选项。Core 校验并复制本次配置；恢复使用原生 Session 的身份，选项本身不授予历史读取、事件消费或交互回答权限。[选项与回执类型](core.tsp) · [Provider 能力矩阵](provider-matrix.md) · [创建、恢复与权限预设](design.md#打开与恢复配置)

## 原生事件开关

`OpenOptions.DisableNativeEvents` 在 Open、Resume 和 ResumeWithReplay 时确定。省略或传入 `false` 时交付当前会话的原生接收事件。传入 `true` 时仅保留统一业务投影。会话在运行期间沿用本次附着的设置。投影、顺序和诊断见[原生事件合同](events.md#原生事件)。


## 本地工具与追加指令

| 选项 | Codex | Claude | Pi | Antigravity |
| --- | --- | --- | --- | --- |
| `ToolOptions.RestrictLocal` | 关闭 thread 的 `features.shell_tool`、`features.view_image`、`features.image_generation`。原生仍可能提供 `apply_patch`。 | 在 `--disallowedTools` 中追加 Bash、PowerShell、Read、Glob、Grep、Write、Edit、NotebookEdit、EnterWorktree、ExitWorktree。 | 通过 `--no-tools` 禁用内置本地工具；与 `ToolApproval` 同时请求时返回 `unsupported`。 | 请求开启时在启动前返回 `unsupported`，原因为 `restrict_local_unsupported`。 |
| 追加系统指令 | 在 `thread/start` 或 `thread/resume` 传入 `developerInstructions`，保留内置指令。 | 原生 `AppendSystemPrompt` 在两种选项表示间原样往返，以单个 `--append-system-prompt=<text>` 参数传递，可保留开头的连字符。 | 启动 Session 时将这段文本提供给原生追加指令选项。 | 随 `session/new` 或 `session/resume` 传入 `_meta.antigravity.systemPrompt.append`。 |

`ToolOptions.RestrictLocal` 默认关闭，保留原生设置。与 `ToolOptions.Elicitation` 独立。请求开启且 adapter 应用了原生限制时，`EffectiveTools.RestrictLocal` 才为 true。`ToolOptions.Elicitation` 关闭时必须保持关闭；请求开启时可以降级，并以 `EffectiveTools.Elicitation` 回报。Pi 在省略 `ToolOptions.Elicitation` 时不挂载合成提问扩展，只有显式 `true` 才启用。生效值为 false 时，若原生仍发出内置提问请求，adapter 返回 `unsupported`，原因为 `elicitation_tool_disabled`（Pi 在未启用时不注册合成提问工具）。权限预设、沙箱、MCP、hook、子 Agent 的工具继承和 CLI 自身文件访问各有独立作用域。

Antigravity 在省略 `ToolOptions.Elicitation` 或显式传入 `true` 时声明 ACP 表单能力，并报告 `EffectiveTools{Elicitation: true, RestrictLocal: false}`。显式 `false` 在启动前返回 `unsupported`，原因为 `elicitation_disable_unsupported`。

Codex 存在两处允许的原生配置边界：其一，热恢复已在 app-server 内存中加载的 thread 时，上游可能忽略 `thread/resume` 的整份 `config` 覆盖并沿用旧工具配置，此时 `EffectiveTools` 仍按本次请求配置回报（若内置提问仍被触发，适配器会在收到请求时以 `elicitation_tool_disabled` 拒绝；`RestrictLocal` 无运行时拦截）；其二，请求开启或省略 `ToolOptions.Elicitation` 时适配器只下发关闭项、不下发显式开启项，若宿主机 `config.toml` 已关闭 `tools.experimental_request_user_input.enabled`，原生侧可能仍保持关闭而 `EffectiveTools.Elicitation` 报告 `true`。

`AdditionalSystemPrompt` 接受内联 UTF-8 文本，原样保留换行，含 NUL 或编码无效时在派发前返回 `invalid_argument`。空串省略该选项；恢复时省略并不能清除原生已保存的指令。SDK 不解析路径、模板和凭据引用，不合并项目指令文件。改变追加文本需要重新打开或恢复并提供完整文本。原生端决定动态指令的位置及子 Agent 的继承。调用方应保护 Claude 启动参数和 Codex 请求；统一错误、日志和事件须隐藏文本。

## 关闭原生子 Agent 派生

`ToolOptions.DisableSubagents` 默认为 `false`，沿用各 adapter 的默认行为。`true` 要求 adapter 为本次 `Open`、`Resume` 或受支持的 `ResumeWithReplay` 提交原生派生限制。调用方在恢复时须重新提供该选项。该选项可与权限预设和本地工具限制组合。

没有原生映射的 adapter 在产生原生副作用前返回 `unsupported`，原因为 `disable_subagents_unsupported`。原生明确拒绝时沿用原有错误分类。成功只表示 adapter 按合同提交了请求。`EffectiveTools` 不回报此选项。[Provider 能力矩阵](provider-matrix.md#c-组会话选项)

该选项不终止既有子 Agent，不过滤历史，也不限制 MCP、调用方注册的动态工具或 shell 启动其他程序。

Pi 在 `Open`、`Resume` 和 `ResumeWithReplay` 中拒绝 `true`。Pi 1.6.0 没有独立的派生控制，adapter 不用全局关闭扩展或工具来模拟该选项。[Pi 原生协议](../pi/native-protocol.md#子-agent-派生)

Antigravity 的 ACP adapter 在 `Open` 和 `Resume` 中拒绝 `true`。其默认路径保留原生派生设置，且未提供 `ResumeWithReplay`。

### Claude 派生入口

Claude 在本次 CLI 启动时把 `Agent`、旧别名 `Task` 和 `Workflow` 追加到 `--disallowedTools`，保留其他 deny 项。团队成员也由 `Agent` 启动。

普通 Skill 和 slash command 保持可用。声明 `context: fork` 的 Skill 仍可独立启动子 Agent，包括通过 slash command 调用时。其他不经过上述工具的 Workflow 入口沿用原生配置。子 Agent 观测和历史回放沿用原合同。[Claude 原生协议](../claude/native-protocol.md)

## Pi 扩展加载

当调用方传入 MCPServers 且 Pi 在启动握手期间报告 SDK 会话扩展的 MCP 注册无人处理时，附着失败，返回 `unsupported`，原因为 `pi_mcp_registration_unavailable`。能处理这些注册的替代扩展可以接管连接。连接与工具就绪状态按 Pi 原生异步流程确认。

`Open`、`Resume` 和 `ResumeWithReplay` 默认保留 Pi 的扩展发现机制。Pi 按原生设置加载用户扩展、受信项目扩展及启用的内置扩展。SDK 按本次附着的选项用 `-e` 加载会话扩展。配置 `MCPServers` 时，SDK 还传入 `builtin:mcp`、`builtin:codemode` 和 `builtin:tool-search`。

`ToolOptions.RestrictLocal` 将工具限制交给 Pi 的 `--no-tools`，不关闭扩展发现。需要固定扩展集合时，调用方应隔离 Pi 的用户和项目配置。[Pi 原生扩展加载](../pi/native-protocol.md#扩展加载)

## 权限预设与附加目录

Antigravity 的启动参数、原生模式与 `autoReview` 可用条件见[权限预设](design.md#权限预设)。`AdditionalDirs` 接受绝对路径，在新建和恢复时作为 ACP `additionalDirectories` 提交。目录在工作区中可见并可读。启用 `--sandbox` 时，加入目录不授予 shell 写权限。[原生协议](../antigravity/native-protocol.md)

## 进程环境与 shell 环境

Core 的 `Env` 遵循[进程环境声明](../client/design.md#process-environment-declarations)。Codex 的 app-server 由同一 Core 的 Session 共享。要隔离 app-server 环境或配置目录，需要独立的 Core。无进程的流连接只持有协议快照。

`ProcessEnv` 和 `ShellEnv` 都按键增加或覆盖。空 map 省略覆盖，空字符串把值设为空；两个作用域均无删除操作。复制调用方输入，按键排序校验：键非空、不含等号，按 ASCII 大小写折叠后唯一；键和值均须为合法 UTF-8 且不含 NUL。非法输入在版本查询、进程启动或 RPC 前失败，诊断只标识字段或键。两种能力的归属见[打开与恢复配置](design.md#打开与恢复配置)。

Claude 在每次打开或恢复时解析 Core 的 `Env`，再按排序后的键追加本次 `ProcessEnv`。合成结果中若无 `CLAUDE_CODE_SDK_READS_SESSION_STATE`（忽略大小写），补入值 `1`。已有值包括空字符串都保留。版本查询、进程启动、恢复预检和子会话发现共享此次快照。[Claude 身份确认](../claude/design.md#身份确认)定义原生目录选择及回放范围。

Codex 的 `ShellEnv` 进入 `shell_environment_policy.set`。与调用方原生配置发生精确、祖先或后代路径冲突时，在 RPC 前拒绝。原生保留变量、过滤以及已加载 thread 对恢复配置的处理会影响最终可见值。[Codex 会话配置](../client/session.md#interface-codex-会话配置)

Pi 的进程环境、操作级覆盖与历史目录规则见 [Pi 原生协议](../pi/native-protocol.md#进程环境与历史目录)。

Antigravity 在新建、恢复和读取主会话历史时解析 Core 的 `Config.Launch.Env`，再按排序后的键应用本次 `ProcessEnv`。继承和替换规则见 [ACP 进程环境](../antigravity/native-protocol.md#进程环境)。非空 `ShellEnv` 在启动前返回 `unsupported`。

## 外部 MCP 服务

Core 接收调用方已经合成的最终列表。宿主同时使用默认项与 Session 项时，以区分大小写的服务名合成：两层各自名称唯一，同名时 Session 项整体替换默认项，未覆盖的默认项保留，Session 独有项追加。空 Session 列表保留默认项。清除或减少默认项由宿主调整其默认列表；SDK 无删除标记，也不会再次合并。每次恢复须重传最终列表。

- 服务名非空、无句点，在最终列表内唯一。文本须为有效 UTF-8。必须明确选择 stdio 或 Streamable HTTP，并提供非空 command 或 URL。省略或未知的 transport 返回 `invalid_argument`。显式旧式 SSE 在 Antigravity 返回 `unsupported`，其他统一适配器返回 `invalid_argument`。Claude 原生 Session 可单独使用 SSE，也可处理 application-hosted MCP 的原始控制请求。
- stdio 接收参数、环境和环境文件来源；HTTP 接收 headers 和 header 文件来源。Codex 分别序列化为 `mcp_servers.<name>` 的 `command/args/env/cwd` 或 `url/http_headers/env_http_headers/bearer_token_env_var`。Claude 使用 `mcpServers.<name>` 的 `command/args/env` 或 `url/headers`，收到 `Cwd`、`EnvHeaders` 或 `BearerTokenEnvVar` 时在启动前返回 `unsupported`。
- Antigravity 在派发前解析 stdio 的 `envFrom` 和 HTTP 的 `headersFrom`，以名称与值的列表传入 ACP `mcpServers`。非空 `Cwd`、`EnvHeaders` 或 `BearerTokenEnvVar` 在启动前返回 `unsupported`。
- 每个显式条目恰选字面值或 `fileKeyRef`。文件以 `KEY='value'` 记录值，允许空行、整行注释和多行值，按字面量解析。批量 `fileRef` 按顺序覆盖，最后应用显式条目。同一显式列表禁止重名；环境名区分大小写，HTTP header 名忽略大小写。默认只读本地绝对路径，提供受限文件系统时只读其中的相对路径。每次打开或恢复重新读取，复制的选项不受调用方后续修改影响。
- 解析值可能进入进程环境、Claude 的 MCP 配置参数、Codex 的 thread config 或 Antigravity 的 ACP 会话请求。SDK 错误、日志、事件和诊断不得暴露其值。原生环境及其诊断由宿主保护。
- 原生配置仍可参与合成。Codex 可对同名项逐字段合并，已加载的 thread 也可能忽略恢复配置。Claude 的同名优先级由 CLI 与企业策略决定。Pi 对服务名中的连字符与下划线作等价处理，用户或受信项目配置中的同名项优先。需要固定服务集合时，调用方须隔离原生配置来源。打开成功只证明配置已提交，连接、认证和实际工具可用性须分别确认。

## 会话级 DynamicTools

`OpenOptions.DynamicTools` 是本次 Session 的完整注册集合。省略或传入空列表表示本次没有 Go 工具绑定。调用方在显式恢复时重新提供工具和 handler，运行中的注册集合固定。[Codex 自动恢复](design.md#codex-session-独立恢复)保留原绑定和跨附着的派发证据。SDK 复制工具定义与 schema 字节。已有外部 MCP 服务仍通过 `MCPServers` 配置。[Core 合同](core.tsp)

- `Name`、`Description` 和 `InputSchema` 沿用 MCP 的含义。名称区分大小写，长度为 1 到 64，只接受 ASCII 字母、数字、下划线和连字符。名称须在列表内唯一。说明须含非空白字符，说明和 schema 须为有效 UTF-8。schema 的根必须是 JSON 对象且含 `"type":"object"`。SDK 保留 schema 的 JSON 内容。缺失 handler 或校验失败时，在原生操作前返回 `invalid_argument`。[MCP 工具定义](https://modelcontextprotocol.io/specification/2025-11-25/server/tools)
- `tools.dynamicTools` 表示本次附着具备 Go 工具注册机制。省略或传入空列表不改变能力值。模型是否发现工具须由原生交互确认。合法的非空注册是强约束，适配器不支持时在启动原生操作前返回 `unsupported`。[Provider 能力矩阵](provider-matrix.md)
- SDK 只用当前附着的实时原生请求执行 handler，每个原生请求最多执行一次。历史记录和普通通知只供观察。handler 的 context 随原生请求失效或附着关闭取消。SDK 丢弃迟到结果。原生写入结果未知时沿用原生错误语义。
- handler 在调用方进程中运行，独立于 `Session.Events()` 消费。handler 负责参数值校验、业务授权和副作用管理。无参工具接收空 JSON 对象。首版结果是一段 UTF-8 文本。Go handler 返回 error 时，SDK 把返回的文本作为工具失败说明。文本为空时使用通用说明，模型无法读取 Go error 的内容。

- Claude 通过每次附着专用的 SDK MCP server 发布本次注册的工具；server 声明随 initialize 的 `mcpServers` 传输，启动参数不含 MCP 声明。原生审批继续走原有路径。 [Claude 映射](../claude/design.md#会话级-dynamictools)
- Codex 在启用 `experimentalApi` 的连接上支持注册。创建时通过 `thread/start.dynamicTools` 发布 `sdk_dynamic` 命名空间。恢复和恢复并回放使用原生保存的定义。调用方须重传一致的定义以绑定本次的 handler。更改定义须创建新 thread。SDK 无法在恢复前核对已保存的定义。
- Codex 只为绑定工具的 thread 执行对应 handler。观察子 thread 不授予父 thread 的 handler。原生 `item/tool/call` 请求必须带有 `sdk_dynamic` 命名空间。SDK 使用原始回答句柄返回 `contentItems` 和 `success`。命名空间内未绑定的工具收到失败结果。 [Codex 原生请求示例](https://github.com/openai/codex/blob/092d3acd6bec3e3a14bdc7e7a2810ab628ab759d/codex-rs/app-server/tests/suite/v2/dynamic_tools.rs#L342)
- 其他适配器的能力声明为 `false` 或省略。调用方可使用 provider 支持的外部 MCP 接入。Pi 使用统一选项 `MCPServers`。Antigravity CLI 可通过 ACP 会话的 `mcpServers` 接入。

## 模型与 effort

模型与 effort 使用 provider 原生字面值。打开或恢复时，空串省略该字段；保留非空值的大小写和空白，拒绝无效 UTF-8 或 NUL。主 Session 配置不隐含对子 Agent 的更新。权限与沙箱单独由权限预设选择。

| 路径 | model | effort |
| --- | --- | --- |
| Codex 创建或恢复 | 顶层 `model` | 配置键 `model_reasoning_effort` |
| Codex 更新 | `thread/settings/update.model` | `thread/settings/update.effort` |
| Claude 创建或恢复 | `--model=<value>` | `--effort=<value>` |
| Claude 更新 | `set_model` | 先通过 `get_settings` 检查当前设置，再通过 `apply_flag_settings` 更新 `effortLevel`，按当前值保留或关闭 `ultracode`。 |
| Antigravity 创建、恢复或更新 | 附着后通过 `session/set_config_option` 设置 `model` | 附着后通过同一方法设置 `thought_level` |

Antigravity 在打开或恢复时先应用非空 `model`，再应用非空 `effort`。任一更新失败会关闭本次附着并返回错误。

可选接口 `ConfigController.SetConfig` 每次接收一个 ID 和非空值。未知 ID 或非法值在派发前返回 `invalid_argument`；Codex 未启用所需实验能力或 Claude 无法确认需保留的设置时，返回 `unsupported`。Claude 保留其他有效 flag settings，不把 effort 转为思考预算。Pi 的模型与 thinking level 要求见[能力接口](design.md#能力接口)。

重复值也要派发。需要顺序时由调用方串行调用；SDK 不等待空闲、不打断工作、不重建进程或自动重试。更新面向后续工作，当前 turn 是否受到影响由原生端决定。

`ConfigReceipt` 保留本次请求及其接受证据。`Sent` 保持为 `*bool`：确认未发送为 `false`，发送情况未知为 `nil`，RPC 成功或确认请求已完整写出为 `true`。`NativeAccepted` 按原生接纳证据独立判断，不由 `Sent` 推导。原生明确拒绝时返回 `Sent=true, NativeAccepted=false` 和 `native_rejected`；结果未知时返回 `outcome_unknown`，`NativeAccepted=nil`，即使已确认写出且 `Sent=true`。

成功回执不产生当前配置快照。无法提供完整 option catalog 时，Codex 的原生 settings 通知保留 `config_options_unsupported` 缺口。

## 单次输入的 trace

调用方通过 context 把 W3C carrier 交给本次 `StartOrSteer`。`WithTraceContext` 保存值，派生 context 继承，后设值覆盖先设值；读取不隐含校验。提交读取并复制当次值。carrier 不进入输入 JSON、统一事件、元数据或持久化状态。

`traceparent` 的版本 00 使用固定的小写十六进制格式，trace ID 与 parent ID 分别为 32 和 16 位，均不能全零，flags 为两位。未来非 ff 版本允许规范扩展后缀。`tracestate` 可省略；存在时必须与有效 parent 配对，原样保留合法值。非法长度、字符、分隔符或控制字符使 carrier 无效。缺少有效 carrier 只影响传播。

标准提交追踪从调用入口持续到返回。显式有效 parent 优先，否则继承活动 context；宿主控制采样与导出。若配置兼容的 `agent.Tracer`，改在输入通过本地校验和并发准入后调用一次 `StartSpan`，并照常记录操作指标。回调收到调用 context 和显式有效 parent。有效的子 span carrier 优先，否则使用有效的调用方 carrier；都无效时不向原生请求传播旧值。每个非 nil 的回调 span 在返回前恰好 `End(err)` 一次。回调失败或 panic 不改变输入结果，回调不得阻塞提交等待网络或导出。

`trace.prompt` 表示 Session 尝试向原生提交传播 carrier。Codex 将其写在本次请求 envelope，steer 后已有 turn 可继续使用原 trace。Claude 在同一 CLI 写 user frame 前调整 trace 环境，无 carrier 时根据前次覆盖恢复启动基线。完整 control 写出后的拒绝或等待超时只使 trace 状态未知；连接和调用 context 有效时继续提交，下次重写目标值。短写或传输失败终止交互，不再追加 user frame。SDK 提交 span 的结束不证明原生 turn、工具或模型执行完成。[原生提交顺序](../client/session.md#interface-进程环境与-prompt-trace) · [环境与 trace 的作用域决策](../../adr/0004-environment-and-trace-scopes.md)

## Codex thread 默认 feature

当 `DisableSubagents` 为 `true` 时，统一 Codex adapter 在本次 `thread/start` 或 `thread/resume` 下发 `features.multi_agent = false` 和 `features.multi_agent_v2.enabled = false`。Codex 将 v2 的叶子配置合并到原生布尔值或表，保留表中的其他键。此路径不读取默认配置，也不写入 Core 或其他 thread 的配置。[Codex 配置合并实现](https://github.com/openai/codex/blob/3d86e43b075adeba2193ec5c22ac92f55afd82e6/codex-rs/config/src/merge.rs#L56-L95)

当 `DisableSubagents` 为 `false` 时，统一 Codex adapter 在 `Open`、`Resume` 和 `ResumeWithReplay` 中为 `features.multi_agent_v2` 提供默认值 `true`。SDK 先完成本地选项校验，再用目标 `Cwd` 调用 App Server 的 `config/read`。Codex 按其配置层级合成用户配置、已信任项目配置和启动参数。[App Server 配置读取](https://learn.chatgpt.com/docs/app-server#config-rpc-examples-for-app-settings)

原生有效配置中的显式布尔值优先。feature 采用表形式时，已设置的 `enabled` 优先。表只缺 `enabled` 时，SDK 补入 `features.multi_agent_v2.enabled = true`，保留其他字段。整个 feature 缺省时，SDK 补入 `features.multi_agent_v2 = true`。默认值进入本次 thread 创建或恢复请求。读取失败或返回的配置无效时，SDK 记录原因并沿用原始请求配置。

热恢复已加载的 thread 时，Codex 可能沿用旧配置。`Resume` 和 `ResumeWithReplay` 不因缺少 feature 回读而失败。请求和响应只证明 SDK 提交了覆盖值并完成附着。确认 feature 生效需要 thread 级证据。
