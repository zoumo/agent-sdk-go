---
type: Capability Matrix
title: Provider 能力矩阵
description: 汇总统一 Agent 四组能力边界及 Codex、Claude、Pi、Antigravity 的能力取值。
status: stable
sources:
  - id: core
    resource: /modules/agent/core.tsp
    title: Core 与 Session 接口和回执
generated: { by: "codex/gpt-6", at: "2026-12-29T17:30:12Z" }
---

# Provider 能力矩阵

本页索引各 Provider 对统一 Agent 合同的能力取值。规则正文仍由[Core 与 Session 设计](design.md)、[Session 配置与提交追踪](session-options.md)和[Core 合同](core.tsp)维护；本页只按 A/B/C/D 四组汇总差异，不新增实现承诺。

Antigravity 的取值基于 [Antigravity ACP 原生协议](../antigravity/native-protocol.md)规定的 ACP v1 兼容范围。

## Replay 验收证据

Replay [共同验收目录](../../acceptance/validation-cases.md#验证-case)含 61 个 case，分为 18 个准入 case、43 个能力 case，覆盖八类行为。
Codex、Claude、Pi 和 Antigravity 按同一套准入 case 验收。各 provider 的能力证据按 case 记录在当期固定录制门禁的 `coverage.json`。

| 报告状态 | 证据条件 |
| --- | --- |
| `supported` | 已声明执行路径，精确材料通过官方验证并采用，当期 Go SDK 仿真、严格回放和清理均通过。 |
| `unverified` | 已声明执行路径，现有证据不足以得出通过结论。 |
| `unsupported` | provider 绑定记录原生不支持的原因。 |
| `planned` | provider 绑定记录尚待实现的执行路径。 |
| `failed` | 材料、验证、仿真或清理检查失败。 |

下文 A/B/C/D 组记录统一 SDK 接口和原生行为。对应 case 的通过范围以当期 Replay 报告为准。

## 能力分组与失败语义

### A 组：基础与运行时能力

A 组回答“当前是否支持”，载体是 `Capabilities` 与 `Session.Capabilities()`。

- `Core.Start()` 报告 Core 级已知上限。首次成功后快照固定，重复启动返回同一快照的副本。
- `Session.Capabilities()` 报告本次附着的实际可用快照。它只能收窄 Core 快照，不能扩大。
- 能力分为 `prompt`、`permissions`、`elicitation`、`tools`、`injectEnv`、`workspace`、`trace` 七个域。子域省略或 `false` 均表示不支持；子域内所有值都不可用时省略该子对象。
- 文本输入、基础 `AdditionalSystemPrompt` 和基础 `MCPServers`（stdio 与 Streamable HTTP）是通用基线，不进入 `Capabilities`。
- 能力路径直接对应点分查询键，例如 `prompt.image`、`permissions.presets.manualReview`、`injectEnv.process`。

### B 组：可选扩展接口

B 组使用 Go 接口断言，不进入 `Capabilities`。未实现某个接口时，调用方不得假定对应操作成功。接口签名见[Core 合同](core.tsp)和[能力接口](design.md#能力接口)。

### C 组：会话选项与工具软开关

C 组按失败影响分为三档：

| 档位 | 载体 | 失败语义 |
| --- | --- | --- |
| 强约束 | `OpenOptions` 的进程环境、shell 环境、权限预设、附加目录、`DynamicTools`、`Tools.DisableSubagents = true`，以及 MCP 服务中适配器无法表达的字段 | 不支持时在原生副作用前返回 `unsupported`。不得静默忽略、裁剪或改写成其他配置。 |
| 软开关 | `ToolOptions.Elicitation`、`ToolOptions.RestrictLocal` | 请求开启可以降级，并通过 `EffectiveTools` 回报实际值。显式关闭 `Elicitation` 必须得到 `false`；无法保证关闭时在原生副作用前返回 `unsupported`。 |
| 尽力观测 | `WithTraceContext` / `TraceContext` | carrier 缺失或无效只影响传播。`trace.prompt = false` 时不向原生请求传播，也不阻断业务输入。 |

`EffectiveTools` 只描述已经应用的内置工具配置，不证明权限、沙箱、工具发现或操作系统隔离。各字段的合成、校验和原生映射见[Session 配置与提交追踪](session-options.md)。

### D 组：原生与架构边界

D 组由矩阵记录，不进入 `Capabilities`：进程模型、steer 回执精度、审批选项粒度、回放穷尽证据、独立历史查询和子 Agent 观察。

## 稳定合同：已实现 Provider

### A 组能力矩阵

表中写作 `Core / Session`。`✓` 表示支持；`跟随 EffectiveTools` 表示 Session 按生效工具进一步收窄；`条件` 表示受原生握手或 adapter 选项约束。

| 能力路径 | Codex | Claude | Pi | Antigravity |
| --- | --- | --- | --- | --- |
| `prompt.image` | ✓ / ✓ | ✓ / ✓ | ✓ / ✓ | ✓ / ✓ |
| `prompt.audio` | ✓ / ✓ | ✗ | ✗ | ✓ / ACP `promptCapabilities.audio` 声明为 `true` 时 |
| `prompt.resource` | ✗ | ✓ / ✓ | ✗ | ✓ / ✓ |
| `prompt.resourceLink` | ✓ / ✓ | ✓ / ✓ | ✗ | ✓ / ✓（文本引用，拒绝含 icons 的链接） |
| `permissions.approvalRequest` | ✓ / ✓ | ✓ / ✓ | ✓ / 配置原生 `ToolApproval` 时 | ✓ / ✓ |
| `permissions.presets.fullAccess` | ✓ / ✓ | ✓ / ✓ | ✓ / ✓ | ✓ / ✓ |
| `permissions.presets.manualReview` | ✓ / ✓ | ✓ / ✓ | ✗ | ✓ / ✓ |
| `permissions.presets.autoReview` | ✓ / ✓ | ✓ / ✓ | ✗ | ✓ / `availableModes` 含 `auto` 时 |
| `elicitation.form` | ✓ / ✓ | ✓ / ✓ | ✓ / 跟随 `EffectiveTools.Elicitation` | ✓ / ✓ |
| `elicitation.url` | ✓ / ✓ | ✓ / ✓ | ✗ | ✗ |
| `tools.elicitation` | 条件（`experimentalApi`）/ 跟随 `EffectiveTools.Elicitation` | ✓ / 跟随 `EffectiveTools.Elicitation` | ✓ / 跟随 `EffectiveTools.Elicitation` | ✓ / ✓ |
| `tools.restrictLocal` | ✓ / ✓ | ✓ / ✓ | ✓ / ✓ | ✗ |
| `tools.dynamicTools` | 连接启用 `experimentalApi` 时 ✓ / ✓ | ✓ / ✓ | ✗ | ✗ |
| `injectEnv.process` | ✗ | ✓ / ✓ | ✓ / ✓ | ✓ / ✓ |
| `injectEnv.shell` | ✓ / ✓ | ✗ | 条件（macOS/Linux 本地 bash）/ 传入非空 `ShellEnv`、扩展通过检查且 `!EffectiveTools.RestrictLocal` | ✗ |
| `workspace.additionalDirs` | ✗ | ✗ | ✗ | ✓ / ✓ |
| `trace.prompt` | ✓ / ✓ | ✓ / ✓ | ✗ | ✗ |

Pi 的 `ToolOptions.Elicitation` 有录制兼容特例：省略时不挂载合成提问扩展，只有显式 `true` 才启用。此时 `EffectiveTools.Elicitation` 报告 `false`，`Core.Start()` 仍可声明支持该扩展。

### B 组可选接口

Codex、Claude、Pi、Antigravity 和 OpenCode 的 Core 都实现可选的 [`ModelLister`](design.md#模型发现)；接口存在不保证当前原生运行时支持查询。OpenCode 的条目仅说明模型发现，不扩展本表其他能力的承诺。

| 接口 | Codex | Claude | Pi | Antigravity |
| --- | --- | --- | --- | --- |
| `ReplayCore` | ✓ | ✓ | ✓ | ✗ |
| [`CoverageCore`](design.md#按原生锚点补读) | ✓（主 thread） | ✓（保留的活动主链） | ✗ | ✗ |
| `RecoverableSession` | 仅 `ResumeWithCoverage` | 仅 `ResumeWithCoverage` | ✗ | ✗ |
| [`UserCapabilityReporter`](design.md#结构化用户输入与补录) | ✓ | ✓ | ✗ | ✗ |
| `UserInputSubmitter` | ✓（透传尝试 ID） | ✓（按本次回显证据判定补录） | ✗ | ✗ |
| `HistoryReader` | ✗ | ✗ | ✗ | ✓（ACP 声明 `loadSession`） |
| `ConfigController` | ✓（接口断言恒成立，调用需实验能力） | ✓ | ✓（模型更新需明确 provider） | ✓ |
| `Injector` | ✓ | ✓ | 条件（`Config.EnableInject` 且 Session 扩展通过检查） | ✗ |
| [`InjectReadinessReader`](design.md#注入就绪与批量历史) | ✓（按本次附着） | ✓（主会话实时 init） | ✗ | ✗ |
| `InjectMeasurer` | ✓（信封上界） | ✓（实际帧） | ✗ | ✗ |
| `HistoryInjector` | ✓ | ✗ | ✗ | ✗ |
| `InjectHistoryMeasurer` | ✓ | ✗ | ✗ | ✗ |
| `SessionArchiver`（Core 按 ID 操作） | ✓ | ✗ | ✗ | ✗ |
| `Archiver` | ✓ | ✗ | ✗ | ✗ |
| `TitleSetter` | ✓（目标服务器须支持 `thread/name/set`） | ✓（目标 CLI 须支持 [`rename_session`](../claude/native-protocol.md#主会话重命名)） | ✓（目标 Pi 须支持 [`set_session_name`](../pi/native-protocol.md#设置会话标题)） | ✗ |
| `PendingInteractionReader` | ✓ | ✓ | ✗ | ✗ |

用户消息和注入接口的存在只说明可调用。当前回显、提交关联、历史覆盖和混合角色支持须分别查证。`ProjectUser` 是 SDK 函数，无需 Session 接口断言。[^core]

[^core]: [可选接口、投影函数和证据类型](core.tsp)。

### C 组会话选项

Pi 在打开和恢复时保留原生扩展发现，并显式加载本次附着所需的 SDK 扩展。[Pi 扩展加载](session-options.md#pi-扩展加载)

| 选项 | Codex | Claude | Pi | Antigravity |
| --- | --- | --- | --- | --- |
| `ProcessEnv` | 非空返回 `unsupported` | 支持 | 支持 | 支持 |
| `ShellEnv` | 支持 | 非空返回 `unsupported` | 仅 macOS/Linux 本地 bash，且要求 `!RestrictLocal` | 非空返回 `unsupported` |
| `PermissionPreset` | 支持三档 | 支持三档 | 仅 `fullAccess`；另外两档返回 `unsupported` | 支持三档，`autoReview` 取决于原生模式 |
| `AdditionalDirs` | 非空返回 `unsupported` | 非空返回 `unsupported` | 非空返回 `unsupported` | 支持绝对路径，通过 `additionalDirectories` 提交 |
| `ToolOptions.Elicitation = false` | 下发关闭配置并拦截原生提问请求（返回 `elicitation_tool_disabled`）；原生实验能力决定可请求范围，热恢复已加载 thread 时上游可能忽略 `config` 覆盖，请求开启时不覆盖宿主机 `config.toml` 的关闭项 | 保证关闭 | 保证不挂载扩展 | 启动前返回 `unsupported` |
| `ToolOptions.RestrictLocal = true` | 应用原生工具限制，保留 `apply_patch` 可能性；热恢复已加载 thread 时上游可能忽略 `config` 覆盖 | 应用原生工具限制 | 应用 `--no-tools`；与 `ToolApproval` 同时请求时返回 `unsupported` | 启动前返回 `unsupported` |
| `ToolOptions.DisableSubagents = true` | [提交旧版及 v2 的关闭配置](session-options.md#codex-thread-默认-feature)。热恢复成功不证明覆盖已生效。 | [禁用直接派生工具](session-options.md#claude-派生入口)。保留 Skill 和 slash command；forked Skill 仍可派生。 | 新建、恢复及恢复并回放均在启动前返回 `unsupported`。不关闭扩展发现 | 新建和恢复均在启动前返回 `unsupported`。不提供附着回放 |
| `DynamicTools` | 启用 `experimentalApi` 时，新建通过原生命名空间注册，恢复重新绑定保存的定义。连接显式关闭实验 API 时，非空注册返回 `unsupported` | 每次附着使用独立的 SDK MCP server，支持新建、恢复和恢复并回放 | 合法的非空注册在原生创建或恢复前返回 `unsupported`。外部工具使用 `MCPServers` | 合法的非空注册在启动前返回 `unsupported`。外部工具使用 `MCPServers` |
| `TraceContext` | 写入本次请求 envelope，best-effort 传播 | 写入 CLI user frame 前的 trace 环境，best-effort 传播 | 不传播 | 不传播 |

MCP 名称与字段级差异：

| MCP 能力 | Codex | Claude | Pi | Antigravity |
| --- | --- | --- | --- | --- |
| stdio `command` / `args` / `env` | ✓ | ✓ | ✓ | ✓ |
| stdio `cwd` | ✓ | 返回 `unsupported` | ✓ | 返回 `unsupported` |
| `envFrom` | ✓ | ✓（由 SDK 解析后传入 env） | ✓（由 SDK 解析后传入 env） | ✓（由 SDK 解析后传入 env） |
| HTTP `url` / `headers` | ✓ | ✓ | ✓ | ✓ |
| `headersFrom` | ✓ | ✓（由 SDK 解析后传入 headers） | ✓（由 SDK 解析后传入 headers） | ✓（由 SDK 解析后传入 headers） |
| `envHeaders` | ✓ | 返回 `unsupported` | ✓ | 返回 `unsupported` |
| `bearerTokenEnvVar` | ✓ | 返回 `unsupported` | ✓ | 返回 `unsupported` |
| 原生配置合并 | 可逐字段合并；已加载 thread 可能忽略恢复配置 | 同名优先级由 CLI 与企业策略决定 | 用户或受信项目配置中的同名项优先 | SDK 提交完整列表，CLI 同名优先级未确认 |
| 名称规则 | 区分大小写，列表内唯一 | 区分大小写，列表内唯一 | 区分大小写；连字符与下划线视为同一命名空间 | 区分大小写，列表内唯一 |

### D 组原生与架构边界

后台发现的原生证据门槛见 [ADR 0011](../../adr/0011-native-background-discovery.md)。定向取消按工作实例验证，发布条件见 [ADR 0012](../../adr/0012-background-cancel-capability.md)。 Codex 使用实验 API [发现 Terminal](../codex/native-protocol.md#后台-terminal)。原生标识可复用，统一快照省略取消对象。

| 维度 | Codex | Claude | Pi | Antigravity |
| --- | --- | --- | --- | --- |
| 进程模型 | 同一 Core 的 Session 共享 app-server 连接；用 thread 隔离工作 | 每个 Session 独占一个 CLI 进程 | 每个 Session 独占一个原生 RPC 进程 | 每个 Session 独占一个 `agy acp` 进程 |
| steer 回执 | 匹配成功响应后报告接纳 | 提交 `priority="next"` 用户帧，成功写出只报告 `applied` | 按原生命令 disposition 报告 `started`、`queued`、`handled` 或未知 | 完整写出 `session/prompt` 后报告 `applied`、`Sent=true` |
| 审批粒度 | 三档权限预设映射审批策略、reviewer 与沙箱 | 三档权限模式映射默认、auto 与 bypass 及 Bash 沙箱 | 统一层只有 `fullAccess`，逐次审批由 adapter 专属选项提供 | 映射三档预设，统一交互只提供原生逐次审批选项 |
| 回放穷尽证据 | 原生主 thread 及协议读取证据 | 已保留的活动主链；核对源身份、完整范围并报告 `ordered_raw_uuid_revalidation` | 无 `since` 的 `get_entries` 所报告 `leafId` 的父链；空叶表示空分支 | 原生 `session/load` 提供观察更新，缺少原生记录 ID、父链和游标 |
| 独立历史查询 | thread、turn、item 分页读取 | ConfigDir 范围内的本地发现、metadata、主/子消息查询 | 无独立包级查询入口；保存文件读取归回放附着 | 已知 ID 的主会话消息读取。原生 `session/list` 仅列举 Session |
| 子 Agent 观察 | 交付成员、关系与工具别名；支持 `ChildDetailPolicy` | 按 task 成员与原生 task/tool alias 交付；支持 `ChildDetailPolicy` | 不建立统一子 Agent 观察 | 不建立统一子 Agent 观察 |

回放范围、身份核对和失败清理见[恢复并读取历史](design.md#恢复并读取历史)。Antigravity 的读取边界见[读取主会话消息](design.md#读取主会话消息)。原生独立查询边界见[独立历史查询](../client/history-query.md)。子 Agent 关系与详细交付见[子 Agent 观察](../client/child-observation.md)。

## 实时消息与工具事件

| [统一事件](events.md) | Codex | Claude | Pi | Antigravity |
| --- | --- | --- | --- | --- |
| 完整回复 | 原生完成条目 | 原生 assistant 内容块 | 原生消息结束 | 可归属的末段分块与 Prompt `end_turn` |
| 用户回显（可选） | 原生 userMessage | 原生 user 消息 | 原生 user 消息 | 实时 Prompt 缺少可靠回显，历史读取单独处理 |
| 工具生命周期 | 原生条目阶段 | tool_use 与 tool_result | 工具执行开始与结束 | tool_call 与 tool_call_update |

表中列出投影来源。实时普通输入与 Steer 的回显覆盖分别验证。
