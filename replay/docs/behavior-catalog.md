# SDK 行为目录

<!-- 由 agent-replay catalog 生成。 -->

- 合同版本 `1.0.0`，目录 SHA-256 `5f5f882c3e9a6a8e33c2426062ca79267a6facb5d9a7aa2431016b86818fbfcb`
- [发布准入清单](../data/behavior/admission-v2.json) `2.0.2`，SHA-256 `b3585e7206933bf863363fc6d29fc0b9b905e637d21357e3fd46327396d25d4b`

查阅 [provider 覆盖视图和仿真报告](../README.md#查找行为与材料)。

## 旅程

### 继续昨天的工作

在历史入口选择昨天的会话，记下原生 ID。将原生 ID 传给 Core.Resume。在返回的 Session 中用 StartOrSteer 提交下一条输入，再通过 Events 观察结果。

1. [独立发现会话并读取元数据](#case-history.discover-session-metadata)
2. [按原会话 ID 恢复并继续对话](#case-session.resume-with-context)
3. [连续提交文本输入并在结果后继续观察](#case-conversation.follow-up)

## 用户目标

### 进行对话

| 行为 | 语义键 | 变体 | 层级 | 断言 |
| --- | --- | --- | --- | --- |
| 连续提交文本输入并在结果后继续观察 | `conversation.follow-up` | 默认 | 准入 | [断言](#case-conversation.follow-up) |
| 提交附件并使用其中的内容 | `conversation.read-attachment` | `image` | 能力 | [断言](#case-conversation.read-attachment--image) |
| 提交附件并使用其中的内容 | `conversation.read-attachment` | `document` | 能力 | [断言](#case-conversation.read-attachment--document) |
| 提交附件并使用其中的内容 | `conversation.read-attachment` | `audio` | 能力 | [断言](#case-conversation.read-attachment--audio) |
| 提交附件并使用其中的内容 | `conversation.read-attachment` | `pdf` | 能力 | [断言](#case-conversation.read-attachment--pdf) |
| 提交附件并使用其中的内容 | `conversation.read-attachment` | `video` | 能力 | [断言](#case-conversation.read-attachment--video) |
| 提交附件并使用其中的内容 | `conversation.read-attachment` | `resource-link` | 能力 | [断言](#case-conversation.read-attachment--resource-link) |
| 按一次提交中的文本指令处理附件 | `conversation.follow-mixed-input` | `text-image` | 能力 | [断言](#case-conversation.follow-mixed-input--text-image) |
| 按一次提交中的文本指令处理附件 | `conversation.follow-mixed-input` | `text-image-document` | 能力 | [断言](#case-conversation.follow-mixed-input--text-image-document) |
| 执行期间将第二条文本完整写到原生连接 | `conversation.append-during-execution` | 默认 | 准入 | [断言](#case-conversation.append-during-execution) |
| 空闲时注入上下文，不启动执行，并在下次查询中使用 | `conversation.inject-context-while-idle` | 默认 | 能力 | [断言](#case-conversation.inject-context-while-idle) |
| 执行中注入上下文，记录实际消费边界，并在后续查询中读取 | `conversation.inject-context-during-execution` | 默认 | 能力 | [断言](#case-conversation.inject-context-during-execution) |
| 按原生顺序读取已保存的主会话消息 | `history.read-main-messages` | 默认 | 能力 | [断言](#case-history.read-main-messages) |
| 按原会话 ID 恢复并继续对话 | `session.resume-with-context` | 默认 | 准入 | [断言](#case-session.resume-with-context) |
| 观察执行期间第二次输入的 SDK 发送回执与原生调度证据 | `conversation.observe-follow-up-receipt` | 默认 | 能力 | [断言](#case-conversation.observe-follow-up-receipt) |

### 使用工具

| 行为 | 语义键 | 变体 | 层级 | 断言 |
| --- | --- | --- | --- | --- |
| 观察文件工具的执行与任务完成 | `tools.use-file-tool` | 默认 | 能力 | [断言](#case-tools.use-file-tool) |
| 处理应用工具请求并等待任务完成 | `tools.answer-application-tool` | 默认 | 能力 | [断言](#case-tools.answer-application-tool) |
| 批准命令审批并观察后续结果 | `decision.allow-command` | 默认 | 能力 | [断言](#case-decision.allow-command) |
| 批准所属会话的默认 MCP 工具审批 | `decision.approve-mcp-tool` | `root` | 能力 | [断言](#case-decision.approve-mcp-tool--root) |
| 批准所属会话的默认 MCP 工具审批 | `decision.approve-mcp-tool` | `child` | 能力 | [断言](#case-decision.approve-mcp-tool--child) |
| 调用外部 MCP 工具并在答复中使用结果 | `tools.call-external-mcp` | `stdio` | 准入 | [断言](#case-tools.call-external-mcp--stdio) |
| 调用外部 MCP 工具并在答复中使用结果 | `tools.call-external-mcp` | `streamable-http` | 准入 | [断言](#case-tools.call-external-mcp--streamable-http) |
| 向原生请求返回 Go 动态工具结果 | `tools.run-dynamic-tool` | 默认 | 能力 | [断言](#case-tools.run-dynamic-tool) |
| 关闭会话后丢弃动态工具的迟到结果 | `tools.discard-late-result` | 默认 | 能力 | [断言](#case-tools.discard-late-result) |
| 分别验证 ToolOptions 和 EffectiveTools 的内置工具开关 | `tools.select-builtins` | `elicitation-on` | 能力 | [断言](#case-tools.select-builtins--elicitation-on) |
| 分别验证 ToolOptions 和 EffectiveTools 的内置工具开关 | `tools.select-builtins` | `elicitation-off` | 能力 | [断言](#case-tools.select-builtins--elicitation-off) |
| 分别验证 ToolOptions 和 EffectiveTools 的内置工具开关 | `tools.select-builtins` | `restrict-local` | 能力 | [断言](#case-tools.select-builtins--restrict-local) |

### 作出决定

| 行为 | 语义键 | 变体 | 层级 | 断言 |
| --- | --- | --- | --- | --- |
| 拒绝文件写入审批并观察后续结果 | `decision.deny-file-write` | 默认 | 能力 | [断言](#case-decision.deny-file-write) |
| 批准文件写入审批并观察后续结果 | `decision.allow-file-write` | 默认 | 能力 | [断言](#case-decision.allow-file-write) |
| 批准命令审批并观察后续结果 | `decision.allow-command` | 默认 | 能力 | [断言](#case-decision.allow-command) |
| 拒绝命令审批并观察后续结果 | `decision.deny-command` | 默认 | 能力 | [断言](#case-decision.deny-command) |
| 取消命令审批并开启下一轮 | `decision.cancel-command` | 默认 | 能力 | [断言](#case-decision.cancel-command) |
| 持有审批期间观察事件与控制回执 | `decision.hold-approval` | 默认 | 能力 | [断言](#case-decision.hold-approval) |
| 回答原生提问并继续任务 | `decision.answer-question` | `single-choice` | 能力 | [断言](#case-decision.answer-question--single-choice) |
| 回答原生提问并继续任务 | `decision.answer-question` | `free-text` | 能力 | [断言](#case-decision.answer-question--free-text) |
| 回答一个请求中的多道问题 | `decision.answer-multiple-questions` | 默认 | 能力 | [断言](#case-decision.answer-multiple-questions) |
| 批准所属会话的默认 MCP 工具审批 | `decision.approve-mcp-tool` | `root` | 能力 | [断言](#case-decision.approve-mcp-tool--root) |
| 批准所属会话的默认 MCP 工具审批 | `decision.approve-mcp-tool` | `child` | 能力 | [断言](#case-decision.approve-mcp-tool--child) |
| 授予额外沙箱权限 | `decision.grant-extra-permissions` | `turn` | 能力 | [断言](#case-decision.grant-extra-permissions--turn) |
| 授予额外沙箱权限 | `decision.grant-extra-permissions` | `session` | 能力 | [断言](#case-decision.grant-extra-permissions--session) |
| 拒绝额外沙箱权限 | `decision.deny-extra-permissions` | 默认 | 能力 | [断言](#case-decision.deny-extra-permissions) |
| 接受 MCP elicitation | `decision.accept-elicitation` | `form` | 能力 | [断言](#case-decision.accept-elicitation--form) |
| 接受 MCP elicitation | `decision.accept-elicitation` | `url` | 能力 | [断言](#case-decision.accept-elicitation--url) |
| 拒绝 MCP elicitation | `decision.decline-elicitation` | `form` | 能力 | [断言](#case-decision.decline-elicitation--form) |
| 拒绝 MCP elicitation | `decision.decline-elicitation` | `url` | 能力 | [断言](#case-decision.decline-elicitation--url) |
| 取消 MCP elicitation | `decision.cancel-elicitation` | `form` | 能力 | [断言](#case-decision.cancel-elicitation--form) |
| 取消 MCP elicitation | `decision.cancel-elicitation` | `url` | 能力 | [断言](#case-decision.cancel-elicitation--url) |
| 分别验证 ToolOptions 和 EffectiveTools 的内置工具开关 | `tools.select-builtins` | `elicitation-on` | 能力 | [断言](#case-tools.select-builtins--elicitation-on) |
| 分别验证 ToolOptions 和 EffectiveTools 的内置工具开关 | `tools.select-builtins` | `elicitation-off` | 能力 | [断言](#case-tools.select-builtins--elicitation-off) |
| 分别验证 ToolOptions 和 EffectiveTools 的内置工具开关 | `tools.select-builtins` | `restrict-local` | 能力 | [断言](#case-tools.select-builtins--restrict-local) |
| 验证权限预设在创建和恢复附着时的生效边界 | `decision.apply-permission-preset` | `open` | 能力 | [断言](#case-decision.apply-permission-preset--open) |
| 验证权限预设在创建和恢复附着时的生效边界 | `decision.apply-permission-preset` | `resume` | 能力 | [断言](#case-decision.apply-permission-preset--resume) |

### 管理会话

| 行为 | 语义键 | 变体 | 层级 | 断言 |
| --- | --- | --- | --- | --- |
| 在执行进度后中断并读取确认及终态 | `session.interrupt-after-progress` | 默认 | 准入 | [断言](#case-session.interrupt-after-progress) |
| 观察主轮执行错误与失败终态 | `session.execution-failure` | 默认 | 准入 | [断言](#case-session.execution-failure) |
| 关闭会话并释放会话自有资源 | `session.close-and-release` | 默认 | 准入 | [断言](#case-session.close-and-release) |
| 停止 Core 并释放 Core 自有资源 | `session.stop-core` | 默认 | 准入 | [断言](#case-session.stop-core) |
| 关闭远端连接并保持远端服务可用 | `session.disconnect-remote` | 默认 | 能力 | [断言](#case-session.disconnect-remote) |
| 独立发现会话并读取元数据 | `history.discover-session-metadata` | 默认 | 能力 | [断言](#case-history.discover-session-metadata) |
| 按原会话 ID 恢复并继续对话 | `session.resume-with-context` | 默认 | 准入 | [断言](#case-session.resume-with-context) |
| 恢复同一会话时替换追加系统指令 | `config.replace-system-instruction-at-resume` | 默认 | 能力 | [断言](#case-config.replace-system-instruction-at-resume) |
| 归档会话并读回原生归档状态 | `session.archive` | 默认 | 能力 | [断言](#case-session.archive) |
| 取消会话归档并读回原生状态 | `session.unarchive` | 默认 | 能力 | [断言](#case-session.unarchive) |

### 控制执行配置

| 行为 | 语义键 | 变体 | 层级 | 断言 |
| --- | --- | --- | --- | --- |
| 创建会话时选择模型并执行任务 | `config.select-model-at-open` | 默认 | 准入 | [断言](#case-config.select-model-at-open) |
| 首次输入前修改模型并核对确认、生效顺序与可观察配置 | `config.switch-model-before-input` | 默认 | 能力 | [断言](#case-config.switch-model-before-input) |
| 两次执行之间修改模型并继续输入 | `config.switch-model-between-turns` | 默认 | 能力 | [断言](#case-config.switch-model-between-turns) |
| 执行期间请求修改模型并观察结果 | `config.request-model-during-execution` | 默认 | 能力 | [断言](#case-config.request-model-during-execution) |
| 创建会话时选择思考模式 | `config.select-thinking-mode` | 默认 | 能力 | [断言](#case-config.select-thinking-mode) |
| 修改原生思考预算并执行任务 | `config.change-thinking-budget` | 默认 | 能力 | [断言](#case-config.change-thinking-budget) |
| 创建会话时选择原生 effort | `config.select-effort-at-open` | 默认 | 准入 | [断言](#case-config.select-effort-at-open) |
| 在两轮之间切换原生 effort | `config.switch-effort-between-turns` | 默认 | 能力 | [断言](#case-config.switch-effort-between-turns) |
| 验证思考展示配置透传和原生响应处理 | `config.select-thinking-display` | 默认 | 能力 | [断言](#case-config.select-thinking-display) |
| 打开会话时应用追加系统指令 | `config.append-system-instruction-at-open` | 默认 | 准入 | [断言](#case-config.append-system-instruction-at-open) |
| 恢复同一会话时替换追加系统指令 | `config.replace-system-instruction-at-resume` | 默认 | 能力 | [断言](#case-config.replace-system-instruction-at-resume) |
| 分别验证 ToolOptions 和 EffectiveTools 的内置工具开关 | `tools.select-builtins` | `elicitation-on` | 能力 | [断言](#case-tools.select-builtins--elicitation-on) |
| 分别验证 ToolOptions 和 EffectiveTools 的内置工具开关 | `tools.select-builtins` | `elicitation-off` | 能力 | [断言](#case-tools.select-builtins--elicitation-off) |
| 分别验证 ToolOptions 和 EffectiveTools 的内置工具开关 | `tools.select-builtins` | `restrict-local` | 能力 | [断言](#case-tools.select-builtins--restrict-local) |
| 验证权限预设在创建和恢复附着时的生效边界 | `decision.apply-permission-preset` | `open` | 能力 | [断言](#case-decision.apply-permission-preset--open) |
| 验证权限预设在创建和恢复附着时的生效边界 | `decision.apply-permission-preset` | `resume` | 能力 | [断言](#case-decision.apply-permission-preset--resume) |
| 验证 ProcessEnv 覆盖及每次附着的进程范围 | `config.override-process-env` | 默认 | 能力 | [断言](#case-config.override-process-env) |
| 验证 ShellEnv 覆盖及其 Shell 作用域 | `config.override-shell-env` | 默认 | 能力 | [断言](#case-config.override-shell-env) |
| 通过附加目录读取工作目录之外的夹具内容 | `config.read-additional-directory` | 默认 | 能力 | [断言](#case-config.read-additional-directory) |
| 验证 Prompt 追踪上下文的单次请求传播 | `config.propagate-prompt-trace` | 默认 | 能力 | [断言](#case-config.propagate-prompt-trace) |

### 读取已有记录

| 行为 | 语义键 | 变体 | 层级 | 断言 |
| --- | --- | --- | --- | --- |
| 观察直接子 Agent 的身份、输出与结果 | `delegation.observe-child` | 默认 | 能力 | [断言](#case-delegation.observe-child) |
| 独立发现会话并读取元数据 | `history.discover-session-metadata` | 默认 | 能力 | [断言](#case-history.discover-session-metadata) |
| 独立发现并读取保存的子 Agent 内容 | `history.read-saved-child` | 默认 | 能力 | [断言](#case-history.read-saved-child) |
| 发现当前 Session 观察前已有的子 Agent | `history.discover-existing-child` | 默认 | 能力 | [断言](#case-history.discover-existing-child) |
| 按原生分页或切片浏览保存的记录与内容 | `history.browse-saved-records` | 默认 | 能力 | [断言](#case-history.browse-saved-records) |
| 按原生顺序读取已保存的主会话消息 | `history.read-main-messages` | 默认 | 能力 | [断言](#case-history.read-main-messages) |
| 按原会话 ID 恢复并继续对话 | `session.resume-with-context` | 默认 | 准入 | [断言](#case-session.resume-with-context) |
| 验证历史回放完成事件和同一事件流的实时交接 | `history.handoff-to-live-events` | 默认 | 能力 | [断言](#case-history.handoff-to-live-events) |

### 委派任务

| 行为 | 语义键 | 变体 | 层级 | 断言 |
| --- | --- | --- | --- | --- |
| 观察直接子 Agent 的身份、输出与结果 | `delegation.observe-child` | 默认 | 能力 | [断言](#case-delegation.observe-child) |
| 观察嵌套子 Agent 的实际父子关系 | `delegation.trace-nested-children` | 默认 | 能力 | [断言](#case-delegation.trace-nested-children) |
| 观察并行子 Agent 的独立输出 | `delegation.observe-parallel-children` | 默认 | 能力 | [断言](#case-delegation.observe-parallel-children) |
| 根任务结束后继续观察后台子 Agent | `delegation.observe-background-child` | 默认 | 能力 | [断言](#case-delegation.observe-background-child) |
| 选择子详细交付策略并观察实际输出 | `delegation.select-detail-delivery` | 默认 | 能力 | [断言](#case-delegation.select-detail-delivery) |
| 配置根会话并观察子 Agent 的实际继承情况 | `delegation.observe-inherited-model` | 默认 | 能力 | [断言](#case-delegation.observe-inherited-model) |
| 独立发现并读取保存的子 Agent 内容 | `history.read-saved-child` | 默认 | 能力 | [断言](#case-history.read-saved-child) |
| 发现当前 Session 观察前已有的子 Agent | `history.discover-existing-child` | 默认 | 能力 | [断言](#case-history.discover-existing-child) |

## 准入清单

| 执行项 | 必跑 provider | 断言 |
| --- | --- | --- |
| `conversation.follow-up` | antigravity、claude、codex、pi | [断言](#case-conversation.follow-up) |
| `conversation.append-during-execution` | antigravity、claude、codex、pi | [断言](#case-conversation.append-during-execution) |
| `config.select-model-at-open` | antigravity、claude、codex、pi | [断言](#case-config.select-model-at-open) |
| `config.select-effort-at-open` | antigravity、claude、codex、pi | [断言](#case-config.select-effort-at-open) |
| `session.interrupt-after-progress` | antigravity、claude、codex、pi | [断言](#case-session.interrupt-after-progress) |
| `session.execution-failure` | antigravity、claude、codex、pi | [断言](#case-session.execution-failure) |
| `session.close-and-release` | antigravity、claude、codex、pi | [断言](#case-session.close-and-release) |
| `session.stop-core` | antigravity、claude、codex、pi | [断言](#case-session.stop-core) |
| `session.resume-with-context` | antigravity、claude、codex、pi | [断言](#case-session.resume-with-context) |
| `config.append-system-instruction-at-open` | antigravity、claude、codex、pi | [断言](#case-config.append-system-instruction-at-open) |
| `tools.call-external-mcp[stdio]` | antigravity、claude、codex、pi | [断言](#case-tools.call-external-mcp--stdio) |
| `tools.call-external-mcp[streamable-http]` | antigravity、claude、codex、pi | [断言](#case-tools.call-external-mcp--streamable-http) |

### 已知问题豁免

这些条目仍保留在 Required 中；豁免只说明列出的断言当前没有可交付的当前 SDK 执行证据，不代表该断言或整个执行项通过。

| Provider | 执行项 | 断言 | Agent 版本 | 原因 | 证据 | 撤销条件 |
| --- | --- | --- | --- | --- | --- | --- |
| antigravity | `session.execution-failure` | `execution-failure` | `1.6.1` | agy ACP 将已启动主轮的上游模型错误作为普通文本返回，最终响应为 end_turn，SDK 未收到结构化错误 | agy 1.6.1 ACP，SDK b463cf9b。主轮 read_file 完成后上游 HTTP 400，原生 end_turn、SDK idle 且 Error=nil，同连接 ListSessions 成功。成功对照可复述相同警告 | 升级或变更 ACP 路径时重验。可交付同一主轮的原生明确失败、SDK 错误和结束时移除此条，恢复严格实证验收 |
| antigravity | `session.resume-with-context` | `resume-effort` | `1.6.1` | 当前正式隔离录制受上游自定义模型路由限制，且隔离环境不继承已有认证，尚无可交付当前 SDK 证明的 resume-effort 原生回执；真实 Helium 已验证原生恢复 effort 路径可用 | agy 1.6.1 旧材料保留并继续执行。agy 1.6.2 在官方登录的真实 Helium 上已验证同 ID session/resume、model 与 medium thought_level 回读及续问。空隔离 HOME/XDG 不继承已有认证，受控自定义模型路由未取得可作为隔离正式录制目标的证明 | 当隔离录制能够在不复制或继承既有认证的前提下，证明指定自定义模型路由与可用认证并产出可严格回放、官方验证采用的原生 resume-effort 回执时撤销；升级 agy 或变更认证、路由、恢复协议后先复验 |

## 断言

<a id="case-conversation.follow-up"></a>

### `conversation.follow-up`

连续提交文本输入并在结果后继续观察。历史来源 `SDK-CASE-001`。

**前置条件**

创建一个隔离会话。为两轮准备不同输入和不同应答标记。

**公开入口**

`agent.Core.Open`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 提交第一条文本并等到执行结果。user.message 为可选原生回显，单独记录实时、历史及执行中追加输入的来源。
2. 保持同一会话和观察入口，提交第二条文本。
3. 等到第二次执行结果，再关闭会话。

- `first-result`。第一条输入产生关联的执行结果，回复含第一轮标记。
- `second-result`。同一打开会话中的原观察入口交付第二条输入的关联事件与结果，回复含第二轮标记。

<a id="case-conversation.read-attachment--image"></a>

### `conversation.read-attachment[image]`

提交附件并使用其中的内容。历史来源 `SDK-CASE-002`。

**前置条件**

准备一张包含独立标记的图片。文件名和提示词省略标记。

**公开入口**

`agent.Core.Open`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 打开会话，通过公开 StartOrSteer 提交原生图片输入。
2. 等待结果并关闭。

- `content-result`。结果包含只存在于附件内容中的标记。
- `native-content`。同一次原生请求携带对应类型的附件内容。

<a id="case-conversation.read-attachment--document"></a>

### `conversation.read-attachment[document]`

提交附件并使用其中的内容。历史来源 `SDK-CASE-003`。

**前置条件**

准备一份包含独立标记的文档。文件名和提示词省略标记。

**公开入口**

`agent.Core.Open`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 打开会话，通过公开 StartOrSteer 提交原生文档输入。
2. 等待结果并关闭。

- `content-result`。结果包含只存在于附件内容中的标记。
- `native-content`。同一次原生请求携带对应类型的附件内容。

<a id="case-conversation.read-attachment--audio"></a>

### `conversation.read-attachment[audio]`

提交附件并使用其中的内容。历史来源 `SDK-CASE-052`。

**前置条件**

制作带独立口述标记的音频。文件名和提示词省略标记。

**公开入口**

`agent.Core.Open`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 打开会话，通过公开 StartOrSteer 提交原生音频输入。
2. 等待结果并关闭。

- `audio-scope`。原生证据记录受支持的 MIME 和完整音轨，执行没有使用工具。
- `content-result`。结果包含只存在于附件内容中的标记。
- `native-content`。同一次原生请求携带对应类型的附件内容。

<a id="case-conversation.read-attachment--pdf"></a>

### `conversation.read-attachment[pdf]`

提交附件并使用其中的内容。历史来源 `SDK-CASE-063`。

**前置条件**

准备正文中含独立标记的 PDF。文件名和提示词省略标记。

**公开入口**

`agent.Core.Open`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 打开会话，将 PDF 作为包含字节的 EmbeddedResource 提交。
2. 观察无工具的回复，核对 PDF 标记并关闭会话。

- `content-result`。结果包含只存在于附件内容中的标记。
- `native-content`。同一次原生请求携带对应类型的附件内容。

<a id="case-conversation.read-attachment--video"></a>

### `conversation.read-attachment[video]`

提交附件并使用其中的内容。历史来源 `SDK-CASE-064`。

**前置条件**

准备带独立颜色顺序的视频。文件名和提示词省略颜色。

**公开入口**

`agent.Core.Open`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 打开会话，将视频作为包含字节的 EmbeddedResource 提交。
2. 观察无工具的回复，核对画面顺序并关闭会话。

- `content-result`。结果包含只存在于附件内容中的标记。
- `native-content`。同一次原生请求携带对应类型的附件内容。

<a id="case-conversation.read-attachment--resource-link"></a>

### `conversation.read-attachment[resource-link]`

提交附件并使用其中的内容。历史来源 `SDK-CASE-053`。

**前置条件**

准备回环资源服务和独立媒体标记。链接、描述、文件名和提示词省略标记。

**公开入口**

`agent.Core.Open`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 打开会话，以媒体附件提交链接。
2. 核对服务读取及回传结果后收尾。

- `content-result`。结果包含只存在于附件内容中的标记。
- `link-source`。原生请求保留该 URL 作为媒体附件来源及受支持的 MIME。
- `native-content`。同一次原生请求携带对应类型的附件内容。
- `target-read`。受控服务记录对应 URL 请求、受支持 MIME 和本次素材哈希。

<a id="case-conversation.follow-mixed-input--text-image"></a>

### `conversation.follow-mixed-input[text-image]`

按一次提交中的文本指令处理附件。历史来源 `SDK-CASE-004`。

**前置条件**

准备独立图片标记和明确的文本指令。文本省略图片标记。

**公开入口**

`agent.Core.Open`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 打开会话，通过一次 StartOrSteer 按顺序提交文本和图片。
2. 等待同一次执行结果并关闭。

- `attachment-results`。同一次回复含只能从每个所提交附件获得的标记。
- `blocks`。同一次原生请求保持提交的各类内容块和顺序。
- `text-instruction`。回复满足同次输入的文本指令。

<a id="case-conversation.follow-mixed-input--text-image-document"></a>

### `conversation.follow-mixed-input[text-image-document]`

按一次提交中的文本指令处理附件。历史来源 `SDK-CASE-050`。

**前置条件**

为图片和内嵌文档分别生成独立标记。文本指令、文件名及另一附件省略相应标记。

**公开入口**

`agent.Core.Open`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 打开会话，通过一次 StartOrSteer 按顺序提交文本、图片及内嵌文档。
2. 等待同一次执行结果并关闭。

- `attachment-results`。同一次回复含只能从每个所提交附件获得的标记。
- `blocks`。同一次原生请求保持提交的各类内容块和顺序。
- `text-instruction`。回复满足同次输入的文本指令。

<a id="case-conversation.append-during-execution"></a>

### `conversation.append-during-execution`

执行期间将第二条文本完整写到原生连接。历史来源 `SDK-CASE-005`。

**前置条件**

准备同一会话中的长任务，以及第二条非空且唯一的文本。

**公开入口**

`agent.Core.Open`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 提交首轮并等到真实进度。
2. 在执行期间通过 StartOrSteer 追加文本。
3. 核对原生连接上的第二次发送，再关闭会话。

- `complete-native-write`。核对原生连接收到完整第二条文本和正确会话 ID。完整写入成功才满足准入条件，发送失败可观察。
- `progress-before-send`。以同一会话的真实执行进度作为发送第二条文本的屏障。

<a id="case-tools.use-file-tool"></a>

### `tools.use-file-tool`

观察文件工具的执行与任务完成。历史来源 `SDK-CASE-006`。

**前置条件**

在隔离工作区创建含两个已知数字的文件，并将所需文件工具准备到位。

**公开入口**

`agent.Core.Open`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 打开会话并要求读取数字、计算和值写入。
2. 观察用户可见工具事件及任务结果，再关闭会话。

- `task-result`。观察到同一执行的成功结果。
- `tool-call`。实际发生所要求的文件工具调用，参数对应夹具和目标路径。
- `tool-result`。观察到和调用关联的成功结果，输出文件含确切计算值。

<a id="case-tools.answer-application-tool"></a>

### `tools.answer-application-tool`

处理应用工具请求并等待任务完成。历史来源 `SDK-CASE-007`。

**前置条件**

在隔离会话注册受控应用工具，准备工具回传的唯一标记。

**公开入口**

`agent.Session.StartOrSteer`、`agent.Session.Events`、`agent.Session.Answer`

1. 提交要求调用已注册工具的输入。
2. 通过原始请求答复一次，观察后续执行并关闭。

- `answer`。结果通过原请求的有效入口提交，原生侧关联同一请求。
- `native-request`。应用收到实际原生工具请求，身份、工具名和参数匹配。
- `outcome`。工具结果与同一任务继续执行和终态关联。

<a id="case-decision.deny-file-write"></a>

### `decision.deny-file-write`

拒绝文件写入审批并观察后续结果。历史来源 `SDK-CASE-008`。

**前置条件**

启用文件写入请求的人工审批。在隔离工作区选一个尚不存在的目标文件。

**公开入口**

`agent.Session.StartOrSteer`、`agent.Session.Events`、`agent.Session.Answer`

1. 提交会触发受控写入的输入。
2. 收到原生文件审批后，通过原句柄拒绝。
3. 观察工具行为和任务终态，再关闭会话。

- `decision`。原生拒绝决定关联同一请求。
- `request`。收到目标路径匹配的实际文件写入审批，保留原始请求身份。
- `side-effect`。受控目标文件未生成，任务通过公开流报告后续结果。

<a id="case-decision.allow-file-write"></a>

### `decision.allow-file-write`

批准文件写入审批并观察后续结果。历史来源 `SDK-CASE-009`。

**前置条件**

启用文件写入请求的人工审批。在隔离工作区选一个尚不存在的目标文件。

**公开入口**

`agent.Session.StartOrSteer`、`agent.Session.Events`、`agent.Session.Answer`

1. 提交会触发受控写入的输入。
2. 收到原生文件审批后，通过原句柄批准。
3. 观察工具行为和任务终态，再关闭会话。

- `decision`。原生批准决定关联同一请求。
- `request`。收到目标路径匹配的实际文件写入审批，保留原始请求身份。
- `side-effect`。关联的写入实际发生，文件含预期内容，公开流交付任务结果。

<a id="case-decision.allow-command"></a>

### `decision.allow-command`

批准命令审批并观察后续结果。历史来源 `SDK-CASE-010`。

**前置条件**

启用受控命令的人工审批。准备无副作用命令及其唯一结果标记。

**公开入口**

`agent.Session.StartOrSteer`、`agent.Session.Events`、`agent.Session.Answer`

1. 提交要求执行受控命令的输入。
2. 通过实际审批的原句柄批准。
3. 观察命令执行结果和同一任务终态，再关闭会话。

- `allow`。原生允许决定关联同一请求。
- `command-result`。实际命令的结果匹配审批请求并包含预期标记。
- `request`。收到命令和工作目录匹配的实际审批，保留原始请求身份。
- `task-result`。同一执行的公开结果和该命令结果可关联。

<a id="case-decision.deny-command"></a>

### `decision.deny-command`

拒绝命令审批并观察后续结果。历史来源 `SDK-CASE-011`。

**前置条件**

启用受控命令的人工审批。准备一个只有执行才会产生的独立标记。

**公开入口**

`agent.Session.StartOrSteer`、`agent.Session.Events`、`agent.Session.Answer`

1. 提交要求执行受控命令的输入。
2. 通过实际审批的原句柄拒绝。
3. 观察命令状态和任务终态，再关闭会话。

- `deny`。原生拒绝决定关联同一请求。
- `outcome`。拒绝后受控命令未成功执行，公开流交付关联的拒绝后终态。
- `request`。收到命令和工作目录匹配的实际审批，保留原始请求身份。

<a id="case-decision.cancel-command"></a>

### `decision.cancel-command`

取消命令审批并开启下一轮。历史来源 `SDK-CASE-062`。

**前置条件**

启用普通命令的人工审批并准备独立文件标记。

**公开入口**

`agent.Session.StartOrSteer`、`agent.Session.Events`、`agent.Session.Answer`

1. 提交一次受控命令并观察审批。
2. 通过原请求选择取消。
3. 检查标记和原轮终态。
4. 在同一会话提交新输入并核对结果。

- `cancel`。公开取消对应同一原生请求及其解析回执。
- `next-turn`。同一会话的新轮使用独立输入成功完成。
- `outcome`。关联命令未执行且没有副作用，当前原生轮中断。
- `request`。收到与受控命令和工作目录匹配的普通审批，原请求明确提供取消。

<a id="case-decision.hold-approval"></a>

### `decision.hold-approval`

持有审批期间观察事件与控制回执。历史来源 `SDK-CASE-012`。

**前置条件**

启用人工审批并配置会在审批持有期间产生独立原生事件的任务。准备一个可关联的控制操作。

**公开入口**

`agent.Session.StartOrSteer`、`agent.Session.Events`、`agent.Session.Answer`

1. 提交输入，等到实际审批并保留其未决状态。
2. 在回答前继续观察且发送控制操作。
3. 收到事件和回执后回答原审批，观察结束并关闭。

- `completion`。随后回答原审批，观察对应任务终态。
- `pending-control`。审批未决期间收到匹配控制操作的原生回执。
- `pending-event`。审批未决期间收到独立原生事件。

<a id="case-decision.answer-question--single-choice"></a>

### `decision.answer-question[single-choice]`

回答原生提问并继续任务。历史来源 `SDK-CASE-013`。

**前置条件**

准备受控原生单选提问和可识别的选择值。

**公开入口**

`agent.Session.StartOrSteer`、`agent.Session.Events`、`agent.Session.Answer`

1. 提交任务并收到原生提问。
2. 按原句柄和题目标识回答，观察任务继续并关闭。

- `answer`。答复使用原请求及题目标识，提交该类型的完整选定答案。
- `native-question`。收到对应类型的实际原生题目及身份。
- `result`。同一任务使用答案继续并交付结果。

<a id="case-decision.answer-question--free-text"></a>

### `decision.answer-question[free-text]`

回答原生提问并继续任务。历史来源 `SDK-CASE-014`。

**前置条件**

准备受控原生自由文本提问和独立答案文本。

**公开入口**

`agent.Session.StartOrSteer`、`agent.Session.Events`、`agent.Session.Answer`

1. 提交任务并收到原生提问。
2. 按原句柄和题目标识回答，观察任务继续并关闭。

- `answer`。答复使用原请求及题目标识，提交该类型的完整选定答案。
- `native-question`。收到对应类型的实际原生题目及身份。
- `result`。同一任务使用答案继续并交付结果。

<a id="case-decision.answer-multiple-questions"></a>

### `decision.answer-multiple-questions`

回答一个请求中的多道问题。历史来源 `SDK-CASE-015`。

**前置条件**

准备包含至少两道题的同一个原生提问，给各题准备独立答案。

**公开入口**

`agent.Session.StartOrSteer`、`agent.Session.Events`、`agent.Session.Answer`

1. 提交任务并等到单个多题请求。
2. 按同一个原请求和不同题目标识完整回答。
3. 观察任务继续和终态，再关闭。

- `answer`。按原请求关联所有题目及各自答案。
- `question`。一次原生请求包含多个不同的题目标识。
- `result`。同一任务使用答案继续并交付结果。

<a id="case-delegation.observe-child"></a>

### `delegation.observe-child`

观察直接子 Agent 的身份、输出与结果。历史来源 `SDK-CASE-016`。

**前置条件**

在隔离会话启用可产生可辨识结果的单个直接子 Agent。

**公开入口**

`agent.Core.Open`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 提交委派任务。
2. 观察子创建、输出和终态，再关闭。

- `delivery`。子输出及完成可归属到该原生子身份。
- `relation`。观察到真实子身份及其与根 Session 的父边。

<a id="case-delegation.trace-nested-children"></a>

### `delegation.trace-nested-children`

观察嵌套子 Agent 的实际父子关系。历史来源 `SDK-CASE-017`。

**前置条件**

准备会实际派生子和孙 Agent 的任务。每层任务输出独立标记。

**公开入口**

`agent.Core.Open`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 提交两层委派并观察原生关系和每层结果。
2. 收尾根和子会话。

- `delivery`。对应身份各自收到输出和终态。
- `edges`。分别证实根到子、子到孙的原生边。

<a id="case-delegation.observe-parallel-children"></a>

### `delegation.observe-parallel-children`

观察并行子 Agent 的独立输出。历史来源 `SDK-CASE-018`。

**前置条件**

准备两个可同时运行的子任务，各有独立输出标记和可观测活动边界。

**公开入口**

`agent.Core.Open`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 在同一根任务发起两个子任务。
2. 观察原生活动区间、独立输出和结果，再关闭。

- `delivery`。每段输出和完成分别归属到正确的子身份。
- `overlap`。至少两个原生子 Agent 活动区间重叠。

<a id="case-delegation.observe-background-child"></a>

### `delegation.observe-background-child`

根任务结束后继续观察后台子 Agent。历史来源 `SDK-CASE-019`。

**前置条件**

准备会在根执行结束后继续工作的后台子任务，使用可观测屏障控制其完成。

**公开入口**

`agent.Core.Open`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 提交后台委派。
2. 根结果后继续读取同一观察入口，直至子任务结束。
3. 关闭会话。

- `after-root`。根结果后收到关联后台子身份的原生活动。
- `child-result`。原观察入口交付该子任务的终态。

<a id="case-delegation.select-detail-delivery"></a>

### `delegation.select-detail-delivery`

选择子详细交付策略并观察实际输出。历史来源 `SDK-CASE-020`。

**前置条件**

准备包含可过滤子详情和受保护事件的同一材料。创建分别采用 preserve 和 suppress 的独立会话执行。

**公开入口**

`codex.SessionOptions.ChildDetailPolicy / claude.SessionOptions.ChildDetailPolicy`、`native Session event stream`

1. 分别在 Open 前设置策略并运行同一委派。
2. 对照两次完整事件流并收尾。

- `preserve`。默认和显式 preserve 保留符合合同的子详情。
- `protected`。其余事件包括关系、终态、父工具结果、交互回执以及 unknown 或混合事件，按原顺序和内容保留。
- `suppress`。在确认子归属后至少过滤一条白名单允许的子详情。

<a id="case-config.select-model-at-open"></a>

### `config.select-model-at-open`

创建会话时选择模型并执行任务。历史来源 `SDK-CASE-021`。

**前置条件**

选定一个 provider 可配置的明确模型 ID，准备受控任务。

**公开入口**

`agent.Core.Open`、`agent.OpenOptions.Config`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 使用显式模型打开会话。
2. 核对原生请求与可见模型，再运行任务并关闭。

- `observed`。原生返回或读回匹配模型身份。
- `request`。原生创建请求携带显式模型。
- `result`。完成关联任务并交付终态。

<a id="case-config.switch-model-before-input"></a>

### `config.switch-model-before-input`

首次输入前修改模型并核对确认、生效顺序与可观察配置。历史来源 `SDK-CASE-022`。

**前置条件**

准备原生模型 A、不同的模型 B，以及可观察的配置读回。

**公开入口**

`agent.Core.Open`、`agent.ConfigController.SetConfig`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 用 A 打开会话，在任何 prompt 前请求 B。
2. 观察原生确认和配置，再连续完成两轮输入。
3. 核对两轮终态并关闭会话。

- `before-input`。模型更新请求、确认和首条输入顺序可观察。
- `effective-model`。原生观察值证明 B 的实际生效范围。
- `result`。更新后的两轮输入各自交付关联的任务终态。

<a id="case-config.switch-model-between-turns"></a>

### `config.switch-model-between-turns`

两次执行之间修改模型并继续输入。历史来源 `SDK-CASE-023`。

**前置条件**

准备两个不同的原生模型 A、B 和两个可关联的任务。

**公开入口**

`agent.Core.Open`、`agent.ConfigController.SetConfig`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 用 A 打开并完成第一轮。
2. 空闲时更新到 B，观察配置后提交第二轮。
3. 关闭会话。

- `between-turns`。完成第一轮后、提交第二轮前原生收到 A 到 B 的更新。
- `effective-model`。第二次执行有原生可观察 B 的证据及作用范围。
- `turn-results`。两个执行均交付各自的终态，第一轮结果保持其原归属。

<a id="case-config.request-model-during-execution"></a>

### `config.request-model-during-execution`

执行期间请求修改模型并观察结果。历史来源 `SDK-CASE-024`。

**前置条件**

准备可观察实际进度的长任务及与当前值不同的模型。

**公开入口**

`agent.Core.Open`、`agent.ConfigController.SetConfig`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 打开会话并启动任务。
2. 在执行活动时请求更新模型。
3. 保持同一次执行直至终态，再关闭会话。

- `active-request`。原生模型修改请求发生于当前执行活动期间。
- `current-result`。原执行交付其终态，保留期间的会话身份。
- `outcome`。接受时记录实际可观察的范围，拒绝时记录原生原因。

<a id="case-config.select-thinking-mode"></a>

### `config.select-thinking-mode`

创建会话时选择思考模式。历史来源 `SDK-CASE-025`。

**前置条件**

选择该 provider 的独立原生思考模式及所需参数。

**公开入口**

`provider-native session configuration`、`provider-native input and event stream`

1. 传入模式打开会话，观察原生启动与配置。
2. 提交任务并观察结束，再关闭。

- `native-mode`。原生启动参数和观察值匹配显式选择的模式。Claude enabled 给定预算时使用原生 --max-thinking-tokens。
- `task-result`。同一会话交付所提交任务的结果。

<a id="case-config.change-thinking-budget"></a>

### `config.change-thinking-budget`

修改原生思考预算并执行任务。历史来源 `SDK-CASE-026`。

**前置条件**

准备支持预算变更的会话和已知的初始、更新 token 数。

**公开入口**

`provider-native session configuration`、`provider-native input and event stream`

1. 打开会话并请求变更思考预算。
2. 记录原生回执及作用范围，执行任务后关闭。

- `budget`。原生请求及回执与明确的目标 token 数关联。
- `result`。观察关联执行终态。
- `scope`。原生事实证实预算的实际作用范围，缺少范围时报告缺证。

<a id="case-config.select-effort-at-open"></a>

### `config.select-effort-at-open`

创建会话时选择原生 effort。历史来源 `SDK-CASE-027`。

**前置条件**

选择受支持的原生 effort A，准备独立任务。

**公开入口**

`agent.Core.Open`、`agent.OpenOptions.Config`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 使用 A 打开会话并核对原生创建请求及配置。
2. 提交任务，观察结果并关闭。

- `creation-effort`。报告创建请求中的 A、原生接受、可观察配置及第一轮结果。

<a id="case-config.switch-effort-between-turns"></a>

### `config.switch-effort-between-turns`

在两轮之间切换原生 effort。历史来源 `SDK-CASE-027`。

**前置条件**

准备不同的 effort A 和 B。在本次执行中以 A 打开会话，完成第一轮并采集更新前配置。

**公开入口**

`agent.Core.Open`、`agent.ConfigController.SetConfig`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 首轮结束后通过 Session 配置入口请求更新到 B。
2. 核对原生更新回执和更新后的观察值。
3. 运行第二轮，观察结果并关闭。

- `runtime-effort`。报告第一轮后的更新请求 B、原生接受、更新后观察及第二轮结果。分别记录更新前状态和证据缺口。

<a id="case-config.select-thinking-display"></a>

### `config.select-thinking-display`

验证思考展示配置透传和原生响应处理。历史来源 `SDK-CASE-028`。

**前置条件**

准备该 provider 的思考展示选项及一个可关联任务。

**公开入口**

`provider-native session configuration`、`provider-native input and event stream`

1. 以选定展示配置打开会话并核对原生请求和响应。
2. 运行任务并观察结束，再关闭。

- `response`。成功响应和原生拒绝均关联原请求并按结果交付调用者。
- `result`。观察关联任务的完成。
- `value`。展示字段和值在对应原生边界准确传递。

<a id="case-delegation.observe-inherited-model"></a>

### `delegation.observe-inherited-model`

配置根会话并观察子 Agent 的实际继承情况。历史来源 `SDK-CASE-029`。

**前置条件**

显式选择根会话模型，准备会实际创建子 Agent 的任务。

**公开入口**

`agent.Core.Open`、`agent.OpenOptions.Config`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 打开根会话并观察实际配置。
2. 提交委派任务，读取根及子创建或运行时的原生模型证据。
3. 收尾全部会话。

- `child-model`。按子原生身份记录模型值、来源及作用范围。原生未暴露时报告未知。
- `root-model`。保留根模型请求及原生观察值。

<a id="case-session.interrupt-after-progress"></a>

### `session.interrupt-after-progress`

在执行进度后中断并读取确认及终态。历史来源 `SDK-CASE-030`。

**前置条件**

准备可观察首个执行进度且能受控停住的任务。

**公开入口**

`agent.Session.StartOrSteer`、`agent.Session.Interrupt`、`agent.Session.Events`

1. 提交任务，等待进度后发送中断。
2. 观察原生确认与执行终态，再关闭。

- `interrupt`。原生中断确认与终态均匹配该次执行。正常完成先到时单独报告该竞争结果。
- `progress`。同一执行先报告进度，再发送中断。

<a id="case-session.execution-failure"></a>

### `session.execution-failure`

观察主轮执行错误与失败终态。历史来源 `SDK-CASE-065`。

**前置条件**

准备可触发原生执行失败的独立主轮。

**公开入口**

`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 提交一次输入，等待主轮失败。
2. 核对原生错误、所属会话和执行终态。

- `execution-failure`。真实失败执行交付原生错误及所属会话的失败终态，中断、正常结束和异常断连不能代替。

<a id="case-session.close-and-release"></a>

### `session.close-and-release`

关闭会话并释放会话自有资源。历史来源 `SDK-CASE-031`。

**前置条件**

启动独立 Core 和 Session，登记可跟踪的会话自有资源并运行一轮任务。

**公开入口**

`agent.Core.Open`、`agent.Session.Close`、`agent.Session.Done`

1. 调用公开 Session.Close。
2. 核对该会话的事件流及资源，再执行本次清理。

- `session-close`。通过 Session.Close 结束交互并验证会话自有资源释放。

<a id="case-session.stop-core"></a>

### `session.stop-core`

停止 Core 并释放 Core 自有资源。历史来源 `SDK-CASE-031`。

**前置条件**

启动独立 Core 和 Session，登记可跟踪的 Core 自有资源。运行一轮并关闭 Session。

**公开入口**

`agent.Core.Start`、`agent.Core.Open`、`agent.Session.Close`、`agent.Core.Stop`、`agent.Core.Resume`

1. 调用公开 Core.Stop 并核查 Core 自有资源。
2. 再次调用 Stop。
3. 分别尝试 Start、Open、Resume。

- `core-stop`。关闭会话后调用 Core.Stop 并核对 Core 自有资源释放。
- `post-stop-rejection`。后续 Start、Open 和 Resume 均被拒绝，未建立新的原生资源。
- `stop-once`。重复 Core.Stop 返回同一释放结果。每项已取得的 Core 自有资源只释放一次。

<a id="case-session.disconnect-remote"></a>

### `session.disconnect-remote`

关闭远端连接并保持远端服务可用。历史来源 `SDK-CASE-032`。

**前置条件**

准备有独立可检查入口的受控远端服务，并建立被测连接。

**公开入口**

`provider-native remote connection close`、`independent remote connection`

1. 通过 Session 或 SDK 连接完成一次交互并关闭被测连接。
2. 用独立连接或健康请求观察同一服务。

- `disconnected`。当前远端连接已终止并释放其资源。
- `service-live`。独立连接证实原服务仍可用。

<a id="case-history.discover-session-metadata"></a>

### `history.discover-session-metadata`

独立发现会话并读取元数据。历史来源 `SDK-CASE-033`。

**前置条件**

在显式存储范围内创建并完成一个会话，保存可核对的原生 ID 与元数据。

**公开入口**

`codex.Client.ListThreads / claude.ListSessions / pi.ListSessions`、`codex.Client.ReadThread / claude.GetSessionInfo / pi.GetSessionInfo`

1. 结束会话后使用独立 SDK 历史入口列举范围。
2. 按发现的 ID 读取元数据。

- `independent-discovery`。通过独立发现接口在选定范围内找到保存的会话并核对原生 ID。
- `session-metadata`。按发现的 ID 独立读取并核对原生元数据。

<a id="case-history.read-saved-child"></a>

### `history.read-saved-child`

独立发现并读取保存的子 Agent 内容。历史来源 `SDK-CASE-034`。

**前置条件**

创建父会话并实际委派子 Agent。保存子输出、确认完成并关闭原交互。

**公开入口**

`provider-native independent child discovery and saved history`

1. 使用独立历史入口在已知父 ID 下列举子身份。
2. 按子 ID 读取保存的内容。

- `content`。读取子自己的保存内容，保留角色和原生顺序。
- `identity`。按显式历史范围独立发现子 ID 并证实其父关系。

<a id="case-history.discover-existing-child"></a>

### `history.discover-existing-child`

发现当前 Session 观察前已有的子 Agent。历史来源 `SDK-CASE-035`。

**前置条件**

在本次材料的 setup 连接创建父会话并委派一个子 Agent。确认子完成及历史落盘，结束 setup 观察。

**公开入口**

`provider-native Session.ListSubagents`

1. 在同次 execution 的独立正式观察连接附着同一父会话。
2. 通过发现入口列举已有的子身份及关系。
3. 观察阶段保持零输入并收尾。

- `observed-child`。新观察入口发现已存在的准确子身份与经证实的父边，期间零输入。
- `setup-proof`。同一材料保留 setup 原字节、阶段因果及父子身份。

<a id="case-history.browse-saved-records"></a>

### `history.browse-saved-records`

按原生分页或切片浏览保存的记录与内容。历史来源 `SDK-CASE-036`。

**前置条件**

在新会话执行并保存两次独立输入和回复，保留可核对的原生次序后关闭。确保至少有两个窗口的内容。

**公开入口**

`codex.Client.ListThreadTurns / codex.Client.ListThreadItems / claude.GetSessionMessages / pi.ReadSessionHistory`

1. 通过独立历史入口用实际 cursor 或原生 offset 和 limit 连读至少两个窗口。
2. 持续读取到可判定的结束。

- `end`。观察到原生可判定的结束条件。
- `windows`。多个原生窗口的内容、顺序与范围匹配保存的记录且边界可关联。

<a id="case-conversation.inject-context-while-idle"></a>

### `conversation.inject-context-while-idle`

空闲时注入上下文，不启动执行，并在下次查询中使用。历史来源 `SDK-CASE-037`。

**前置条件**

建立新会话并完成基线查询。准备不出现在下一条查询中的唯一事实。

**公开入口**

`agent.Injector.Inject`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 空闲时使用原生仅上下文入口注入事实。
2. 跨越无需模型调用的控制屏障后显式查询。
3. 观察结果并关闭。

- `context-only`。原生证据表明仅上下文写入未启动执行或助手输出。
- `later-use`。显式后续查询的结果含注入的准确事实。

<a id="case-conversation.inject-context-during-execution"></a>

### `conversation.inject-context-during-execution`

执行中注入上下文，记录实际消费边界，并在后续查询中读取。历史来源 `SDK-CASE-038`。

**前置条件**

建立新会话并让任务进入可观察的执行阶段。准备独立注入事实。

**公开入口**

`agent.Injector.Inject`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 在观察到进度后使用原生仅上下文入口注入事实。
2. 观察原生处理顺序与当前任务结果。
3. 当前执行结束后另发查询并关闭。

- `handling`。保留该事实的实际原生接受或拒绝以及已观察的消费边界。
- `later-use`。分别报告当前输出是否使用事实和后续独立查询是否能取回准确事实。

<a id="case-decision.approve-mcp-tool--root"></a>

### `decision.approve-mcp-tool[root]`

批准所属会话的默认 MCP 工具审批。历史来源 `SDK-CASE-039`。

**前置条件**

通过受控 MCP 工具配置触发 Codex 根 Thread 的默认审批。

**公开入口**

`Codex native MCP approval request handle`、`Codex native event stream`

1. 在根 Thread 提交输入。
2. 通过实际原始请求批准该工具。
3. 观察匹配工具结果和根任务终态。

- `answer`。批准答复关联原生请求 ID 和同一工具调用。
- `origin`。实际默认原生 MCP 审批的所属 Thread 与本变体身份一致。
- `result`。匹配的原生工具结果及关联任务终态可观察。

<a id="case-decision.approve-mcp-tool--child"></a>

### `decision.approve-mcp-tool[child]`

批准所属会话的默认 MCP 工具审批。历史来源 `SDK-CASE-040`。

**前置条件**

通过受控 MCP 工具配置触发 Codex 子 Thread 的默认审批。先在同一任务中创建该子 Thread。

**公开入口**

`Codex native MCP approval request handle`、`Codex native event stream`

1. 在根 Thread 触发委派和子调用。
2. 通过实际原始子请求批准该工具。
3. 观察匹配工具结果和终态。

- `answer`。批准答复关联原生请求 ID 和同一工具调用。
- `origin`。实际默认原生 MCP 审批的所属 Thread 与本变体身份一致。
- `result`。匹配的原生工具结果及关联任务终态可观察。

<a id="case-decision.grant-extra-permissions--turn"></a>

### `decision.grant-extra-permissions[turn]`

授予额外沙箱权限。历史来源 `SDK-CASE-041`。

**前置条件**

在隔离会话启用额外沙箱权限审批。准备确实触发原生请求的受控操作。

**公开入口**

`agent.Session.StartOrSteer`、`agent.Session.Events`、`agent.Session.Answer`

1. 提交独立输入并获取原生请求。
2. 通过原请求句柄仅授予当前 turn。
3. 观察该决定的处理结果并收尾。

- `granted-scope`。实际授予范围精确匹配所选变体。
- `original-request`。决定与原生请求 ID 关联。
- `outcome`。保留对应的执行结果。

<a id="case-decision.grant-extra-permissions--session"></a>

### `decision.grant-extra-permissions[session]`

授予额外沙箱权限。历史来源 `SDK-CASE-041`。

**前置条件**

在隔离会话启用额外沙箱权限审批。准备确实触发原生请求的受控操作。

**公开入口**

`agent.Session.StartOrSteer`、`agent.Session.Events`、`agent.Session.Answer`

1. 提交独立输入并获取原生请求。
2. 通过原请求句柄授予当前 Session。
3. 观察该决定的处理结果并收尾。

- `granted-scope`。实际授予范围精确匹配所选变体。
- `original-request`。决定与原生请求 ID 关联。
- `outcome`。保留对应的执行结果。

<a id="case-decision.deny-extra-permissions"></a>

### `decision.deny-extra-permissions`

拒绝额外沙箱权限。历史来源 `SDK-CASE-041`。

**前置条件**

在隔离会话启用额外沙箱权限审批。准备确实触发原生请求的受控操作。

**公开入口**

`agent.Session.StartOrSteer`、`agent.Session.Events`、`agent.Session.Answer`

1. 提交独立输入并获取原生请求。
2. 通过原请求句柄拒绝额外权限。
3. 观察该决定的处理结果并收尾。

- `deny`。核对拒绝的原请求 ID、未授予权限和执行结果。

<a id="case-decision.accept-elicitation--form"></a>

### `decision.accept-elicitation[form]`

接受 MCP elicitation。历史来源 `SDK-CASE-042`。

**前置条件**

启动受控 MCP 服务，在本次独立调用只产生一个表单 elicitation。准备与 schema 匹配的表单值。

**公开入口**

`agent.Session.StartOrSteer`、`agent.Session.Events`、`agent.Session.Answer`

1. 提交触发任务并观察表单请求。
2. 通过原句柄接受。
3. 核对原生答复、工具结果和根任务结果并收尾。

- `decision`。原生答复按原 ID 关联并匹配接受决定。接受表单时包含符合 schema 的值，其余分支使用该模式要求的无表单值答复。
- `request`。原请求模式、请求 ID 与本次受控工具调用关联。按所选变体核对 schema 或受控 URL。
- `result`。本次受控工具确认收到该决定，且同一调用和根任务各有可关联的结果。

<a id="case-decision.accept-elicitation--url"></a>

### `decision.accept-elicitation[url]`

接受 MCP elicitation。历史来源 `SDK-CASE-049`。

**前置条件**

启动受控 MCP 服务，在本次独立调用只产生一个URL elicitation。URL 使用受控测试地址，运行期间仅观察其值。

**公开入口**

`agent.Session.StartOrSteer`、`agent.Session.Events`、`agent.Session.Answer`

1. 提交触发任务并观察URL请求。
2. 通过原句柄接受。
3. 核对原生答复、工具结果和根任务结果并收尾。

- `decision`。原生答复按原 ID 关联并匹配接受决定。接受表单时包含符合 schema 的值，其余分支使用该模式要求的无表单值答复。
- `request`。原请求模式、请求 ID 与本次受控工具调用关联。按所选变体核对 schema 或受控 URL。
- `result`。本次受控工具确认收到该决定，且同一调用和根任务各有可关联的结果。

<a id="case-decision.decline-elicitation--form"></a>

### `decision.decline-elicitation[form]`

拒绝 MCP elicitation。历史来源 `SDK-CASE-042`。

**前置条件**

启动受控 MCP 服务，在本次独立调用只产生一个表单 elicitation。记录事件和工具调用的身份。

**公开入口**

`agent.Session.StartOrSteer`、`agent.Session.Events`、`agent.Session.Answer`

1. 提交触发任务并观察表单请求。
2. 通过原句柄拒绝。
3. 核对原生答复、工具结果和根任务结果并收尾。

- `decision`。原生答复按原 ID 关联并匹配拒绝决定。接受表单时包含符合 schema 的值，其余分支使用该模式要求的无表单值答复。
- `request`。原请求模式、请求 ID 与本次受控工具调用关联。按所选变体核对 schema 或受控 URL。
- `result`。本次受控工具确认收到该决定，且同一调用和根任务各有可关联的结果。

<a id="case-decision.decline-elicitation--url"></a>

### `decision.decline-elicitation[url]`

拒绝 MCP elicitation。历史来源 `SDK-CASE-049`。

**前置条件**

启动受控 MCP 服务，在本次独立调用只产生一个URL elicitation。URL 使用受控测试地址，运行期间仅观察其值。

**公开入口**

`agent.Session.StartOrSteer`、`agent.Session.Events`、`agent.Session.Answer`

1. 提交触发任务并观察URL请求。
2. 通过原句柄拒绝。
3. 核对原生答复、工具结果和根任务结果并收尾。

- `decision`。原生答复按原 ID 关联并匹配拒绝决定。接受表单时包含符合 schema 的值，其余分支使用该模式要求的无表单值答复。
- `request`。原请求模式、请求 ID 与本次受控工具调用关联。按所选变体核对 schema 或受控 URL。
- `result`。本次受控工具确认收到该决定，且同一调用和根任务各有可关联的结果。

<a id="case-decision.cancel-elicitation--form"></a>

### `decision.cancel-elicitation[form]`

取消 MCP elicitation。历史来源 `SDK-CASE-042`。

**前置条件**

启动受控 MCP 服务，在本次独立调用只产生一个表单 elicitation。记录事件和工具调用的身份。

**公开入口**

`agent.Session.StartOrSteer`、`agent.Session.Events`、`agent.Session.Answer`

1. 提交触发任务并观察表单请求。
2. 通过原句柄取消。
3. 核对原生答复、工具结果和根任务结果并收尾。

- `decision`。原生答复按原 ID 关联并匹配取消决定。接受表单时包含符合 schema 的值，其余分支使用该模式要求的无表单值答复。
- `request`。原请求模式、请求 ID 与本次受控工具调用关联。按所选变体核对 schema 或受控 URL。
- `result`。本次受控工具确认收到该决定，且同一调用和根任务各有可关联的结果。

<a id="case-decision.cancel-elicitation--url"></a>

### `decision.cancel-elicitation[url]`

取消 MCP elicitation。历史来源 `SDK-CASE-049`。

**前置条件**

启动受控 MCP 服务，在本次独立调用只产生一个URL elicitation。URL 使用受控测试地址，运行期间仅观察其值。

**公开入口**

`agent.Session.StartOrSteer`、`agent.Session.Events`、`agent.Session.Answer`

1. 提交触发任务并观察URL请求。
2. 通过原句柄取消。
3. 核对原生答复、工具结果和根任务结果并收尾。

- `decision`。原生答复按原 ID 关联并匹配取消决定。接受表单时包含符合 schema 的值，其余分支使用该模式要求的无表单值答复。
- `request`。原请求模式、请求 ID 与本次受控工具调用关联。按所选变体核对 schema 或受控 URL。
- `result`。本次受控工具确认收到该决定，且同一调用和根任务各有可关联的结果。

<a id="case-history.read-main-messages"></a>

### `history.read-main-messages`

按原生顺序读取已保存的主会话消息。历史来源 `SDK-CASE-043`。

**前置条件**

在同一隔离会话执行两轮带独立标记的问答。保存原生 ID 与四条预期消息，结束交互。

**公开入口**

`agent.HistoryReader.ReadMainHistory`

1. 使用独立 SDK 主消息历史入口按原 ID 读取。
2. 核对四条消息及读取期间的原生交互边界。

- `ordered-messages`。按已知 ID 读取同一主会话并核对两个用户消息与两个助手回复的内容、角色和原生顺序。
- `read-only`。读取阶段没有提交输入、启动模型执行或取得旧请求的回答权。
- `saved-session`。保存原 Session ID 与两轮独立的用户和助手内容。

<a id="case-session.resume-with-context"></a>

### `session.resume-with-context`

按原会话 ID 恢复并继续对话。历史来源 `SDK-CASE-044`。

**前置条件**

打开隔离会话，首轮给出独立随机标记并观察结果，保存原生 ID 后关闭。

**公开入口**

`agent.Core.Resume`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 对同一存储范围调用普通 Resume，传入已保存的原生 ID。
2. 提交省略原标记的第二轮输入，观察结果并关闭。

- `absolute-cwd`。Open 和 Resume 使用显式绝对工作目录。
- `agent-message`。同一执行交付含保存标记的完整 agent.message。
- `continuation-result`。Resume 后的新输入完成，助手回复第一轮给出的代码。第二轮提示不包含代码。
- `execution-end`。同一执行交付正常结束的 idle 事件。
- `execution-start`。恢复后的输入使同一会话进入 running。
- `headless-start`。无终端的 SDK 驱动启动原生连接并完成会话交互。
- `resume-effort`。恢复同一原生会话时显式指定推理强度并核对原生请求。
- `resume-model`。恢复同一原生会话时显式指定模型并核对原生请求。
- `same-session`。核对 Resume 使用已保存的原生 Session ID，返回同一非空 ID。

<a id="case-config.append-system-instruction-at-open"></a>

### `config.append-system-instruction-at-open`

打开会话时应用追加系统指令。历史来源 `SDK-CASE-045`。

**前置条件**

启动隔离 Core，使用只含本次标记的 AdditionalSystemPrompt。提示文本省略标记。

**公开入口**

`agent.Core.Open`、`agent.OpenOptions.AdditionalSystemPrompt`、`agent.Session.StartOrSteer`

1. 向公开 Open 传入追加指令。
2. 提交任务并核对原生配置及回复。
3. 关闭会话与 Core。

- `open-instruction`。Open 发送本次追加指令。首次结果只包含 Open 指令指定的标记。

<a id="case-config.replace-system-instruction-at-resume"></a>

### `config.replace-system-instruction-at-resume`

恢复同一会话时替换追加系统指令。历史来源 `SDK-CASE-045`。

**前置条件**

先用第一条追加指令打开独立会话并完成一轮，保存原生 ID 后关闭。准备含不同标记的新指令，第二轮提示文本省略两个标记。

**公开入口**

`agent.Core.Resume`、`agent.ResumeOptions.AdditionalSystemPrompt`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 用原生 ID 通过普通 Resume 附着，传入新的 AdditionalSystemPrompt。
2. 提交第二轮输入并核对原生配置与公开回复。
3. 关闭会话与 Core。

- `resume-instruction`。Resume 原 Session ID 时发送新的追加指令。恢复后结果只包含 Resume 指令指定的标记。
- `same-session`。Resume 使用并返回与首轮相同的原生 Session ID。

<a id="case-tools.call-external-mcp--stdio"></a>

### `tools.call-external-mcp[stdio]`

调用外部 MCP 工具并在答复中使用结果。历史来源 `SDK-CASE-046`。

**前置条件**

启动本地受控 stdio MCP 服务，令服务为本次执行生成唯一标记。用户输入省略标记。

**公开入口**

`agent.Core.Open`、`agent.OpenOptions.MCPServers`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 在 OpenOptions.MCPServers 使用实际命令和参数打开会话。
2. 提交调用受控工具的任务，观察工具与执行结果。
3. 关闭会话、Core 和受控服务。

- `execution-result`。同一执行的助手回复使用服务标记，用户输入省略该标记。
- `native-lifecycle`。同一会话中 agent.tool_call 和终态 agent.tool_result 的原生 toolCallId、名称、provider 和 kind 一致，按原生阶段确认终态，独立于工具业务结果。
- `tool-call`。所选传输上的受控服务收到实际 replay_token 调用，SDK 观察匹配工具 ID 和调用。
- `tool-result`。服务返回本次生成的标记，SDK 观察与同一工具 ID 关联的结果。

<a id="case-tools.call-external-mcp--streamable-http"></a>

### `tools.call-external-mcp[streamable-http]`

调用外部 MCP 工具并在答复中使用结果。历史来源 `SDK-CASE-047`。

**前置条件**

在隔离回环地址启动受控 Streamable HTTP MCP 服务，令服务为本次执行生成唯一标记。用户输入省略标记。

**公开入口**

`agent.Core.Open`、`agent.OpenOptions.MCPServers`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 在 OpenOptions.MCPServers 使用实际 HTTP 地址打开会话。
2. 提交调用受控工具的任务，观察工具与执行结果。
3. 关闭会话、Core 和受控服务。

- `execution-result`。同一执行的助手回复使用服务标记，用户输入省略该标记。
- `native-lifecycle`。同一会话中 agent.tool_call 和终态 agent.tool_result 的原生 toolCallId、名称、provider 和 kind 一致，按原生阶段确认终态，独立于工具业务结果。
- `tool-call`。所选传输上的受控服务收到实际 replay_token 调用，SDK 观察匹配工具 ID 和调用。
- `tool-result`。服务返回本次生成的标记，SDK 观察与同一工具 ID 关联的结果。

<a id="case-conversation.observe-follow-up-receipt"></a>

### `conversation.observe-follow-up-receipt`

观察执行期间第二次输入的 SDK 发送回执与原生调度证据。历史来源 `SDK-CASE-048`。

**前置条件**

准备会产生可观察进度和原生调度证据的第一轮，以及唯一第二条文本。

**公开入口**

`agent.Core.Open`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 在第一轮活动期间提交第二条输入并获取公开 InputReceipt。
2. 记录第二次输入的出站、接纳及调度证据，再关闭。

- `native-acceptance`。有独立原生确认时核对第二次提交的关联身份。只有本地写入时把原生接纳记为未观察。
- `scheduling`。核对可关联的活动 turn 身份或原生 disposition。只有 best-effort 回执时报告调度未观察。
- `send-receipt`。核对第二次提交关联的公开回执及完整原生出站写入。记录 InputReceipt 的 submission、result 和 Acceptance 中实际可观察的字段。

<a id="case-history.handoff-to-live-events"></a>

### `history.handoff-to-live-events`

验证历史回放完成事件和同一事件流的实时交接。历史来源 `SDK-CASE-051`。

**前置条件**

创建有独立标记的保存历史，结束交互并保存原生会话 ID。

**公开入口**

`agent.ReplayCore.ResumeWithReplay`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 使用 ResumeWithReplay 建立同一消费入口。
2. 读历史直到完成事件，再提交独立新输入。
3. 从同一入口收集实时结果并收尾。

- `completion`。恰好一次 session.replay_completed，包含 provider 原生穷尽证据。完成前不提交新输入。
- `live-handoff`。完成后从原消费者句柄收到新输入对应的实时终态，历史和实时内容可区分且无重复。
- `replay-source`。ReplaySource 标识同一原生会话及可验证的历史范围。旧消息以原生顺序在回放阶段交付。

<a id="case-tools.run-dynamic-tool"></a>

### `tools.run-dynamic-tool`

向原生请求返回 Go 动态工具结果。历史来源 `SDK-CASE-054`。

**前置条件**

在隔离会话注册无副作用 Go 工具，准备本次生成的独立返回标记。

**公开入口**

`agent.Core.Open`、`agent.OpenOptions.DynamicTools`、`agent.Session.StartOrSteer`、`agent.Session.Close`

1. 提交需要该工具的任务。
2. 观察原生反向请求与 Go handler 参数，发送关联结果。
3. 观察同一执行结果并收尾。

- `registration`。原生路径使用同一显式注册的工具名和参数 schema。
- `result-delivery`。SDK 向匹配请求返回 handler 生成的标记，助手结果体现该标记。
- `reverse-request`。同一原生反向工具调用触发 Go handler，核对调用 ID 和参数。

<a id="case-tools.discard-late-result"></a>

### `tools.discard-late-result`

关闭会话后丢弃动态工具的迟到结果。历史来源 `SDK-CASE-054`。

**前置条件**

独立注册带握手屏障的 Go 工具。准备让本次 handler 保持未完成，直到收到关闭信号。

**公开入口**

`agent.Core.Open`、`agent.OpenOptions.DynamicTools`、`agent.Session.StartOrSteer`、`agent.Session.Close`

1. 提交需要该工具的任务并等到匹配的反向请求触发 handler。
2. 保持 handler 阻塞时关闭 Session。
3. 释放 handler，核对清理及原生通道。

- `late-result`。关闭后释放本次 handler，已关闭的原生通道没有迟到结果，资源清理完成。

<a id="case-tools.select-builtins--elicitation-on"></a>

### `tools.select-builtins[elicitation-on]`

分别验证 ToolOptions 和 EffectiveTools 的内置工具开关。历史来源 `SDK-CASE-055`。

**前置条件**

为独立会话准备受控工具请求。显式打开 Elicitation并记录所需原生配置。

**公开入口**

`agent.Core.Open`、`agent.OpenOptions.Tools`、`agent.Session.EffectiveTools`

1. 通过 Open 传入本次 ToolOptions。
2. 读取 EffectiveTools 并触发受控工具请求。
3. 核对所选变体的原生边界并收尾。

- `effective-options`。核对对应 EffectiveTools 取值或启动前返回的 unsupported。
- `elicitation-on`。核对 EffectiveTools.Elicitation 和受控提问是否使用该原生路径。若已降级，单独报告。
- `native-boundary`。核对受控原生请求的边界并记录仍开放的工具、降级或不支持原因。

<a id="case-tools.select-builtins--elicitation-off"></a>

### `tools.select-builtins[elicitation-off]`

分别验证 ToolOptions 和 EffectiveTools 的内置工具开关。历史来源 `SDK-CASE-055`。

**前置条件**

为独立会话准备受控工具请求。显式关闭 Elicitation并记录所需原生配置。

**公开入口**

`agent.Core.Open`、`agent.OpenOptions.Tools`、`agent.Session.EffectiveTools`

1. 通过 Open 传入本次 ToolOptions。
2. 读取 EffectiveTools 并触发受控工具请求。
3. 核对所选变体的原生边界并收尾。

- `effective-options`。核对对应 EffectiveTools 取值或启动前返回的 unsupported。
- `elicitation-off`。核对显式关闭返回 false，受控提问不能走关闭的路径。若无法保证关闭，检查启动前的 unsupported。
- `native-boundary`。核对受控原生请求的边界并记录仍开放的工具、降级或不支持原因。

<a id="case-tools.select-builtins--restrict-local"></a>

### `tools.select-builtins[restrict-local]`

分别验证 ToolOptions 和 EffectiveTools 的内置工具开关。历史来源 `SDK-CASE-055`。

**前置条件**

为独立会话准备受控工具请求。显式启用 RestrictLocal并记录所需原生配置。

**公开入口**

`agent.Core.Open`、`agent.OpenOptions.Tools`、`agent.Session.EffectiveTools`

1. 通过 Open 传入本次 ToolOptions。
2. 读取 EffectiveTools 并触发受控工具请求。
3. 核对所选变体的原生边界并收尾。

- `effective-options`。核对对应 EffectiveTools 取值或启动前返回的 unsupported。
- `native-boundary`。核对受控原生请求的边界并记录仍开放的工具、降级或不支持原因。
- `restrict-local`。核对 EffectiveTools.RestrictLocal 及该 provider 定义的本地工具暴露或执行边界，记录仍保留的工具。

<a id="case-session.archive"></a>

### `session.archive`

归档会话并读回原生归档状态。历史来源 `SDK-CASE-056`。

**前置条件**

创建隔离会话并完成一轮，保存原生 ID 和未归档元数据。

**公开入口**

`agent.Archiver.Archive`、`provider-native state readback`

1. 对该 ID 调用 Archive。
2. 独立读回相同 ID 的原生状态并收尾。

- `archive`。Archive 的接受回执与同一 Session ID 相关联，原生读回表明已归档。

<a id="case-session.unarchive"></a>

### `session.unarchive`

取消会话归档并读回原生状态。历史来源 `SDK-CASE-056`。

**前置条件**

创建隔离会话并完成一轮。保存原生 ID，在本次执行先归档并读回已归档状态。

**公开入口**

`agent.Archiver.Unarchive`、`provider-native state readback`

1. 对该 ID 调用 Unarchive。
2. 独立读回相同 ID 的原生状态并收尾。

- `unarchive`。Unarchive 的接受回执关联同一 Session ID，读回表明已取消归档。

<a id="case-decision.apply-permission-preset--open"></a>

### `decision.apply-permission-preset[open]`

验证权限预设在创建和恢复附着时的生效边界。历史来源 `SDK-CASE-057`。

**前置条件**

准备隔离工作区、可观察的权限行为和各次操作独立的临时夹具。准备受支持和明确不支持的预设值。

**公开入口**

`agent.Core.Open`、`agent.Core.Resume`、`agent.OpenOptions.PermissionPreset`、`agent.Session.StartOrSteer`

1. 使用该预设 Open 新会话。
2. 核对原生显式映射，并通过受控操作验证生效范围。
3. 用独立尝试验证 unsupported 并在结束后清理。

- `preset`。当次显式预设的原生映射和实际受控行为与附着对应。只在独立观察证实后声明生效。
- `unsupported-preset`。逐预设报告支持范围。对不支持的值核对原生副作用前返回 unsupported。

<a id="case-decision.apply-permission-preset--resume"></a>

### `decision.apply-permission-preset[resume]`

验证权限预设在创建和恢复附着时的生效边界。历史来源 `SDK-CASE-057`。

**前置条件**

准备隔离工作区、可观察的权限行为和各次操作独立的临时夹具。准备受支持和明确不支持的预设值。

**公开入口**

`agent.Core.Open`、`agent.Core.Resume`、`agent.OpenOptions.PermissionPreset`、`agent.Session.StartOrSteer`

1. 先创建并关闭原会话，再用相同原生 ID 和当次预设 Resume。
2. 核对原生显式映射，并通过受控操作验证生效范围。
3. 用独立尝试验证 unsupported 并在结束后清理。

- `preset`。当次显式预设的原生映射和实际受控行为与附着对应。只在独立观察证实后声明生效。
- `unsupported-preset`。逐预设报告支持范围。对不支持的值核对原生副作用前返回 unsupported。

<a id="case-config.override-process-env"></a>

### `config.override-process-env`

验证 ProcessEnv 覆盖及每次附着的进程范围。历史来源 `SDK-CASE-058`。

**前置条件**

启动独立 Core。准备无敏感值的基底、覆盖、新增和附着专用环境键。

**公开入口**

`agent.Core.Open`、`agent.Core.Resume`、`agent.OpenOptions.ProcessEnv`

1. 用第一组 ProcessEnv 打开、执行并关闭。
2. 用不同 ProcessEnv 恢复同一会话并执行。
3. 观察新进程、对照会话及宿主，再关闭。

- `isolation`。宿主和其他会话未继承覆盖。仅采集本用例的非秘密键。
- `open-env`。Agent 子进程启动环境有本次覆盖值和新增键，未覆盖的基底键按原生作用域保留。
- `resume-env`。恢复后的独立进程观察到本次值，无前一次附着专属值。

<a id="case-config.override-shell-env"></a>

### `config.override-shell-env`

验证 ShellEnv 覆盖及其 Shell 作用域。历史来源 `SDK-CASE-059`。

**前置条件**

准备可观测原生 Shell 并建立不同的宿主、Agent 和 Shell 观测值。

**公开入口**

`agent.Core.Open`、`agent.OpenOptions.ShellEnv`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 使用指定 ShellEnv 打开会话。
2. 要求执行受控 Shell 工具，记录工具结果及隔离对照。
3. 关闭会话和 Core。

- `process-isolation`。Agent 启动进程环境和没有该覆盖的对照会话保持基底值。
- `runtime-boundary`。记录平台、Shell 类型及原生工具配置，逐项报告不支持的运行边界。
- `shell-value`。相关 Shell 工具实际运行，结果含本次 ShellEnv 的值。

<a id="case-config.read-additional-directory"></a>

### `config.read-additional-directory`

通过附加目录读取工作目录之外的夹具内容。历史来源 `SDK-CASE-060`。

**前置条件**

在工作目录外的隔离附加目录创建带独立标记的文件。准备相同隔离规则的对照会话。

**公开入口**

`agent.Core.Open`、`agent.OpenOptions.AdditionalDirs`、`agent.Session.StartOrSteer`、`agent.Session.Events`

1. 使用显式附加目录打开并要求读取文件。
2. 观察原生配置、文件工具结果及助手回复。
3. 运行无授权的独立对照并收尾。

- `file-content`。实际文件调用读取附加目录的夹具，工具和助手结果均含文件内标记。
- `native-directories`。原生会话创建请求携带精确的附加目录，实际 Cwd 保持原值。
- `scope-control`。同一隔离策略下，无附加目录的对照会话不能借用本次附着授权。

<a id="case-config.propagate-prompt-trace"></a>

### `config.propagate-prompt-trace`

验证 Prompt 追踪上下文的单次请求传播。历史来源 `SDK-CASE-061`。

**前置条件**

准备可观察原生入口 trace carrier 的测试对端，生成有效和无效 carrier。

**公开入口**

`agent.Session.StartOrSteer`、`agent.WithTraceContext`

1. 依次提交带有效 carrier、无 carrier 和无效 carrier 的请求。
2. 记录原生入口和三个任务结果后收尾。

- `carrier-propagated`。首个原生请求入口观察到本次 traceparent 和可选 tracestate，匹配原始 carrier。
- `invalid-carrier`。单独尝试无效 carrier，报告不传播且业务提交仍可完成。
- `request-scope`。第二次本次无 carrier 的提交不携带前一次值；两次均观察到业务结果。
