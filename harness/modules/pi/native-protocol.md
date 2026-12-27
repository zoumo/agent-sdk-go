---
type: Module Design
title: Pi 原生协议
description: 定义 Pi RPC、JSONL 和保存的 Session 格式的基线、手工维护方式及兼容边界。
status: stable
---

# Pi 原生协议

## 协议来源与维护

输入基线为 MIT 许可的官方 Pi **1.6.0**，提交 `faac585884ae2c013a6b1400f3e9e77f10b34bac`。SDK 按以下输入手工维护原生值与解码器，为每份输入登记原始字节摘要。

| 来源 | 约束的行为 |
| --- | --- |
| RPC 命令、事件及官方 RPC 客户端 | 用命令 ID 关联响应。异步事件按到达顺序交付并保留未知字段。扩展 UI 对话用原请求 ID 回答。 |
| JSONL 输出约定 | 在逐条记录的边界解码，区分命令响应与异步事件。 |
| 保存的 Session 格式 | 单独解析文件头、条目 ID、父子关系与文件顺序。磁盘历史按文件顺序读取。 |

## 兼容性

1.6.0 是协议和历史格式的审阅基线。SDK 最低支持 Pi 1.10.0。原生 RPC 握手按会话身份和命令响应检查兼容性，调用方负责确保所用 CLI 满足最低版本。新开或绑定连接时，必须从 `get_state` 得到 Session ID。恢复已有会话，还须核对文件头中的工作目录、Session ID 和握手身份。历史查询以只读方式处理可识别的已保存记录，保留旧记录原貌。

其他版本按所用命令、事件和历史格式核对。将原生事件纳入[统一事件](../agent/events.md)时，需另行定义映射。

Pi 的外部 MCP 和 Go 工具注册能力见 [Provider 能力矩阵](../agent/provider-matrix.md#c-组会话选项)。

## 前台结算与后台工作

原生 `Session.PromptWritePending()` 标识尚未结束的 prompt 帧写入。响应先到时，prompt 等待本帧写入完成再返回。取消或关闭可结束等待并保留已收到的响应，写入可能仍在进行。写入返回即解除占用，等待命令响应由原调用单独处理。统一层据此执行[输入准入](../agent/design.md#生命周期与状态)。

统一适配器在收到 `agent_settled` 后报告前台 `idle`。`agent_end` 标记底层运行结束，后续仍可有自动工作。普通 Bash 和启动 detached 进程的 Bash 都按同一规则交付 `tool_execution_end` 中的工具结果，工具返回本身不结算前台。原生 `abort_bash` 只请求中止当前用户 shell 命令。统一 `Interrupt` 仍使用原生 `abort`，回执表示原生接纳，结算由事件确认。

现有 Pi RPC 未提供脱离进程的后台工作声明、独立身份或终态。统一状态查询和状态事件均给出 `background: []`。工具参数和宿主进程观察不参与后台发现。统一 Session 不实现 `BackgroundCanceler`，不派发原生命令。[统一状态与中断合同](../agent/design.md#生命周期与状态)

## Session 进程证据

统一 Pi 使用[启动声明](../agent/design.md#启动声明)选择程序，启动前缀参数在 `--mode rpc` 之前传入。

原生 `Open` 和统一适配器的 Open、Resume 各拥有本次启动的 Pi RPC 子进程。恢复相同 Session ID 时，新旧进程的证据互不影响。原生 `Attach` 仅接管外部流，不提供进程证据。

原生 `LocalProcess` 按[本地子进程生命周期](../agent/design.md#本地子进程生命周期)提供 `WaitExit` 和 `WaitRelease`。已接纳的显式关闭决定 `Expected`，读取失败后的清理不计为显式关闭。临时提示文件清理失败属于释放结果，不改写进程退出结果。

原生 `WaitRelease` 等待句柄关闭和已接纳事件通过 `Receive` 移交。`CloseAndDiscard` 若丢弃已接纳的事件，释放结果报告失败。统一适配器还等待原生事件投影、SDK 扩展清理和本次附着解除。不要求调用方排空统一事件流。

## 实时事件投影

统一 Pi 从本次 Open 或 Resume 独占的 RPC 进程读取异步事件，按[统一原生事件合同](../agent/events.md#原生事件)逐帧发布。命令响应和独立加载的历史使用各自的接口。Open 与 Resume 都接受同一个原生事件开关。

消息开始帧建立块关联。文本和思考增量沿用该关联。`contentIndex` 缺失或为 `null` 时，记录一次映射缺口，沿用块下标 0 交付可用增量。开启原生事件时，先以 `unsupported` 交付该帧原文。显式下标 0 视为有效坐标。消息结束帧按原块顺序交付可转换的内容。无法转换的块共用一份 `unsupported` 原文，后续有效块沿用原来的块下标。仅跟踪生命周期或进度的控制帧，以及重复到达或在工作结束后到达的 SDK 交互请求，记为 `consumed`。有效 RPC 对象若在统一事件信封校验时失败，先按开关交付该帧原文和可用的业务输出，再沿原有路径报告终止错误。

成功压缩触发上下文用量失效并重新采样。压缩帧可以随用量失效事件交付，后续采样单独发布。`agent_settled` 按登记顺序结算剩余交互，再发空闲状态。关闭原生事件时仍执行这些状态更新和采样。

## 进程环境与历史目录

原生 `Options.Env` 和统一适配器的 `Config.Launch.Env` 遵循[进程环境声明](../client/design.md#process-environment-declarations)。统一适配器最后叠加本次 `ProcessEnv`，包括显式空值。每次操作取一份有效环境快照。精确恢复用这份快照查找文件并启动 Pi。`ReadMainHistory` 使用同一目录规则，不启动进程。

`Command` 未设置时使用 `pi`。当 `Command` 只有名称时，SDK 只在有效 `PATH` 的绝对目录中查找，不回查宿主 `PATH`。先解析声明再传入快照不会改变查找结果。

Pi 1.6.0 与 1.8.0 的会话目录按以下顺序选择。统一适配器不提供 `Config.SessionDir`。保留原生 `Options.SessionDir`，映射到 `--session-dir`。

1. 非空的 `--session-dir`。
2. 非空的 `PI_CODING_AGENT_SESSION_DIR`。
3. `settings.json` 的 `sessionDir`。工作目录下 `.pi/settings.json` 的字段覆盖全局设置，包括空字符串和 `null`。全局文件位于 `PI_CODING_AGENT_DIR`，该变量为空时位于有效 `HOME` 下的 `.pi/agent`。
4. 全局设置目录下的 `sessions/<编码后的工作目录>`。Pi 去掉工作目录的一个前导分隔符，将 `/`、`\` 和 `:` 替换成 `-`，再在两端加 `--`。

相对目录从 Pi 进程的实际工作目录解析，包括来自全局设置的相对目录。`~` 使用有效 `HOME` 展开，Windows 使用 `USERPROFILE`。原生启动要求相应的有效变量非空。离线解析仅在使用默认全局目录或展开 `~` 时要求该变量。SDK 不查询宿主账号的 home 目录作为后备。

精确恢复与主历史读取只查询选定目录。相关设置无法解析、目录无法读取、目标缺失或身份歧义时，SDK 不搜索其他目录。预检不创建目录，不锁定或改写设置和历史。独立的文件查询仍可传入含绝对工作目录和会话目录的 `HistoryScope`。

[Pi 1.6.0 启动顺序](https://github.com/earendil-works/pi/blob/faac585884ae2c013a6b1400f3e9e77f10b34bac/packages/coding-agent/src/main.ts) · [Pi 1.8.0 启动顺序](https://github.com/earendil-works/pi/blob/867444aa64f64a5dd69efe74a620530fa5fd37ea/packages/coding-agent/src/main.ts) · [设置合并](https://github.com/earendil-works/pi/blob/faac585884ae2c013a6b1400f3e9e77f10b34bac/packages/coding-agent/src/core/settings-manager.ts) · [路径解析](https://github.com/earendil-works/pi/blob/faac585884ae2c013a6b1400f3e9e77f10b34bac/packages/coding-agent/src/utils/paths.ts)

## 已保存历史分页快照

`client/pi.ReadSessionHistory(ctx, scope, sessionID, window)` 每次独立查找并校验文件，即使只返回一页也校验到文件末尾。多次调用可读到不同版本。只取一页时可继续使用此入口。多页要复用一个逻辑版本时，调用 `OpenSessionHistorySnapshot(ctx, scope, sessionID) (*SessionHistorySnapshot, error)`，再使用快照的 `Read(ctx, window) (SessionHistory, error)`。两者均不启动 Pi，不跟随 `ParentSession`，也不使用实时 `get_entries` 的游标。

**写方协作是创建快照的前提。** 调用方必须在查找会话前确认没有在途原地改写，并持续排除所有原地改写，直到创建返回。包括迁移在内的各写方都必须参与，保护范围覆盖每次逻辑改写的全部步骤。保留已有前缀的追加（包括补齐残尾）和以完整版本原子替换同名文件仍可进行。SDK 不加锁，也不检测调用方是否满足前提。固定长度双读至多发现所见差异或短读。改后恢复可能躲过比较，合法中间态可能两次都被读到，取长度后以更长版本原地覆盖也可能两次都只读到新版前缀。双读相等不能证明逻辑提交。

在上述前提下，创建成功只对应一个逻辑版本。SDK 沿用明确作用域、精确 ID 查找、已打开文件的身份与头复核，固定该文件及打开时的长度。固定后超出边界的追加不会被读到，原子换名也不会切换读取来源。SDK 一次完整校验并解码边界内的条目。空白行和未完成的无换行残尾不计入窗口，残尾置 `TrailingPartial`；合法无换行记录计入，页外完整记录损坏仍返回 `ErrInvalidHistory`。创建失败或取消不返回快照。

每页按原文件顺序返回，包含其他分支的条目。窗口的 `Offset` 从零开始，`Limit` 为零表示读到尾，负值报错。越界返回空页并保留请求偏移；有后续项时 `HasMore` 为真，`NextOffset` 是下页偏移。每页独立拥有头和条目的原始 JSON、条目切片及非空父 ID 指针。读页取消不交付部分结果，重新读页不受影响。创建返回后，页内和页间发生的任何源文件变更都不会影响该快照。

首屏承担整份历史的解码和保存成本，快照在内存中持有全部解码条目和原始 JSON。创建返回前关闭所有文件，不持有创建的 context。后续页只从内存复制请求范围，无文件读取或 JSON 解码，也不需要继续排除写方。快照无需关闭，丢弃最后的引用后由 GC 回收。

## 扩展加载

统一 adapter 的 SDK Session 扩展要求 Pi 版本按 SemVer 优先级不低于 `1.10.0`，不设上限。版本检查通过后，仍须确认本次加载的扩展已就绪。会话级 MCP 另须确认注册未失败。最低版本要求不代表未验证的较新版本已兼容。[Replay 扩展来源](../../adr/0007-sdk-replay-package-ownership.md#driver-与共享扩展)

原生 `client/pi.Options.NoExtensions` 对应 `--no-extensions`。该参数关闭用户和项目扩展的发现，并省略默认内置扩展。`ExtensionPaths` 对应 `-e`，在关闭发现时仍可显式加载扩展。

Pi 1.6.0 合并显式和发现的扩展时，优先保留显式路径。Pi 按规范化后的真实文件路径或 `builtin:<name>` 标识去重。不同扩展声明同名工具时，由 Pi 处理冲突。[Pi 1.6.0 资源加载器](https://github.com/earendil-works/pi/blob/faac585884ae2c013a6b1400f3e9e77f10b34bac/packages/coding-agent/src/core/resource-loader.ts)

## 子 Agent 派生

Pi 1.6.0 的 CLI 和 RPC 没有独立的原生子 Agent 派生选项。上游的 `subagent` 示例是单独安装的扩展，不在默认内置扩展中。[CLI 选项](https://github.com/earendil-works/pi/blob/faac585884ae2c013a6b1400f3e9e77f10b34bac/packages/coding-agent/src/cli/args.ts) · [RPC 命令](https://github.com/earendil-works/pi/blob/faac585884ae2c013a6b1400f3e9e77f10b34bac/packages/coding-agent/docs/rpc-commands.md) · [内置扩展清单](https://github.com/earendil-works/pi/blob/faac585884ae2c013a6b1400f3e9e77f10b34bac/packages/coding-agent/src/extensions/index.ts) · [子 Agent 示例](https://github.com/earendil-works/pi/blob/faac585884ae2c013a6b1400f3e9e77f10b34bac/packages/coding-agent/examples/extensions/subagent/README.md)

`--no-extensions` 改变扩展发现，`--no-tools` 默认禁用内置工具和扩展工具。两者都不是独立的派生控制。[统一会话选项](../agent/session-options.md#关闭原生子-agent-派生)

## 附着历史读取

统一接口 `ResumeWithReplay` 用普通恢复的文件头、工作目录和握手 ID 核实附着。来源证据包含 `sessionId` 和 `cwd`。读取历史时，适配器在同一连接发送一次无 `since` 的 `get_entries`，从响应的 `leafId` 沿 `parentId` 找到显式 null 根，再从根到叶交付记录。结果以 `get_entries_parent_chain` 标明验证方式，保留这次响应的 `leafId`。`leafId: null` 表示空分支。选中路径上的 ID 不唯一、引用缺失、根缺少 `parentId` 或父链成环均使读取失败。[统一恢复合同](../agent/design.md#恢复并读取历史)

用户消息保留文本和图片块。助手文本和思考以条目 ID 和块下标关联；工具调用和结果通过同一分支上的原生调用 ID 和工具名关联。工具调用记录证明助手提出了请求，执行状态记为 `unknown`；只有实际结果记录才能报告成功或失败。结果保留原始输出的缺失、null 和显式空数组。每个内容事实保留原生条目和父 ID、完整条目 JSON；时间优先取原生消息时间，其次取条目时间。缺少这两项时省略时间。

压缩、分支摘要、上下文编辑、模型设置和其他可识别的控制条目保存在读取结果的 `controlRecords` 中，包括系统提示和工具配置。压缩前仍在选定父链上的消息按原貌交付。扩展注入的 `custom_message`、未知角色、无法归类的工具或不支持的内容块导致转换失败。原生条目与树查询仍支持查看废弃分支。

## 模型发现与初始选择

`get_available_models` 返回带 `provider` 和 `id` 的原生模型对象。适配器缺少任一字段时拒绝不完整的目录。有 `Config.Provider` 时，按 Pi CLI 的大小写不敏感规则只保留该 provider 的模型，返回原生 `id`；没有匹配项时返回空目录。未设置 `Config.Provider` 时，返回 Pi CLI 接受的 `provider/id` 引用，保留模型 ID 中的斜杠，不把不同 provider 的同名模型合并。

目录 ID 可原样传给 `OpenOptions.Config.Model`：有固定 provider 时使用 `--provider <provider> --model <id>`，否则使用 `--model <provider>/<id>`。Pi 1.10.0 的 CLI 在全部已注册聊天模型中按大小写不敏感的最长 provider 前缀解析引用；即使较长前缀下没有匹配模型，也可能以该 provider 回退到自定义 ID。未固定 provider 时，若 RPC 目录显示更长的 provider 前缀、等价 provider 名或重复的选择引用，整次查询返回 `list_models_unavailable`，不发布部分目录或替换成功快照。仅模型 ID 含斜杠不构成冲突。RPC 只提供可用模型，不能排除未出现在目录中的 provider；需要固定选择范围时应设置 `Config.Provider`。这不改变运行中 `set_model` 对独立 provider 和 modelId 的要求。

验收使用受控原生 RPC 对端返回不同 provider 的同名模型以及不属于固定 provider 的模型；分别核对过滤、空目录和带限定的 ID，并将每个返回值传入 Open，检查实际 CLI 参数选中原始条目。另核对直接碰撞、较长 provider 只有不同模型、普通 `org/model`、固定 provider 不受抢占影响，以及失败刷新保留成功快照。

## 设置会话标题

原生 RPC 命令 `set_session_name` 接收 `name` 字段，仅在成功响应中确认请求，不返回标题文本，也不触发 `prompt` 或模型轮次。统一会话的 `TitleSetter` 复用当前附着派发该命令，不启动额外 Pi 进程，也不直接写会话文件。[设置原生标题](../agent/design.md#设置原生标题)

上游发布记录显示 `set_session_name` 引入于 Pi `0.50.4`。本仓审阅的协议基线为 `1.6.0`（`faac585884ae2c013a6b1400f3e9e77f10b34bac`），并已按 `1.8.0`（`867444aa64f64a5dd69efe74a620530fa5fd37ea`）核对一致行为。不支持该命令的对端返回 `Unknown command: set_session_name`。[Pi 1.6.0 RPC 实现](https://github.com/earendil-works/pi/blob/faac585884ae2c013a6b1400f3e9e77f10b34bac/packages/coding-agent/src/modes/rpc/rpc-mode.ts) · [Pi 1.8.0 RPC 实现](https://github.com/earendil-works/pi/blob/867444aa64f64a5dd69efe74a620530fa5fd37ea/packages/coding-agent/src/modes/rpc/rpc-mode.ts)

SDK 原样发送通过校验的标题。Pi 1.6.0 与 1.8.0 在 RPC 入口对 `name` 裁剪首尾空白，空结果返回 `Session name cannot be empty`。`SessionManager.appendSessionInfo` 还会将回车换行序列折叠为单个空格并再次裁剪首尾空白，再追加 `session_info` 条目。读回标题须独立调用 `get_state`，检查 `sessionName` 并核对 `sessionId` 未变。[Pi 1.6.0 SessionManager](https://github.com/earendil-works/pi/blob/faac585884ae2c013a6b1400f3e9e77f10b34bac/packages/coding-agent/src/core/session-manager.ts) · [Pi 1.8.0 SessionManager](https://github.com/earendil-works/pi/blob/867444aa64f64a5dd69efe74a620530fa5fd37ea/packages/coding-agent/src/core/session-manager.ts)

新建空会话在写入首条 `user` 或 `assistant` 消息前不会落盘。此时 `set_session_name` 只把 `session_info` 保存在内存中，当前附着的 `get_state` 可以立即读回，但不会创建 JSONL 文件；若在产生对话消息前关闭，该标题不会持久化。已持久化的会话调用 `set_session_name` 后会立即追加 `session_info` 到原 JSONL 文件；关闭并以同一 `sessionId` 恢复后，独立 `get_state` 可读回规范化后的 `sessionName`，`ResumeWithReplay` 将活动链上的 `session_info` 归入 `controlRecords`。

## 升级验收

对照新旧输入列出新增、变更和移除的命令、事件与历史字段。用受控对端验证并发响应关联、原生拒绝、未知输入和 UI 回答。分别验收实际 CLI 握手与已有历史文件的读取、身份核对及恢复。[测试分层](../../principles/testing.md)
