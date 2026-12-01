---
type: Capability Matrix
title: Provider 能力矩阵
description: 汇总统一 Agent 四组能力边界、Codex、Claude 与 Pi 的能力取值，以及 Antigravity ACP 候选评估。
status: stable
---

# Provider 能力矩阵

本页索引各 Provider 对统一 Agent 合同的能力取值。规则正文仍由[Core 与 Session 设计](design.md)、[Session 配置与提交追踪](session-options.md)和[Core 合同](core.tsp)维护；本页只按 A/B/C/D 四组汇总差异，不新增实现承诺。

稳定的 A、B、C、D 矩阵只收录已经实现的 Codex、Claude 和 Pi。Antigravity ACP 是独立标注的 `draft` 候选评估，不属于稳定合同。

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
| 强约束 | `OpenOptions` 的进程环境、shell 环境、权限预设、附加目录、`DynamicTools`，以及 MCP 服务中适配器无法表达的字段 | 不支持时在原生副作用前返回 `unsupported`。不得静默忽略、裁剪或改写成其他配置。 |
| 软开关 | `OpenOptions.Tools` / `ToolOptions` | 请求开启可以降级，并通过 `EffectiveTools` 回报实际值。显式关闭 `Elicitation` 必须得到 `false`；无法保证关闭时在原生副作用前返回 `unsupported`。 |
| 尽力观测 | `WithTraceContext` / `TraceContext` | carrier 缺失或无效只影响传播。`trace.prompt = false` 时不向原生请求传播，也不阻断业务输入。 |

`EffectiveTools` 只描述已经应用的内置工具配置，不证明权限、沙箱、工具发现或操作系统隔离。各字段的合成、校验和原生映射见[Session 配置与提交追踪](session-options.md)。

### D 组：原生与架构边界

D 组由矩阵记录，不进入 `Capabilities`：进程模型、steer 回执精度、审批选项粒度、回放穷尽证据、独立历史查询和子 Agent 观察。

## 稳定合同：已实现 Provider

### A 组能力矩阵

表中写作 `Core / Session`。`✓` 表示支持；`跟随 EffectiveTools` 表示 Session 按生效工具进一步收窄；`条件` 表示受原生握手或 adapter 选项约束。

| 能力路径 | Codex | Claude | Pi |
| --- | --- | --- | --- |
| `prompt.image` | ✓ / ✓ | ✓ / ✓ | ✓ / ✓ |
| `prompt.audio` | ✓ / ✓ | ✗ | ✗ |
| `prompt.resource` | ✗ | ✓ / ✓ | ✗ |
| `prompt.resourceLink` | ✓ / ✓ | ✓ / ✓ | ✗ |
| `permissions.approvalRequest` | ✓ / ✓ | ✓ / ✓ | ✓ / 配置原生 `ToolApproval` 时 |
| `permissions.presets.fullAccess` | ✓ / ✓ | ✓ / ✓ | ✓ / ✓ |
| `permissions.presets.manualReview` | ✓ / ✓ | ✓ / ✓ | ✗ |
| `permissions.presets.autoReview` | ✓ / ✓ | ✓ / ✓ | ✗ |
| `elicitation.form` | ✓ / ✓ | ✓ / ✓ | ✓ / 跟随 `EffectiveTools.Elicitation` |
| `elicitation.url` | ✓ / ✓ | ✓ / ✓ | ✗ |
| `tools.elicitation` | 条件（`experimentalApi`）/ 跟随 `EffectiveTools.Elicitation` | ✓ / 跟随 `EffectiveTools.Elicitation` | ✓ / 跟随 `EffectiveTools.Elicitation` |
| `tools.restrictLocal` | ✓ / ✓ | ✓ / ✓ | ✓ / ✓ |
| `tools.dynamicTools` | 连接启用 `experimentalApi` 时 ✓ / ✓ | ✓ / ✓ | ✗ |
| `injectEnv.process` | ✗ | ✓ / ✓ | ✓ / ✓ |
| `injectEnv.shell` | ✓ / ✓ | ✗ | 条件（macOS/Linux 本地 bash）/ 传入非空 `ShellEnv`、扩展通过检查且 `!EffectiveTools.RestrictLocal` |
| `workspace.additionalDirs` | ✗ | ✗ | ✗ |
| `trace.prompt` | ✓ / ✓ | ✓ / ✓ | ✗ |

Pi 的 `ToolOptions.Elicitation` 有录制兼容特例：省略时不挂载合成提问扩展，只有显式 `true` 才启用。此时 `EffectiveTools.Elicitation` 报告 `false`，`Core.Start()` 仍可声明支持该扩展。

### B 组可选接口

| 接口 | Codex | Claude | Pi |
| --- | --- | --- | --- |
| `ReplayCore` | ✓ | ✓ | ✓ |
| `ConfigController` | ✓（接口断言恒成立，调用需实验能力） | ✓ | ✓（模型更新需明确 provider） |
| `Injector` | ✓ | ✓ | 条件（`Config.EnableInject` 且 Session 扩展通过检查） |
| `Archiver` | ✓ | ✗ | ✗ |

### C 组会话选项

| 选项 | Codex | Claude | Pi |
| --- | --- | --- | --- |
| `ProcessEnv` | 非空返回 `unsupported` | 支持 | 支持 |
| `ShellEnv` | 支持 | 非空返回 `unsupported` | 仅 macOS/Linux 本地 bash，且要求 `!RestrictLocal` |
| `PermissionPreset` | 支持三档 | 支持三档 | 仅 `fullAccess`；另外两档返回 `unsupported` |
| `AdditionalDirs` | 非空返回 `unsupported` | 非空返回 `unsupported` | 非空返回 `unsupported` |
| `ToolOptions.Elicitation = false` | 下发关闭配置并拦截原生提问请求（返回 `elicitation_tool_disabled`）；原生实验能力决定可请求范围，热恢复已加载 thread 时上游可能忽略 `config` 覆盖，请求开启时不覆盖宿主机 `config.toml` 的关闭项 | 保证关闭 | 保证不挂载扩展 |
| `ToolOptions.RestrictLocal = true` | 应用原生工具限制，保留 `apply_patch` 可能性；热恢复已加载 thread 时上游可能忽略 `config` 覆盖 | 应用原生工具限制 | 应用 `--no-tools`；与 `ToolApproval` 同时请求时返回 `unsupported` |
| `DynamicTools` | 启用 `experimentalApi` 时，新建通过原生命名空间注册，恢复重新绑定保存的定义。连接显式关闭实验 API 时，非空注册返回 `unsupported` | 每次附着使用独立的 SDK MCP server，支持新建、恢复和恢复并回放 | 合法的非空注册在原生创建或恢复前返回 `unsupported`。外部工具使用 `MCPServers` |
| `TraceContext` | 写入本次请求 envelope，best-effort 传播 | 写入 CLI user frame 前的 trace 环境，best-effort 传播 | 不传播 |

MCP 名称与字段级差异：

| MCP 能力 | Codex | Claude | Pi |
| --- | --- | --- | --- |
| stdio `command` / `args` / `env` | ✓ | ✓ | ✓ |
| stdio `cwd` | ✓ | 返回 `unsupported` | ✓ |
| `envFrom` | ✓ | ✓（由 SDK 解析后传入 env） | ✓（由 SDK 解析后传入 env） |
| HTTP `url` / `headers` | ✓ | ✓ | ✓ |
| `headersFrom` | ✓ | ✓（由 SDK 解析后传入 headers） | ✓（由 SDK 解析后传入 headers） |
| `envHeaders` | ✓ | 返回 `unsupported` | ✓ |
| `bearerTokenEnvVar` | ✓ | 返回 `unsupported` | ✓ |
| 原生配置合并 | 可逐字段合并；已加载 thread 可能忽略恢复配置 | 同名优先级由 CLI 与企业策略决定 | 用户或受信项目配置中的同名项优先 |
| 名称规则 | 区分大小写，列表内唯一 | 区分大小写，列表内唯一 | 区分大小写；连字符与下划线视为同一命名空间 |

### D 组原生与架构边界

| 维度 | Codex | Claude | Pi |
| --- | --- | --- | --- |
| 进程模型 | 同一 Core 的 Session 共享 app-server 连接；用 thread 隔离工作 | 每个 Session 独占一个 CLI 进程 | 每个 Session 独占一个原生 RPC 进程 |
| steer 回执 | 比较 `turn/start` 返回的 turn 身份与已确认活动 turn，报告并入或新建 | 提交 `priority="next"` 用户帧，成功写出只报告 `applied_best_effort` | 按原生命令 disposition 报告 `started`、`queued`、`handled` 或未知 |
| 审批粒度 | 三档权限预设映射审批策略、reviewer 与沙箱 | 三档权限模式映射默认、auto 与 bypass 及 Bash 沙箱 | 统一层只有 `fullAccess`，逐次审批由 adapter 专属选项提供 |
| 回放穷尽证据 | 原生主 thread 及协议读取证据 | 已保留的活动主链；核对源身份、完整范围并报告 `ordered_raw_uuid_revalidation` | 无 `since` 的 `get_entries` 所报告 `leafId` 的父链；空叶表示空分支 |
| 独立历史查询 | thread、turn、item 分页读取 | ConfigDir 范围内的本地发现、metadata、主/子消息查询 | 无独立包级查询入口；保存文件读取归回放附着 |
| 子 Agent 观察 | 交付成员、关系与工具别名；支持 `ChildDetailPolicy` | 按 task 成员与原生 task/tool alias 交付；支持 `ChildDetailPolicy` | 不建立统一子 Agent 观察 |

回放范围、身份核对和失败清理见[恢复并读取历史](design.md#恢复并读取历史)。独立查询边界见[独立历史查询](../client/history-query.md)。子 Agent 关系与详细交付见[子 Agent 观察](../client/child-observation.md)。

## 候选 Provider 评估（draft）：Antigravity ACP (`agy acp 1.5.20`)

**状态：`draft`。** 本节记录候选评估，不构成 `stable` 合同承诺，也不表示已经提供 Antigravity 适配器。实现前必须按实际版本、账号和原生握手重新核对。原始探测记录保存在 harness 之外，本页只收敛结论。

实测基线为一个隔离工作区和一个隔离配置环境，通过 ACP JSON-RPC 驱动 `agy acp`。以下取值不是最终 adapter 合同。

### A 组候选能力

| 能力路径 | 评估结果 |
| --- | --- |
| `prompt.image` | Core 与 Session 支持。握手 `promptCapabilities.image = true`。 |
| `prompt.audio` | 不支持。握手 `promptCapabilities.audio = false`。 |
| `prompt.resource` | 支持内嵌上下文。 |
| `prompt.resourceLink` | 待验证。握手仅声明 `embeddedContext`，本次探针未实测资源链接。 |
| `permissions.approvalRequest` | 支持 `session/request_permission`，实测 `allow_once` 与 `reject_once` 生效。 |
| `permissions.presets.fullAccess` | 可映射到跳过审批的原生启动方式。 |
| `permissions.presets.manualReview` | 可映射到默认模式并逐次请求审批。 |
| `permissions.presets.autoReview` | 条件支持。需要 `availableModes` 提供 auto 模式；该模式还依赖个人 Google 账号与 OS sandbox。 |
| `elicitation.form` | Core 支持 client capability；省略 `clientCapabilities.elicitation.form` 时 `ask_question` 仍在工具列表中，本次探针因参数校验失败未实测纯文本降级，Session 侧关闭语义待补测。 |
| `elicitation.url` | 不支持。 |
| `tools.elicitation` | Core 通过 ACP client capability 表达；Session 侧关闭与降级行为待补测。 |
| `tools.restrictLocal` | 不支持。没有可用的原生内置工具关闭字段。 |
| `tools.dynamicTools` | 省略。外部工具可通过 ACP 会话的 `mcpServers` 注册。 |
| `injectEnv.process` | 支持。通过启动 ACP 子进程的环境施加。 |
| `injectEnv.shell` | 不支持。ACP 没有对应的 shell 环境配置字段。 |
| `workspace.additionalDirs` | 仅握手声明 `sessionCapabilities.additionalDirectories`，实际会话传递待验证。 |
| `trace.prompt` | 不支持。没有可确认的 prompt trace 传播入口。 |

### B 组候选接口

候选评估未发现可映射为统一可选接口的实现：

| 接口 | 评估结果 |
| --- | --- |
| `ReplayCore` | 不提供。`session/load` 可以回放观察到的历史，但没有统一的穷尽证据合同。 |
| `ConfigController` | 不提供统一接口。原生 config option 和 model 更新仍待单独设计。 |
| `Injector` | 不提供。`session/inject` 与 `_session/inject` 均返回 method not found。 |
| `Archiver` | 不提供。 |

### C 组候选选项

| 选项 | 评估结果 |
| --- | --- |
| `ProcessEnv` | 可支持，但仅用于 ACP 子进程。不得借配置目录或工作区文件改变用户设置。 |
| `ShellEnv` | 不支持。 |
| `PermissionPreset` | `fullAccess` 与 `manualReview` 可表达；`autoReview` 只在 `availableModes` 含 auto 时可用。`accept-edits` 与 `plan` 不是统一预设。 |
| `AdditionalDirs` | 仅握手声明 `additionalDirectories`，实际生效行为待验证。 |
| `MCPServers` | stdio 与 Streamable HTTP 实测可连接；字段组合仍受 ACP schema 和探测范围限制，未验证的组合不得静默接受。 |
| `ToolOptions.Elicitation` | 没有 `disableBuiltInTools` 原生开关；省略 `clientCapabilities.elicitation.form` 后 `ask_question` 仍在工具列表中，是否能满足关闭合同待补测。 |
| `ToolOptions.RestrictLocal` | 不支持。无法关闭全部内置工具。 |
| `TraceContext` | 不支持向原生请求传播。 |

### D 组候选边界与硬约束

| 维度 | 评估结果 |
| --- | --- |
| 进程模型 | 拟议按 1 Session 1 process 接入（与 Claude、Pi 对齐，Session 关闭时释放对应 ACP 进程）；探针已验证单个 ACP 进程本身可承载两个并发 Session。 |
| steer 回执 | 没有统一 `StartOrSteer` 等价原语。`session/prompt` 只返回最终 `stopReason`，不提供工作身份或并入证据。 |
| 审批粒度 | 原生提供 `session/request_permission` 的 `allow_once` 与 `reject_once`；实测 `availableModes` 为 `default`、`accept-edits`、`plan`。 |
| 回放穷尽证据 | 不提供 `ReplayCore`。`session/load` 的重放观察不能替代统一回放合同。 |
| 独立历史查询 | 不提供独立 `history-query`。 |
| 子 Agent 观察 | 不正式支持。本次探针的 `invoke_subagent` 调用在参数校验阶段失败，子工具和子审批是否透传仍待验证。 |

接入前必须满足以下硬约束：

- **拟议采用 1 Session 1 process。** 为与 Claude、Pi 对齐隔离语义，拟议由 SDK 约束每会话独立进程，不复用跨 Session 的 ACP 进程（探针已确认上游单进程可承载并发 Session）。
- **严禁侵入用户配置。** 不得修改 `~/.gemini/antigravity-cli/settings.json`、`~/.gemini/config/*` 或工作区 `.agents/*` 来承载 SDK 会话配置。
- **不通过 `--agent` 承载会话配置。** 该方式依赖自定义 agent 配置且实测未能隐藏 `ask_question`（动态 MCP 工具仍可见，无内置 prompt 截断实测数据）。
- **关闭内置提问工具待补测验证。** `disableBuiltInTools` 的顶层、snake_case 和 `_meta` 变体均未生效；省略 `clientCapabilities.elicitation.form` 时 `ask_question` 仍在工具列表中，本次探针因参数校验失败未能验证纯文本降级路径。
- **不宣称支持统一子 Agent 观察。** 本次探针的 `invoke_subagent` 调用在参数校验阶段失败，子工具与子审批的透传行为仍待验证，不得据此宣称统一父子关系或回答权。
- **`autoReview` 只按握手结果启用。** 依赖个人 Google 账号和 OS sandbox；必须检查 `availableModes`，不可用时返回 `unsupported` 而非静默降级为其他权限模式。
- **`RestrictLocal` 不可用。** 原生没有关闭全部内置工具的合同；不得映射成仅关闭部分工具。
- **不提供 `Injector`、`Archiver`、`ReplayCore` 或独立 `history-query`。** 调用方只能使用已经验证的 A/B/C/D 子集。
