---
type: Specification
title: 统一 Agent 配置、输入与验收
description: >-
  提供统一 Core 与 Session 的设计导航，并规定配置、输入、追踪与验收要求。
status: stable
tags: [unified-agent, session, events]
---

<a id="统一-agent-coresession-与事件流"></a>

# 统一 Agent 配置、输入与验收

[SDK 模块设计](../../harness/index.md)提供统一 Agent 与 provider adapter 的入口。

[Core 与 Session](../../harness/modules/agent/design.md) 说明启停、输入回执和回答权限。[实时事件](../../harness/modules/agent/events.md) 说明流的生命周期、信封与工具身份。

<details>
<summary>按原章节查找模块设计</summary>

## Core 与 Session 设计

- <a id="分层与依赖"></a>[分层与依赖](../../harness/modules/agent/design.md#分层与依赖)
- <a id="sdk-构造与-core"></a>[SDK 构造与 Core](../../harness/modules/agent/design.md#sdk-构造与-core)
- <a id="core-接口"></a>[Core 接口](../../harness/modules/agent/design.md#core-接口)
- <a id="session"></a>[Session](../../harness/modules/agent/design.md#session)
- <a id="生命周期与状态"></a>[生命周期与状态](../../harness/modules/agent/design.md#生命周期与状态)
- <a id="回执"></a>[回执](../../harness/modules/agent/design.md#回执)
- <a id="输入操作的-provider-实现"></a>[输入操作的 provider 实现](../../harness/modules/agent/design.md#输入操作的-provider-实现)
- <a id="context-inject"></a><a id="仅注入上下文"></a>[仅注入上下文](../../harness/modules/agent/design.md#仅注入上下文)
- <a id="交互与回答权限"></a>[交互与回答权限](../../harness/modules/agent/design.md#交互与回答权限)
- <a id="错误模型"></a>[错误模型](../../harness/modules/agent/design.md#错误模型)
- <a id="能力接口"></a>[能力接口](../../harness/modules/agent/design.md#能力接口)
- <a id="历史查询不进入统一能力面"></a>[历史查询不进入统一能力面](../../harness/modules/agent/design.md#历史查询不进入统一能力面)
- <a id="mass-与-sdk-的职责边界"></a>[MASS 与 SDK 的职责边界](../../harness/modules/agent/design.md#mass-与-sdk-的职责边界)
- <a id="实时观察与关闭"></a>[实时观察与关闭](../../harness/modules/agent/design.md#mass-与-sdk-的职责边界)
- <a id="原生历史导入"></a>[原生历史导入](../../harness/modules/agent/design.md#mass-与-sdk-的职责边界)

## 实时事件设计

- <a id="事件流与统一事件"></a>[事件流与统一事件](../../harness/modules/agent/events.md#事件流与统一事件)
- <a id="session-附着关闭与原因稳定性"></a>[Session 附着、关闭与原因稳定性](../../harness/modules/agent/events.md#session-附着关闭与原因稳定性)
- <a id="事件信封"></a>[事件信封](../../harness/modules/agent/events.md#事件信封)
- <a id="事件与-payload"></a>[事件与 payload](../../harness/modules/agent/events.md#事件与-payload)
- <a id="工具身份provider-与-kind"></a>[工具身份、Provider 与 Kind](../../harness/modules/agent/events.md#工具身份provider-与-kind)
- <a id="工具分块例外"></a>[工具分块例外](../../harness/modules/agent/events.md#工具分块例外)
- <a id="工具状态边界"></a>[工具状态边界](../../harness/modules/agent/events.md#工具状态边界)
- <a id="json-schema-与兼容性"></a>[JSON schema 与兼容性](../../harness/modules/agent/events.md#json-schema-与兼容性)
- <a id="provider-映射"></a>[Provider 映射](../../harness/modules/agent/events.md#provider-映射)
- <a id="与-acp-adapter-的差异"></a>[与 ACP adapter 的差异](../../harness/modules/agent/events.md#与-acp-adapter-的差异)

</details>

## 打开与恢复配置

### Restrict local tools

<a id="restrict-local-tools"></a>

`Features.RestrictLocalTools` 是单个 `bool` 开关，要求 adapter 对 provider
内置的本地文件读写与命令执行工具应用可用的原生限制。`true` 请求限制，
不承诺关闭全部本地工具；默认 `false` 沿用原生配置，不主动开启工具。
该选项按 `Open`／`Resume` 操作传递，恢复时调用方必须重新声明。
它与 `AgentQuestions` 独立，不主动关闭提问、计划或其他类别工具。

| Provider | `true` 的原生映射 | `EffectiveFeatures.RestrictLocalTools` |
|---|---|---|
| Claude | `--disallowedTools` 加入 `Bash`、`PowerShell`、`Read`、`Glob`、`Grep`、`Write`、`Edit`、`NotebookEdit`、`EnterWorktree`、`ExitWorktree` | true |
| Codex | thread config 设置 `features.shell_tool=false`、`features.view_image=false`、`features.image_generation=false` | true，表示配置了上述限制 |

Claude 的 `AskUserQuestion` 仅由 `AgentQuestions` 控制。Codex 的公开配置没有
完整文件工具 deny list，也没有关闭全部工具的公开入口；`apply_patch` 仍可能
注册。因此 Codex 接受该请求并应用可用限制，不能把它解释为完整关闭。

`EffectiveFeatures.RestrictLocalTools` 在本次请求为 true 且 adapter 配置了
原生限制时为 true，默认 false。它描述 adapter 配置映射，允许 provider 之间
存在 gap，不是全部工具已关闭的证明、运行时工具发现结果或未来工具名覆盖承诺。
本选项不控制 MCP、hook、其他类别工具、子 Agent 的继承行为或 CLI 自身读取配置与
写入会话材料；不构成操作系统安全隔离，也不修改 sandbox 或 approval policy。

### Additional system prompt

<a id="additional-system-prompt"></a>

`OpenOptions.AdditionalSystemPrompt` 是唯一统一入口，字段名直接表达“追加”而不是
“替换”。它只接受 inline 文本：空字符串表示本次不请求追加；非空文本表示在
provider 内置或默认指令之后增加一段调用方指令。统一层不暴露替换内置 prompt 的
能力，也不保证追加文本相对 provider 动态段落、工具说明或子 Agent 的精确顺序和
继承关系。

| 统一输入 | Codex | Claude |
|---|---|---|
| 空 `AdditionalSystemPrompt` | 省略 `developerInstructions` | 省略 `--append-system-prompt` |
| 非空 `AdditionalSystemPrompt` | `thread/start` 与 `thread/resume` 的 `developerInstructions` | `AppendSystemPrompt` 映射为 `--append-system-prompt=<text>` |
| 替换内置系统提示 | 不提供；不设置 `baseInstructions` | 不提供；不设置 `--system-prompt` |

Claude 原生包在 `claude.Options` 与 `client/claude/types` 的 `Options` 增加
`AppendSystemPrompt string`，并由 `OptionsFromTypes` 和 `Types()` 原样往返。
该字段只接受 inline 文本；非空时生成一个 `--append-system-prompt=<text>` argv
元素，空串省略。使用 `=` 绑定值，避免以 `-` 开头的文本被当成另一个 CLI 选项。
该选项不经过 shell。统一 `agent/claude` adapter 只把
`AdditionalSystemPrompt` 填入这个原生字段。

Codex 原生字段已存在：统一 adapter 在非空时填写 `thread/start` 和
`thread/resume` 的 `developerInstructions`，空串保持省略。不得改用
`baseInstructions`，因为那是替换而不是追加合同。

首版只支持这段 inline string，不解释文件、路径、数组、模板、动态 boundary 或
secret 引用。`AGENTS.md`、`CLAUDE.md`、原生 agent 定义、配置文件和 provider
自有动态指令仍由原生 CLI/SDK 管理，统一层不合并、不读取也不改写。

`Resume` 必须由调用方重新提供完整文本；SDK 不保存上次 `Open`/`Resume` 的
prompt。空字符串表示本次调用不追加，不应被解释为清除原生会话可能保存的旧
指令；需要确定的初始指令集时，调用方应新建 Session，或恢复后显式传入完整目标
文本并接受 provider 原生恢复语义。

校验必须在原生副作用前完成。非空文本必须是合法 UTF-8，且不能包含 NUL
（U+0000）；换行、Unicode 和其他合法文本原样传递。统一入口在
`OpenOptions.Validate` 中返回 `invalid_argument`，不能先创建 thread、启动
Claude 进程或发送原生请求。直接使用原生 `claude.Options` 时，同一文本约束也在
进程启动前校验。

统一层不把 prompt 当作保密存储。Claude 会把文本放入 CLI argv，Codex 会把
文本放入 app-server 请求；统一错误、事件和日志不得回显 prompt 内容。调用方
不得依赖该字段传递密钥或恢复材料。

首版不定义 `Session.SetAdditionalSystemPrompt`、
`Session.AppendAdditionalSystemPrompt` 或等价的运行时热更新接口：

- Codex 的稳定 `thread/settings/update` 合同没有 `developerInstructions`；
  `turn/start.collaborationMode.settings.developer_instructions` 是实验性的
  collaboration mode 配置，会覆盖该模式下的 developer instructions，不是统一
  层的 live append 合同。
- Claude 的 `--append-system-prompt` 是进程启动配置；公开控制协议没有可依赖的
  稳定“修改追加提示”操作，CLI 内部设置命令不能作为公开合同。
- 要改变 prompt，调用方应结束当前 Session 后重新 `Open`，或重新 `Resume` 并
  提供完整新选项。不能假定同一 Session 的后续 turn 自动采用新文本。

`AdditionalSystemPrompt` 不增加统一 `Capabilities`、`Features`、`Event`、`Meta`
或持久化 Session 状态。两个 adapter 首版都必须实现上述映射；如果未来某一
provider 不能表达该字段，必须在原生副作用前返回 `unsupported`，不能静默忽略或
伪造已应用。

### 环境配置

<a id="environment-configuration"></a>

环境有四个不同作用域，不能用一个 `Env` 字段混合表达：

| 作用域 | 配置位置 | 影响范围 | 生命周期 |
|---|---|---|---|
| Core 进程环境 | `agent/codex.Config.Stdio.Env`、`agent/claude.Config.Env` | Codex app-server；Claude Session CLI 的基础环境 | Core 构造时固定；nil 继承在进程启动时解析 |
| Session 进程环境 | `OpenOptions.ProcessEnv` | Claude Session 自有 CLI 进程及其子进程 | `Open`/`Resume` 时固定 |
| Session shell 环境 | `OpenOptions.ShellEnv` | 仅 provider 启动的 shell / unified-exec 类子进程 | `Open`/`Resume` 时固定 |
| Prompt trace | `agent.WithTraceContext` 与 `Tracer` | SDK 将 carrier 映射到 Codex JSON-RPC request envelope 或 Claude settings `env`，并可创建本地提交 span | carrier 属于一次 `StartOrSteer`；SDK 逐次映射，不拥有 provider span/trace 生命周期 |

本设计不提供 `Input.Env` 或等价的 per-prompt 环境变量注入。Codex 没有稳定的
per-turn shell env 字段，Claude 的 user message/control request 也没有
通用 per-prompt env 入口；Claude 的 trace-only settings env 映射不能被扩展成
任意环境变量 API。trace carrier 不能用于补造该能力。

#### Core 进程环境

进程环境不是新 Session API。Codex 使用现有 `StdioOptions.Env`（统一层为
`agent/codex.Config.Stdio.Env`），Claude 使用现有 `Options.Env` /
`SessionOptions.Env`（统一层为 `agent/claude.Config.Env`）。两者对真正启动的
CLI 进程保持 Go `os/exec` 语义：nil 继承当前进程环境，非 nil 的完整 slice
替换子进程环境。只追加变量时，调用方应显式以 `os.Environ()` 为基底构造完整
环境；SDK 不隐式合并调用方 map。process-free 的 `StreamOptions.Env` /
`OpenStreams` 只保存协议快照，不启动或修改任何子进程环境，不能用于 env 注入。

Codex Core 只有一个 app-server 进程，所有 Session 共享该进程环境。
不同 Codex thread 需要不同 `ShellEnv` 时仍可共享一个 Core；不同
app-server 进程环境或隔离的 `CODEX_HOME` 必须使用不同 Core。

Claude 的 `agent/claude.Config.Env` 是 Core 提供的默认完整环境，不是每个
Session 的最终值。Claude 每个 Session 自有 CLI 进程，所以
`OpenOptions.ProcessEnv` 可以只覆盖该 Session 的进程环境；不同 Session 可以
使用不同 overlay，而不为每个 Session 重建 Core。

进程环境可能含认证秘密，统一错误、事件、Meta、日志和诊断不得包含其值。
SDK 不解析 secret 引用、不读取 dotenv，也不改写调用方 slice。

#### Session `ProcessEnv`

`OpenOptions.ProcessEnv` 只增加或覆盖 Session 所拥有 CLI 进程的环境变量。

- nil 或空 map 不改变 Core 的进程环境基底；SDK 协议默认值仍按下述规则补齐。
- 非空 map 只增加或覆盖所列变量；不提供删除、空值即 unset 或恢复 ambient
  变量的语义。空字符串是合法 value，表示把变量设置为空值。
- Claude adapter 在 `Open`/`Resume` 中生成该 Session 的完整原生
  `SessionOptions.Env`。合成规则是：

1. `agent/claude.Config.Env` 非 nil 时复制它作为基底；包括非 nil 空 slice。
2. `Config.Env` 为 nil 时调用一次 `os.Environ()` 并复制结果作为基底。
3. 按排序后的 key 将 `ProcessEnv` 追加到基底，因此同名 overlay 值在该原生
   进程环境中覆盖基底值；其他基底项及其顺序不变。
4. 若结果中没有 `CLAUDE_CODE_SDK_READS_SESSION_STATE`（变量名大小写不敏感），
   追加该变量并设为 `1`，请求原生 Session 状态通知。已有变量保留原值，包括
   空字符串；非 nil 空基底不隐式继承 ambient 环境，但仍补齐该协议默认值。

合成后的环境同时用于版本查询、Claude 配置范围发现和 Session 进程启动，不得
在一次 `Open`/`Resume` 内从不同环境快照读取。恢复身份仍由显式 `ConfigDir`
固定，不从有效环境推断；调用方应让原生 `CLAUDE_CONFIG_DIR` 与该值指向同一
配置树。
- 调用时复制并校验。key 必须非空、合法 UTF-8、不含 NUL 或 `=`；value 必须
  合法 UTF-8 且不含 NUL。key 还必须按 ASCII 大小写不敏感方式唯一，避免
  Windows 环境语义下互相覆盖；错误只包含 key 或字段名，不包含 value。
- 校验、冲突报告和追加顺序按排序后的 key 处理。非法值在版本查询、隔离检查、
  原生进程启动或 RPC 前返回 `invalid_argument`。
- `ProcessEnv` 不是 secret store。值会进入 Claude CLI 进程环境并可影响认证、
  配置、MCP、hook 及其启动的更多子进程；SDK 错误、事件和日志不包含 value，
  但不能阻止 provider 自身诊断或日志可见该值。
- Codex app-server 由同一 Core 的所有 Session 共享，没有 Session 级自有
  CLI 进程。Codex `Open`/`Resume` 收到非空 `ProcessEnv` 时，必须在本次调用
  产生原生副作用前返回 `unsupported`；若 Core 尚未启动，这包括
  app-server 进程启动前。不能改写到 `shell_environment_policy` 或 app-server
  所在进程。

支持该合同的 Claude Session 宣告 `processEnv` capability；Codex 不宣告。
capability 说明 adapter 接受该 Session 的进程环境 overlay，不说明 provider
自身的 settings `env`、认证逻辑或其他配置不会进一步改变最终行为。

#### Session `ShellEnv`

`OpenOptions.ShellEnv` 只增加或覆盖 shell 环境变量。

- nil 或空 map 不生成原生配置，不改变现有行为。
- 非空 map 只增加或覆盖所列变量；不提供删除、空值即 unset 或恢复 ambient
  变量的语义。
- 空字符串是合法 value，表示把变量设置为空值，不表示删除；删除不受支持。
- 调用时复制并校验。key 必须非空、合法 UTF-8、不含 NUL 或 `=`；value 必须
  合法 UTF-8 且不含 NUL。key 还必须按 ASCII 大小写不敏感方式唯一，避免
  Windows 环境语义下互相覆盖；错误只包含 key 或字段名，不包含 value。
- 校验和冲突报告按排序后的 key 遍历，保证同一 map 的错误选择与消息稳定。
- `ShellEnv` 不是 secret store。值会进入 native thread config 并由 provider
  处理；SDK 的错误、事件和日志不包含 value，但不能阻止 provider 自身的配置
  诊断或日志可见该值。
- Codex adapter 在创建或恢复的 raw config 中生成一个扁平 dotted path：

  ```json
  {"shell_environment_policy.set": {"FOO": "bar"}}
  ```

  它与调用方 raw config 的精确、祖先或后代路径冲突时，在
  `thread/start`/`thread/resume` 前返回 `invalid_argument`。调用方仍可用不
  相冲突的 `inherit`、`exclude`、`include_only` 等 policy 字段。
- Codex 的 `populate_env` 在应用 `set` 后还会应用 ambient `include_only`，
  并覆盖或清理保留变量。SDK 不读取或改写这些 policy 字段，因此 `ShellEnv`
  不是“最终环境必含”保证。Codex 身份/控制变量不得由该字段设置；SDK 拒绝的
  保留名称是固定版本与已知后续版本的并集，精确列表和 native merge 规则见
  [Codex 会话配置](../../client/docs/session.md#interface-codex-会话配置)。
- Codex 的该策略只影响它启动的 shell / unified-exec 类子进程，不修改
  app-server 自身环境，也不保证 MCP server、hook 或其他任意子进程继承。
- `ShellEnv` 只在 `Open`/`Resume` 时生效。Codex 已加载或运行中的 thread 可能
  忽略 `thread/resume.config` override，且没有 per-turn shell env 更新入口；
  SDK 不重启 thread、不伪造热更新成功。
- Claude 没有稳定的 shell-only 环境入口。settings `env`、Core
  `Config.Env` 与 Session `ProcessEnv` 都会进入 Claude CLI 进程环境并可影响
  更多子进程，不能冒充 `ShellEnv`。因此 Claude `Open`/`Resume` 收到非空
  `ShellEnv` 时，必须在进程启动前返回 `unsupported`。

支持该合同的 Codex Session 宣告 `shellEnv` capability；Claude 不宣告。
capability 只说明输入被按 shell-only 语义解释，不说明某个变量最终可见于每条
命令。

### MCP 配置

<a id="mcp-configuration"></a>

统一层只声明由原生 Codex 或 Claude 启动或连接的 external MCP server，不实现
MCP 连接、OAuth、健康检查、tool discovery、tool 调用或 application-hosted SDK
MCP 的 JSON-RPC 回答。后者的原始 `mcp_message` 控制仍由原生 Claude Session
和应用处理，不进入统一 MCP 配置。

Codex、Claude 和统一层都使用 `[]mcp.Server`。调用方必须显式设置 `Transport`。
[共享 MCP 配置](../../mcp/server.go)

`mcp` 包定义 `TransportStdio`、`TransportHTTP` 和 `TransportSSE`。
`TransportHTTP` 是 MCP Streamable HTTP；`TransportSSE` 是 Claude 原生包仍可
声明的旧式 HTTP+SSE。统一 Core 只接受两个 adapter 共同具备的 stdio 与
Streamable HTTP，并明确拒绝 SSE；需要 SSE 的调用方直接使用原生 `claude`
Session。统一层也不定义
`MCPConfigMode`、`inherit`/`replace`、`StrictMCPConfig` 或任何清空 native
ambient MCP 的开关。

<a id="mcp-runtime-overlay"></a>

<a id="runtime-与-session-合成"></a>

#### 宿主合成 Session 的 MCP 配置

以下 Runtime 指 MASS 宿主维护的资源。SDK 的入口是 Core，调用方负责在每次 `Open`、`Resume`
以及通过 `Core.Resume` 完成的显式 load 之前合成最终列表：

- 不使用 Runtime 默认项的调用方直接把完整列表放入
  `OpenOptions.MCPServers`，Core 不自行补充默认 MCP。
- 合成键是区分大小写的 server `Name`。
- Session 声明与 Runtime 默认项同名时，Session 项整体替换 Runtime 项，不做字段
  级合并，也不继承 Runtime 项未声明的 Args、Env、Headers 或其他字段。
- 只在 Runtime 中出现的 server 继续保留；只在 Session 中出现的 server 追加。
- Runtime 列表和 Session 列表分别要求 name 唯一；跨层同名合法，并由 Session
  项确定最终值。
- Session 列表为空表示不覆盖 Runtime，不能表示“删除全部 Runtime MCP”。需要
  空集合时由 Runtime 配置本身提供空集合。
- Session 项也不能删除单个 Runtime 默认项；统一层不定义 tombstone、禁用标记
  或按 name 删除操作。需要减少默认项时修改 Runtime 配置。
- Core 只接收合成后的 `OpenOptions.MCPServers`，不知道某一项来自 Runtime
  还是 Session，也不再次覆盖、去重或继承。

该规则只合成调用方拥有的 Runtime 配置。Codex 或 Claude 自己从用户、项目、
企业设置发现的 [native ambient MCP](../../GLOSSARY.md)仍由原生 CLI 管理。
集中声明的最终列表不能保证整体替换或删除 ambient 同名项：Codex 会按字段递归
merge，Claude 的同名优先级属于目标 CLI 的实现行为且可能受企业策略拒绝。
需要确定性 server 集合时，调用方必须隔离原生配置来源或外层执行环境。

#### Adapter 映射

| 统一字段或能力 | 约束 | Codex | Claude |
|---|---|---|---|
| `Name` | 非空、合法 UTF-8、无 `.`、列表内唯一 | `mcp_servers.<name>` key | `mcpServers.<name>` key |
| `Transport` | 必须显式提供；统一层拒绝 `sse` | 只接受 `stdio` 或 `http` | 接受 `stdio`、`http` 或 `sse` |
| `Command` / `Args` / `Env` / `EnvFrom` | 只用于 stdio | 合成 `env` 并传递 `command` 和 `args` | 合成 `env` 并传递 `command` 和 `args` |
| `Cwd` | 只用于 stdio | `cwd` | 不支持 |
| `URL` | 只用于 HTTP | `url` | `url` |
| `Headers` / `HeadersFrom` | 统一层只用于 HTTP | 合成 `http_headers` | 合成 `headers` |
| `EnvHeaders` | 只用于 HTTP；值是环境变量名 | `env_http_headers` | 不支持 |
| `BearerTokenEnvVar` | 只用于 HTTP；值是环境变量名 | `bearer_token_env_var` | 不支持 |
| 旧式 HTTP+SSE | `mcp.TransportSSE` 只供原生 Claude | 不支持 | 原生包支持，统一层不暴露 |

adapter 必须拒绝无法表达的字段，不能静默丢弃或改写成其他字段。`Cwd` 与
`EnvHeaders`、`BearerTokenEnvVar` 存在于统一结构是为了保留 Codex 的原生安全
引用能力；Claude adapter 在启动进程前返回 `unsupported`。

#### 校验、生命周期与敏感值

- `Transport` 不能由 `Command`/`URL` 推断；缺失、未知或统一层不支持的
  transport 返回 `invalid_argument`。
- stdio 必须有非空 `Command`，可配置 `Env` 和 `EnvFrom`。
  HTTP 必须有非空 `URL`，可配置 `Headers` 和 `HeadersFrom`。两组字段按 transport 校验。
- 文本、名称、map key 与 value 必须是合法 UTF-8。结构校验和 provider 字段
  支持检查都在原生进程启动或 thread RPC 前完成。
- slice 和 map 在进入 Core 时复制；调用方后续 mutation 不影响已经开始的
  Open/Resume。
- `Env` 与 `Headers` 使用同一种条目。每个条目指定 `name`，再用 `value` 指定字面值，
  或用 `valueFrom.fileKeyRef` 从文件读取一个键。显式空值用 `value: ""`。
- `EnvFrom` 与 `HeadersFrom` 使用 `fileRef` 导入整个文件。列表中靠后的来源覆盖
  靠前来源，显式条目覆盖批量导入。同一显式列表内重复的名称会报错。环境变量名
  按原样比较，HTTP Header 名按大小写不敏感比较。
- 文件引用默认使用本地绝对路径。调用方可以提供 `MCPFiles` 和相对路径。使用
  `os.Root.FS()` 限制调用方提供的文件访问。每次打开或恢复时读取当前内容。文件使用 `KEY='value'`，支持空行、全行注释
  和多行值。SDK 按字面量解析引号内的内容，原生 CLI 仍可按自己的配置规则处理变量。
- 文件错误和配置错误不包含值。解析后的值会进入原生配置，包括 Claude 的 `--mcp-config`
  argv、进程环境或 Codex 的 thread config。Claude 的传递规则见
  [原生 MCP 配置](../../client/claude/README.md#external-mcp-servers)。
  调用方负责保护原生进程及诊断记录。
- `Open`/`Resume` 成功不等于 MCP server 已连接、认证成功或暴露了工具，也不
  新增统一 Capability 或 tool discovery 结果。
- Resume 必须重新提供完整最终列表；SDK 不保存上次 Session 的 MCP 配置。
  Codex 对仍被观察或运行的 warm loaded thread 可能忽略 resume config，统一层
  不承诺运行中热替换 MCP tool set。

### 会话级模型与 effort

`SessionConfig` 的全部字段只有 `Model` 和 `Effort`。两者都使用
provider 原生字面值，不在统一层定义模型别名、模型目录或 effort 枚举。

#### 启动与恢复

- 空字符串表示不传递该选项，由 provider 使用自己的默认值或恢复语义；适配器
  不得填造跨 provider 默认值。没有“清空为默认值”的独立请求。
- 非空值原样传递，不 trim、不大小写转换、不做别名映射，也不把一种 provider
  的档位翻译成另一种 provider 的档位。值是否有效由原生接口判定。
- 选项在 `Open` 或 `Resume` 时用于建立主 Session，不是逐 turn 选项，也不
  自动作用于子 Agent。
- 所有 adapter 必须先在原生进程或协议写入前完成自身可判定性检查。某项无法
  被该 provider 执行时返回 `unsupported`，不能忽略该字段后继续打开 Session。
- 原生明确拒绝模型或 effort 时保留原生原因并返回 `native_rejected`；只有原生
  派发结果本身无法确定时才返回 `outcome_unknown`。不得因配置失败自动换成默认
  模型、降低 effort 或重试。

`Resume` 携带非空值时请求原生恢复路径应用这些值。Codex 的原生 resume 接受
模型和配置覆盖；Claude 以带 `--resume` 的新进程启动，因此创建参数可用于该次
恢复。若以后某个 provider 不能接受恢复覆盖，它必须在副作用前拒绝，不能悄悄
沿用旧值或忽略请求。

#### 运行时更新

支持运行时更新的 Session 实现 `ConfigController`。调用 `SetConfig` 时每次使用一个
配置 ID 和一个值。支持的 ID 为 `model` 和 `effort`。[配置接口和回执](../session_config.go)

该接口沿用以一个配置 ID 和一个值更新 Session 的请求形状，但不复制任意配置
目录、布尔选项或 provider 自定义配置项。常量值是统一层 ID，不是任一
provider 的原生 config ID；adapter 负责映射到对应原生字段。

- 只接受本节定义的两个 `ConfigID`。未知 ID、空 ID、空 `Value` 和无法编码的值
  在原生写入前返回 `invalid_argument`；运行时空字符串不是“省略”或“恢复默认”。
- 不定义跨 provider 的 `"default"`、清空或别名语义。任何非空值都按原生字面值
  传递；provider 是否接受由原生接口决定，不得由适配器自行替换成默认值。
- 已知但该 Session 不可用的 provider 能力在原生写入前返回 `unsupported`。
- 每次只修改一个字段，不提供“模型与 effort 同时原子更新”的请求。统一层
  不定义多个并发 `SetConfig` 的全局顺序；调用方需要顺序时必须自行串行调用。
- 适配器不合并请求，也不与 `StartOrSteer`、`Interrupt` 或 `Close` 建立隐式
  调度。
- 更新只承诺影响后续 turn。若当前仍有执行，是否立即影响该执行由原生行为
  决定；适配器不等待 idle、不中断、不 steer、不重建进程，也不自动重试。
- 成功回执的 `Acceptance.NativeAccepted` 只表示原生接受了控制请求。
  统一层不缓存当前配置，也不从回执、请求值、后续 turn 文本或耗时推断配置
  是否生效。原生拒绝返回 `native_rejected`；派发结果未知返回
  `outcome_unknown`。
- 原生写入前失败时 `Sent` 为 false；原生拒绝时 `Sent` 为 true 且
  `NativeAccepted` 为 false；结果未知时 `Sent` 为 true 且 `NativeAccepted`
  保持 nil。调用方必须按错误分类处理，不能把失败或未知结果当成已生效。
- 重复设置同一值不是幂等成功证明，也不保证产生可观察的变更。适配器不因本地
  相等判断跳过原生更新。

运行时更新不自动作用于子 Agent，也不把成功回执转换成统一的“已生效”事件。
本版不新增配置更新事件，`SetConfig` 的结果只通过 `ConfigReceipt` 交付。
`EventSessionConfigOptionUpdate` 保持既有 ACP-shaped 合同；当前 provider 不能
提供完整 option catalog，因此 adapter 不合成完整快照。`thread/settings/updated`
等原生通知无法形成完整 catalog 时继续按既有 `config_options_unsupported` gap
交付。

#### Adapter 映射

provider 映射如下：

| 配置 ID | Codex `Open` / `Resume` | Codex 运行时 | Claude `Open` / `Resume` | Claude 运行时 |
|---|---|---|---|---|
| `model` | `SessionConfig.Model` 映射到顶层 `model` 参数 | 原生 `SetModel` 映射到 `thread/settings/update` 的 `model` | `SessionConfig.Model` 映射到 `--model=<value>` | 原生 `SetModel` 映射到 `set_model` control request |
| `effort` | `SessionConfig.Effort` 映射到配置键 `model_reasoning_effort` | 原生 `SetThinking` 映射到 `thread/settings/update` 的 `effort` | `SessionConfig.Effort` 映射到 `--effort=<value>` | 原生 `SetEffort` 映射到 `get_settings` 预检后的 `apply_flag_settings.effortLevel` |

Codex 恢复继续显式使用 `excludeTurns: true`，配置传递不得改变恢复身份或把
保存历史转换成 live 事件。Claude 恢复按只读 `get_status` 核对 Session ID 和 cwd，并校验后续原生 init；
统一层不从恢复响应或 init 保存当前配置状态。

Codex 的运行时 thread settings 需要 experimental API；初始化时未启用该能力，
必须在写入前返回 `unsupported`。`thread/settings/update` 的接受回执不是配置
已生效的证据。

Claude 的运行时 effort 必须通过原生 `claude` 包提供的
`apply_flag_settings` control request 实现，不能映射到
`set_max_thinking_tokens`，也不能通过重启进程应用。模型与 effort control ack
只表示原生接受，不建立当前配置快照。

`apply_flag_settings` 会合并 flag layer。Claude 在改变 `effortLevel` 时还会
依据当前 `ultracode` 值保持或关闭该设置；原生 `SetEffort` 必须保留不相关且
仍然有效的 flag settings，或在无法确认当前值时在写入前返回 `unsupported`。
统一层不暴露、推导或修改这些额外的原生设置。

#### 不支持的共享配置

`SessionConfig` 和 `ConfigID` 仅承载模型与 effort。创建和恢复的权限由
`OpenOptions.PermissionPreset` 设置，原生权限字段由具体 adapter 接收。见
[权限预设 ADR](../../docs/adr/0005-session-permission-presets.md)。

### 能力与功能

能力常量及 `Capabilities.Supports` 的识别范围见[能力声明源码](../capabilities.go)。

- `Start` 返回 Core 的基础支持面；`Session.Capabilities()` 返回该 Session
  实际可用的支持面，可以等于或窄于 Core。
- 缺失或 false 都表示调用方不能假定支持。能力存在也不绕过当前 Session 状态。
- `EffectiveFeatures` 表达本次请求的有效 adapter 映射，不能仅从 `Capabilities`
  推断；它不是运行时工具清单或安全隔离证明。`RestrictLocalTools` 的部分支持
  按[限制本地工具](#restrict-local-tools)解释。
- `AdditionalSystemPrompt` 是 `Open`/`Resume` 输入，不是运行时能力或 feature；
  它不进入 `Capabilities`，也不能通过 `EffectiveFeatures` 表达。
- `processEnv` 表示非空 `OpenOptions.ProcessEnv` 能被该 Session 解释为自有
  CLI 进程环境的 additive overlay；`shellEnv` 表示非空 `ShellEnv` 能被按
  shell-only 语义解释。两者不互相蕴含，也不表示 MCP、hook 或其他任意子进程
  必然继承。
- `promptTrace` 表示来自 context 的有效 carrier 或 tracer-created child
  carrier 会被尝试送入 provider native 提交路径。传播是 best-effort：
  carrier 无效、Claude 完整 control 后的拒绝或等待超时、并发覆盖只影响 trace
  归属，不改变健康 transport 上的输入接纳与业务错误；实际 transport 写入失败
  或挂起遵循正常失败和取消合同。它不表示本地 span 存在；配置了 `Tracer` 的 Session 总
  可使用同一 context 创建本地 span，即使 `promptTrace` 为 false。该能力为
  false 时 context carrier 不返回 `unsupported`，只是不进入 provider request。
  它也不保证每次调用产生新的 provider span，或隔离 provider turn、进程环境
  和后续工具；这些 provider 差异以 [Prompt trace](#prompt-trace) 为准。
- Codex 与 Claude 都支持权限、表单、URL 和 `promptTrace`。`AgentQuestions`
  只控制原生模型提问工具。独立 MCP 表单与 URL 请求有各自的交互入口。
  [Codex 包合同](../codex/doc.go) · [Claude 包合同](../claude/doc.go)
- Codex 支持 `shellEnv`，Claude 支持 `processEnv`。调用方依据当前 Session 的能力判断
  输入类型及其余可选操作的可用性。

## 输入与内容块

[输入与内容块源码](../input.go) · [内容块 JSON 编码](../content.go)

内容块采用源自 MCP `ContentBlock` 的五种类型，与 MASS 共享类型集合。
`ContentBlock` 的五个指针分支必须且只能有一个非 nil；JSON 继续使用原有 `type`
判别字段和对应分支字段。数组顺序
是内容顺序；`image`、`audio` 的 `Data` 和资源的 `Blob` 是不带 data URI 前缀的
Base64 原文。`resource` 必须且只能在 `Text`、`Blob` 中提供一种正文。
Go 的 `ContentBlock.EmbeddedResource` 分支对应 JSON 的 `type: "resource"`，
正文仍位于 `resource` 字段。

`Input.Content` 不能为空。`StartOrSteer` 在写入前校验所有块，并按原顺序编码。
任一块缺少原生映射时，整个输入返回 `unsupported`。两端均拒绝带 annotations 的块。

各类型的原生输入映射和链接默认行为见 [ADR 0006](../../docs/adr/0006-structured-prompt-content.md)。
能力位表示适配器可以编码该类内容。原生端及其模型决定是否接受和读取内容。

Claude 观察到同时含文本和 `tool_result` 的原生 user frame 时，整帧报告
`user_message_mixed_content_unsupported`。纯文本数组作为一个 `UserMessage.Content`
交付，纯工具结果数组按工具结果交付。[Claude 混合内容 ADR](../../docs/adr/0001-claude-mixed-user-content.md)

## Prompt trace

<a id="prompt-trace"></a>

Prompt trace 是单次输入调用元数据，不是环境变量，也不是 Session 持久状态。
它通过 `context.Context` 与 `StartOrSteer` 关联；统一层只使用 W3C Trace
Context 原文，不解析 trace 后重建 ID，不依赖某个 OpenTelemetry SDK。

SDK 合同与原生 Agent 行为分开：SDK 只提取并校验 carrier、创建可选本地
span、把它映射到原生提交入口，并保持 best-effort。provider 是否创建 span、
steer 是否复用原 turn trace、settings env 是否被后续工具或排队 prompt 读取，
都由 Codex/Core 或 Claude CLI 决定；这些差异被接受，但不是 SDK 新增或保证的
语义。

[TraceContext、Tracer 和 Span 源码](../trace.go)

`OpenOptions` 不增加 tracer。具体 adapter 的 `Config` 增加可选
`Tracer agent.Tracer`；Core 构造时固定，调用方可实现按租户路由的 tracer，
但该路由不进入统一 Session 合同。

`Tracer.StartSpan` 同时收到调用 context 和可选的 W3C parent。`parent` 非 nil
时，实现必须把它作为新建 span 的父级；nil 时才可从 `ctx` 读取自己的 active
span。`ctx` 仍用于 tracer 自己的取消、采样和导出编排。

调用方在每次提交前设置 context carrier：

```go
ctx = agent.WithTraceContext(ctx, traceCtx)
receipt, err := session.StartOrSteer(ctx, input)
```

`TraceContext` 只作为 Go 调用元数据存在，不进入 `Input`、统一 `Event`、`Meta`
或持久化 Session 状态。`StartOrSteer` 在调用 tracer 或写入原生帧前读取并复制
当前 carrier，之后不再读取可变状态。

- `Traceparent` 的合法形式遵循 W3C：当前接受 version `00` 的固定
  `00-<32 lowercase hex>-<16 lowercase hex>-<2 lowercase hex>` 形式，以及
  非 `ff` 未来版本的同一基础字段和规范允许的扩展后缀；trace ID 和 parent ID
  不得全零。
- `Tracestate` 为空表示省略；非空时必须是合法 W3C `tracestate`，只与有效
  `traceparent` 一起发送，原样保留而不重排或截断。
- 校验按字节进行；CR、LF、NUL、非 ASCII、错误分隔符、错误长度或全零 ID
  视为无效 carrier。

`WithTraceContext` 不执行 I/O，也不返回 error；调用方若需提前检查，可调用
`Validate`。无效 carrier 在 SDK 中按“无 provider carrier”处理，不能写入原生
request，也不能导致输入失败。Tracer 的显式 parent 同样只在载体有效时设置；
tracer 仍可从原 context 读取自己的 active parent。

每次被 Session 接纳的 `StartOrSteer` 按以下顺序处理：

1. 输入接纳阶段读取 `TraceContextFromContext` 并尝试校验。无效 carrier 视为
   没有 context parent，不改变输入接纳，也不省略 SDK 本地 span。
2. adapter 完成 adapter-specific 输入校验，并完成本地并发、关闭和未知状态
   接纳。未接纳的调用不启动 span。
3. 配置了 tracer 时，在本地接纳输入后、原生写入前创建一次
   `agent.start_or_steer` span。context carrier 存在时作为显式 parent；不存在
   时 tracer 可从同一个 `ctx` 取得自身可识别的 active parent。tracer 返回 nil
   表示没有 SDK span。
4. span carrier 有效时优先作为 provider trace carrier；span 缺失或 carrier
   无效时回退到有效 context carrier。两者都不存在时用零原生 carrier 覆盖传入
   context 中可能残留的原生 helper 值，再跳过 provider 传播。
5. Session 宣告 `promptTrace` 时，adapter 尝试把选定的有效 carrier 送入原生
   提交路径；未宣告时跳过 provider 传播，但上面的本地 span 仍正常结束。
   provider control response 是 best-effort，拒绝或等待超时不能改变健康
   transport 上的输入接纳；transport 写入失败或挂起遵循既有失败和取消合同。
6. 对每个非 nil span，`StartOrSteer` 返回前恰好调用一次 `Span.End(err)`。
   span 只覆盖本地接纳、可能的原生写入和调用返回，不覆盖 turn 开始、执行
   完成、审批等待或后续事件。

实现不得从 tracer/span 回调阻塞网络、等待导出或 panic；正常 telemetry 失败
必须退化为无 span，不能改变 `StartOrSteer` 的业务结果、取消或关闭。SDK 不
自行生成 trace/span ID；没有 tracer 时只有 context 中的 W3C carrier 会被
传播。SDK 对 tracer/span 的调用做 panic 隔离，panic 与普通 telemetry 失败
一样退化为无 span。

不引入 OpenTelemetry 或其他 tracing SDK 作为生产依赖。`TraceContext`、
标准库 context helper 和 `Tracer`/`Span` seam 已覆盖 W3C parent propagation
与一次提交 span；OpenTelemetry 调用方可在仓库外部实现 adapter，从同一个
`context.Context` 读取 active span、开始子 span，并用 W3C propagator 生成
`TraceContext`。把 OTel 引入唯一 module 会扩大所有使用方的依赖图和版本兼容
面，也会把 SDK 合同绑定到一种 telemetry 实现。多个上层应用若需要相同 bridge，
应在 SDK 外部共享 adapter，而不是进入 `agent`、`codex`、`claude` 或原生
`types` 的生产依赖。

SDK 对 provider 的映射义务：

| 项 | Codex | Claude |
|---|---|---|
| context carrier | 作为本地 span parent；Session 宣告 `promptTrace`，有效时写入原生请求 | 作为本地 span parent；Session 宣告 `promptTrace`，有效时映射到原生 `claude.TraceContext` |
| SDK span | 配置 tracer 时为每次已接纳的 `StartOrSteer` 创建 | 同样创建，只覆盖 SDK 调用 |
| 原生提交入口 | JSON-RPC request envelope 顶层 `trace`；不在 `turn/start.params` 内 | 同一常驻 CLI 上，在写入 user frame 前通过 `apply_flag_settings.settings.env` 设置 `TRACEPARENT`/`TRACESTATE`；不重启进程 |

以下是原生 Agent 行为，只用于说明两个运行时的差异，不是 SDK 合同：

| 项 | 原生 Codex | 原生 Claude |
|---|---|---|
| busy turn / steer | 原生 Core 把 `turn/start` 接纳为 steer 时不创建新的 turn 执行 span，继续使用原 turn 的 trace；新 carrier 不替换 active turn trace | 不适用 |
| trace 状态范围 | 每次 request 的 envelope carrier 独立；入队输入不再携带 carrier，后续模型/工具使用 turn 建立时的 trace | settings env 是 CLI 进程级状态；快速排队的前序 prompt、当前 turn 的后续新工具或新建子进程都可能看到后一次 env；已有进程不保证更新 |
| shell/MCP 可见性 | prompt trace 不自动变成 Bash/MCP 子进程的 trace env | 新启动的 Bash/PowerShell 或其他工具子进程可能继承当前 `TRACEPARENT`/`TRACESTATE`，是否读取由 CLI 和工具决定 |
| provider span | SDK 不保证原生实现是否创建、复用或关联 span | 是否导出关联 span 受 CLI 版本、telemetry 配置和工具行为影响；SDK 不保证 |

这些原生结果不会改变 SDK 的输入接纳或业务错误，也不能由 SDK synthetic 测试
证明。SDK 不模拟原生 steer 状态机、不重定向 turn trace、不按工具调用快照
隔离 env，也不把 settings 更新成功解释为 provider span 已关联。配置 `Tracer`
时，SDK 仍为每次已接纳的 `StartOrSteer` 创建自己的
`agent.start_or_steer` span；它不是 provider span，也不改变上述原生 trace
归属。

统一 Codex adapter 把 `agent.TraceContext` 转换为原生
`types.W3cTraceContext`，再通过 `codex.WithTraceContext` 把 carrier 放入传给
`codex.Session.Submit` 的 context。原生 helper 只由 `Session.Submit` 消费；
低层 `Client.Call`、`StartThread` 和 `ResumeThread` 不增加 trace 参数，也不
隐式读取该 context value。

Codex 的 envelope `trace` 使用：

```json
{
  "id": 7,
  "method": "turn/start",
  "params": {"threadId": "thread-1", "input": []},
  "trace": {
    "traceparent": "00-...-...-01",
    "tracestate": "vendor=value"
  }
}
```

`trace` 与 `params` 平级，params 内不新增同名字段。envelope 有有效 carrier 时
provider 使用它；没有时 app-server 可以按自身行为回退到进程 `TRACEPARENT`，
SDK 不为每个 prompt 改写进程环境，也不把该回退作为 SDK 行为。SDK 只写入本次
request 的 envelope carrier；不承诺它变成 Bash/MCP 子进程的 trace env。需要
固定 shell trace 时只能另行设置 `ShellEnv`，不能得到 per-prompt 变化。

原生 Codex 可能把 busy turn 上的 `turn/start` 判为 `Steered`。这是 pinned
Codex/Core 原生行为，不是 SDK 新增或保证的语义：本次 RPC 的 envelope `trace`
最多作为该次 request 和输入接纳路径的 parent；原生实现可把既有 `turn.id`
记录到该 request span，但不会改写 active turn 的 trace context，也不会回溯
重挂已经产生的 span。输入被接纳后，Core 队列中的 `TurnInput` 不带 trace
carrier，因此该 turn 后续的模型、工具和执行工作仍使用 turn 建立时的 trace。
SDK 不模拟这套状态机，也不承诺“新 carrier 会替换或延续 active turn trace”。
若调用方希望同一 turn 的多条输入在观测上可关联，应复用同一 carrier，并在
自己的观测系统中按 `turn.id` 或其他业务身份建立关联。显式低层 `turn/steer`
不属于本设计路径；统一 adapter 只使用 `turn/start` 的原生 start-or-steer
语义。

统一 Claude adapter 把 `agent.TraceContext` 转换为原生 `claude.TraceContext`，
再通过 `claude.WithTraceContext` 放入传给 `claude.Session.Submit` 的 context。
原生 helper 使用私有 context key。[Claude trace 源码](../../client/claude/trace.go)

`Session.Submit` 在原生写入前提取并复制 carrier，按
[prompt trace](#prompt-trace) 的 W3C 规则尝试校验。它复用 Claude CLI 已经
用于运行时 effort 的 `apply_flag_settings` 路径，在同一个常驻 CLI 上逐 prompt
切换 trace；不得因 prompt trace 重启进程。`Session.Submit`、trace settings
更新和 `SetEffort` 共用一个本地串行 gate，保证 apply 与 user frame 两个写入
不被其他 SDK 调用插入。只有需要改变 trace 状态时，才发送 control request：

1. 有效 prompt trace 的目标值是 carrier；无 prompt trace 但此前应用过覆盖时，
   目标值是 `Open` 时从有效进程环境捕获的 startup baseline，没有 baseline
   则两个变量都为空；无 prompt trace 且没有旧覆盖时跳过 settings 更新。
2. 发送 `apply_flag_settings`，`settings` 只增加 `env` 字段：

   ```json
   {
     "type": "control_request",
     "request_id": "go_7",
     "request": {
       "subtype": "apply_flag_settings",
       "settings": {
         "env": {
           "TRACEPARENT": "00-...-...-01",
           "TRACESTATE": "vendor=value"
         }
       }
     }
   }
   ```

   两个变量总是同时出现。没有 `tracestate` 时写空字符串，不能用省略字段的
   方式清除旧值。该请求不得清除不相关的 flag settings，尤其不能改写
   `effortLevel` 或 `ultracode`。
3. 完整写出 control frame 后的 settings response 是 best-effort。成功时记录
   目标状态；拒绝、等待超时或未知响应时记录状态未知，只要 transport 和调用
   context 仍可用，就继续写入 user frame。control 写入阻塞时使用既有取消机制
   关闭 transport 并释放 gate；部分写、短写或其他 transport 写入失败终止交互，
   返回既有 transport 错误和未知结果，不追加 user frame 或返回 `Written=true`。

下一次提交在状态未知时重新写完整目标值；这是唯一的重试机制。SDK 不等待
prompt 开始信号，不维护 pending UUID 或 dequeue acknowledgment，也不等待
整个 turn。等待 control response 或调用 context 结束仅用于确定 apply 结果，
不是 prompt 出队确认。若前一条 prompt 仍由 CLI 内部队列暂存且尚未取走，后
写入的 env 可能作用于它；该 trace 归属误差被明确接受。无 prompt trace、且
此前没有 trace override 时，不产生额外 control roundtrip。

以下现象来自 Claude CLI 原生行为，不是 SDK 新增或保证的语义：settings env 是
CLI 进程级状态，不提供 prompt/turn 隔离。trace env 写入后，当前 turn 的后续
新工具调用、工具启动的新子进程或随后 prompt 都可能读取到当前值；已经启动的
进程不保证更新。SDK 的合同止于在 user frame 前尽力执行 settings 写入并保持
本地顺序；它不按工具调用快照或重写环境，也不把下一 prompt 的 baseline 恢复
解释为收回已经传播的 trace。该跨 prompt、跨工具的影响是明确接受的原生 Agent
行为；需要严格归属时，调用方必须使用原生 Agent 自己保证隔离的机制，不能
仅靠本 SDK 的 context carrier。

上述能力属于 Claude 原生 stream-json/control 合同，不是 ACP 兼容层。
ACP adapter 若接入 `_meta`，应把字段映射到同一原生 helper。SDK 不依赖
ACP 社区实现，也不复制其严格归属状态机。设置 trace env 成功只证明 CLI 接受了
settings 更新，不证明目标 CLI 版本导出正确关联的 provider span。

## 验收

- 统一核心遵循[生产依赖规则](../../docs/architecture.md)，不导入 `codex`、`claude` 或 MASS。
- 统一核心没有 OpenTelemetry 或其他 telemetry 生产依赖；`Tracer` 的第三方
  adapter 可在仓库外部实现，不能进入 SDK 生产依赖树。
- 每个 adapter 只导入对应的原生 SDK，原生包不导入统一层。
- `agent/internal/corelease` 的依赖门禁只允许标准库和公开 `agent` 合同；两个
  adapter 都通过该模块覆盖 Start 单次获取、in-flight Open/Resume 拒绝 Stop、
  失败 Open 自动结算、终止性 Stop 与 release 错误缓存，且不保留重复生命周期
  状态、计数器、Session 集合或私有 reserve/complete helper。
- `agent/internal/eventstream` 的直接依赖只允许标准库、公开 `agent` 与
  `internal/queue`；传递依赖仅增加已审核 carrier validator 与 golib/channx。
  两个共享模块均不导入原生 SDK、adapter 或 interaction state machine。
  离线测试覆盖一次 claim、自然终止前的事件保留、显式关闭前拒绝取流、
  关闭事件排序、稳定 cause、清理错误缓存，以及先 release 后 Done。
- `agent/internal/interactionledger` 只保存统一权威状态；其测试覆盖唯一引用、
  单调注册顺序、一次 claim、NotSent 回滚、完成等待和结算优先级。adapter 的
  私有 registry 仍独占原生 request、handle、reply construction 和查询。
- Core 基础 Capabilities 由 adapter 供给并由生命周期冻结；Session 级能力
  只能窄化，不修改 Core 级快照。Claude Start 不启动进程，每个 Session
  仍独占并关闭自己的原生 CLI 进程。
- `Capabilities.Supports` 识别 `processEnv`、`shellEnv` 与 `promptTrace`；
  未知能力仍返回 false，不能仅凭 map key 透传。
- Core、Session、EventStream、Input、Answer 和可选能力有公开接口编译测试。
- Core 进程环境测试固定 Codex 与 Claude 的 nil 继承、非 nil 整体替换和
  slice 复制语义，并覆盖非 nil 空 slice 与 nil 的区分；进程启动前修改调用方
  slice 不影响实际环境。进程环境 sentinel 不出现在错误、事件或日志。
- Claude `ProcessEnv` synthetic 测试固定 `Config.Env` 为 nil 时以一次
  `os.Environ()` 快照为基底、非 nil 时以完整 slice（包括非 nil 空 slice）为
  基底，并按排序 key 追加 overlay；同名项由 overlay 覆盖，空字符串保留为
  空值，其他基底项顺序不变。两个 Session 可使用不同 overlay，调用方 map 和
  base slice 不被修改。
- `ProcessEnv` 的非法 key/value、非空 key 的 ASCII 大小写不敏感重复项在版本
  查询、Claude 进程启动、Codex app-server 启动或 thread RPC 前失败；env
  value sentinel 不出现在错误或事件中。Codex 非空值返回 `unsupported`，不能
  落到 app-server 或 shell 配置；Claude 非空值必须出现在原生
  `SessionOptions.Env` 中。
- Codex `ShellEnv` synthetic 测试固定 `thread/start` 与 `thread/resume` 的精确
  `shell_environment_policy.set`，复核空值省略、additive set、调用方 config
  和 `ShellEnv` map 不被修改、以及路径冲突在原生 RPC 前失败；非法 key/value、
  大小写不敏感重复 key 与列明的 Codex 保留变量被拒绝，env value sentinel
  不出现在错误、事件或日志。
- Claude 非空 `ShellEnv` 在 CLI 启动前返回 `unsupported`，fake peer 未收到
  Session 启动或 RPC；不接受用进程环境或 settings `env` 冒充 shell-only。
- Codex prompt trace synthetic 测试固定 envelope 顶层 `trace` 与
  `turn/start.params` 的分离、无 trace 时字段省略、`agent.WithTraceContext`
  到原生 `codex.WithTraceContext` 的转换、tracer-created child context 的
  优先级，以及非法 W3C carrier 省略 envelope `trace` 但 prompt 仍照常提交。
- Codex 连续提交使用不同 carrier 时，每次 `turn/start` 只编码当次 carrier；
  SDK 不缓存前一次 carrier，也不把 steer 解释成替换 active turn trace。
  该测试只证明 SDK 的 per-call wire 与无状态性；active turn 继续使用原 trace
  属于 pinned app-server/Core 行为，不在 synthetic SDK 测试中伪造。
- 原生 `codex.WithTraceContext` 只由 `Session.Submit` 消费；低层
  `Client.Call`、`StartThread`、`ResumeThread` 不增加 trace 参数，也不读取该
  context value。原生 `types.W3cTraceContext` 按 pinned `rpc.rs` 手写并有独立
  往返测试，协议来源和 capability 记录把 `request-trace-context` 的已支持
  范围限定到这一 Session prompt 路径，不声称其他 raw call 自动支持。
- `Input` JSON 合同没有 `trace` 字段；JSON 往返不携带 context carrier，carrier
  也不进入统一 `Event`、`Meta` 或 Session 状态。
- Trace seam 测试使用 fake tracer 验证每次已接纳的 `StartOrSteer` 至多一个
  `agent.start_or_steer` span、`End(err)` 恰好一次、span 在调用返回前结束；
  tracer 返回 nil 时不调用 `End`；非 nil span 的零值 carrier 不改变输入结果
  且仍恰好 `End` 一次；未接纳调用不创建 span。context carrier 是显式
  parent，非法 carrier 按缺少 provider parent 处理且不改变输入结果；
  `TraceContextFromContext` 只返回当前值，不暗含校验；派生 context 继承该
  value，重复 `WithTraceContext` 以后一次为准。
- Claude prompt trace synthetic 测试固定输入前的精确
  `apply_flag_settings.settings.env`，两个 trace 变量总是同时出现，缺失值为
  空字符串；tracer-created child context 优先于 context carrier，非法 W3C
  carrier 只跳过 provider 传播，user frame 仍照常写入。无 prompt trace 且无
  旧覆盖时不发送额外 control；有旧覆盖时下一条无 trace prompt 恢复 `Open`
  时捕获的 startup baseline，baseline 缺失则写空值。该 request 不清除
  `effortLevel`、`ultracode` 或其他无关 flag settings，也不重启 CLI。
- Claude 完整 control 写入后的拒绝、等待超时或未知响应只使状态未知，健康
  transport 和有效调用 context 上的 `Submit` 仍写 user frame，下一条 prompt
  重写完整目标值。control 写入阻塞须通过取消关闭 transport；部分写、短写或
  其他 transport 写入失败终止交互，不追加 user frame，不报告成功输入。
  快速连续提交不同 trace 时，SDK 不等待 dequeue acknowledgment、
  不新增 pending 队列，也不因同一 Session 有未结束 prompt 而拒绝提交；测试
  固定本地 apply/user frame 顺序并明确允许前序排队 prompt 的 trace 竞态。
  有效 context carrier 不返回 `unsupported`，Session 宣告 `promptTrace`。
  显式 `Config.Env` 或 `ProcessEnv` 的 startup trace 只作为 baseline；设置
  成功不证明特定 CLI 版本已导出关联的 provider span。测试只证明 settings 与
  user frame 的本地顺序，不声称按 prompt/turn 隔离环境，也不证明或禁止后续
  新工具调用继承当前 trace env；该 provider 行为由 live 验证另行取证。
- ACP v2 `session/prompt._meta` 的预留字段不属于本包的 Claude 原生 wire
  合同；synthetic 测试不让 `_meta` 取代原生长连接控制协议。
- `SessionConfig` 的空值省略、非空字面值传递和 `ResumeOptions` 继承规则有
  公开合同测试；不实现可选 `ConfigController` 的自定义 Session 仍可满足
  基础接口。
- `ConfigController` 只有一个 setter，配置 ID 恰好是 `model` 和 `effort`；
  未知 ID、空值、非法编码、已关闭 Session 和不可动态配置的 provider 都在
  原生写入前返回确定错误。
- Codex 合成测试核对 `thread/start`、`thread/resume` 的精确 `model` 与
  `model_reasoning_effort`，且恢复不改变身份或回放保存历史。
- Codex 运行时测试核对 `thread/settings/update` 每次只携带一个目标字段；关闭
  experimental API 时不写入，空 ack 只产生 native acceptance。执行期间更新
  不得隐含等待 idle、中断、重建或重试。
- Claude 合成测试核对 `--model=`、`--effort=` 的精确命令行参数及空值省略，
  恢复还须核对 `--resume=`。
- Claude 运行时测试核对 `set_model` 与
  `apply_flag_settings.settings.effortLevel` 的精确请求，确认 effort 不映射为
  `set_max_thinking_tokens`；不相关且仍有效的 flag settings 不被静默清除，
  且更新不触发进程重启。
- `ConfigReceipt` 只包含精确 `ConfigChange` 和 acceptance，不包含当前配置
  快照；原生写入前失败、原生拒绝和结果未知分别保留 `not-sent`、`native_rejected`
  与 `outcome_unknown` 的可区分语义；重复值仍派发并保留实际 acceptance，不因本地
  相等判断跳过原生更新，不从当前执行结果反推配置生效。
- `EventSessionConfigOptionUpdate` 的 ACP-shaped 合同不变；provider 无法提供
  完整 option catalog 时不合成完整快照。
- Codex 与 Claude 的合成协议输入逐事件比较统一输出；比较类型、payload、身份、
  Meta、顺序和未知数据范围，忽略随机 EventID。
- 每个 Session 只允许一个消费者；重复取流失败；慢消费者不重排事件；关闭一个
  Session 不关闭其他 Session 或 Core。
- 真实原生交互句柄的测试覆盖跨 Session、旧运行、已回答、过期及伪造引用拒绝，
  并验证事件与历史无法重建句柄。Codex MCP 工具审批测试覆盖缺省 `ToolCallID` 时
  仍通过原引用和选项回答。Codex 与 Claude 测试分别覆盖独立表单与 URL 的回答结算。
  [Codex 测试](../codex/mcp_elicitation_test.go) · [Claude 测试](../claude/elicitation_test.go)
- MASS 的 wire JSON、历史、SSE、恢复、acceptance 和回答行为保持兼容。
- MASS 普通历史查询只调用 EventStore；原生 load 通过 Codex `NativeClient()`
  的只读查询或 Claude package-level 查询读取保存内容，由 MASS 转换并标记
  replay；`Core.Resume` 不自动回放历史，`Session.Events` 不承担历史补读。
- 统一 `agent` 层没有 `NativeHistory`、`HistoryReader`、`HistoryEvent` 或
  等价历史抽象，也没有 `LoadSession` 或 replay 方法。
- `agent.Event` 包装为 `SessionEvent` 时 EventID、Time、ItemID、payload 和
  Meta 不被改写。
- 除 Claude 原生 `AppendSystemPrompt`、trace context/settings 映射和 Codex
  原生 `ShellEnv`、prompt trace envelope 的增量字段外，原生 `codex`、
  `claude` 及其 `types` 的公开接口和默认测试不因统一层变化；Claude
  `AppendSystemPrompt` 由 `OptionsFromTypes`/`Types()` 往返，并由进程启动
  测试固定 argv。
- 统一层只存在 stdio 和 Streamable HTTP MCP；没有 SSE transport 或
  `MCPConfigMode`。Runtime 默认项与 Session 同名项由上层合成，Session 项整体
  覆盖，且 Core 不再二次合并。
- MCP synthetic 测试固定 Codex thread config 与 Claude argv 的精确映射；无法
  表达的字段在原生副作用前失败，secret sentinel 不出现在错误、事件或日志。
- Additional system prompt synthetic 测试固定空值省略、Unicode/换行原样传递、
  Codex `thread/start` 与 `thread/resume` JSON、Claude
  `--append-system-prompt=` argv、`Resume` 重新提供完整文本，以及非法
  UTF-8/NUL 在原生副作用前失败；prompt sentinel 不出现在错误、事件或日志。
- 权限预设验收覆盖新建和恢复的原生参数、恢复时拒绝沿用旧的完全访问配置，
  以及失败后释放本次取得的资源。
- 默认验证离线运行。分别记录公开接口与合成协议、固定录制仿真及真实 Agent 的验证结论。
