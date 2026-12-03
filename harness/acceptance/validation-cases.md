---
type: Specification
title: SDK 共同验收
status: stable
description: "说明 SDK 共同验收的用户目标、回放流程、原生适配边界及其与可执行验收矩阵的关系。"
tags: [acceptance, cases, simulation]
sources:
  - id: testing
    resource: "../principles/testing.md"
    title: "SDK 与 Replay 的测试分层"
---

# SDK 共同验收

<a id="stories-sdk-用户故事"></a>

## 行为目录与发布准入

`replay/data/behavior/catalog.json` 是共同验收的机器可读目录。它有七个用户目标。每个行为有一个主归属，其他目标可以引用同一行为。语义键的英文域是身份的一部分。修改主归属、名称或顺序时，保持语义键、变体及材料引用。

每个行为声明可观察的共同断言。每个默认执行项或具名变体声明自己的前置条件、操作和补充断言。执行项在本次执行中建立所需状态。旅程只按顺序引用执行项。例如“继续昨天的工作”依次引用记录发现、按原 ID 恢复和后续输入。

四个 provider 各自提供有效的路径、支持状态、原因和原生连接。provider 的补充检查验证原生差异。缺少公开路径或证据时按实际状态记录。四个 provider 使用同一组业务断言。

发布准入使用 `replay/data/behavior/admission-v1.1.json`，每个 provider 有 21 个执行项。Codex 的命令审批执行项是 `decision.cancel-command`。原生列表须明确提供取消，答案关联原请求，命令不执行，原轮中断，同一会话的新轮成功结束。Claude、Pi 和 Antigravity 继续执行 `decision.deny-command`。首版清单 `admission-v1.json` 保留历史准入身份。

录制切片 027、031、045 各拆为两个独立行为，046 和 047 对应一个行为的两个必选传输变体。每个切片的通过结论必须来自对应的独立断言。一次完整执行可以提供多个结论，前提是每个行为仍可独立执行，且所有结论都关联到本次执行中各自的证据。

验收记录绑定合同版本、准入清单版本及摘要、SDK 提交、provider、行为键、变体、材料身份和各断言的执行证据。准入通过要求合格材料、公共 SDK 业务断言、严格匹配与完整消费、EOF 和清理全部通过。缺失、失败和跳过均阻止对应准入。官方材料采用与当前 Go SDK 运行结论各自保留来源。只有相同清单和 SDK 提交的通过记录可支持当前发布。

下文保留 SDK-US 与 SDK-CASE 的基线流程，供复核旧计划、断言和录制身份。基线层级用于重现旧门禁。每个旧 case 的后继项及结构化断言去向见行为目录的 `legacyCase` 和 `legacyChecks`。

## SDK 用户故事

本文档定义 8 个真实用户目标及对应的验收条件。录制保存一次真实交互，严格回放按录制匹配请求并返回原生响应，SDK 仿真通过公开接口执行 case 并检查业务结果。

User story 表达完整使用目标，使用 `SDK-US-NNN`；验证 case 表达其中一条完整、可独立录制和回放的使用流程，使用独立的 `SDK-CASE-NNN`。不同输入类型、操作序列或原生行为可以形成不同 case；同一流程中的多条断言共同归属该 case。不能从 ID 的数字推断归属或驱动行为。

按 provider、case 和证据层报告 story 的验收范围。相同 story 中的 case 各自取证。

每个 case 的 `category` 决定它所属的类型。story 用主类型和范围描述用户目标，可逐项声明跨类型例外。
先看[按类型排列的准入清单](#准入清单)。各 story 的 case 列表按用户目标提供能力导航。
各 provider 的路径见 [provider binding](https://github.com/zoumo/agent-sdk-go/tree/main/replay/data/scenarios/bindings)。能力状态见固定录制生成的 `coverage.json`。
材料的验证和采用遵循 [Replay 验证与采用](../modules/replay/verification.md)。

### SDK-US-001

- 用户目标。在长期会话中提交输入、追加输入并观察结果。
- 主类型。`prompt`。
- 包含。文本与多模态输入，包括图片、文档、音频和资源链接。执行中追加输入、发送回执和上下文注入。
- 不包含。主会话历史读取与历史回放。中断、归档及资源释放。
- 跨类型例外。SDK-CASE-044 `lifecycle`，[必跑准入](#lifecycle)。恢复后继续对话是长期会话的用户目标。该 case 通过普通 Resume 验证同一原生会话恢复，因此归为 lifecycle。

**Case 列表（能力）**

| Case ID | 完整流程 |
|---|---|
| SDK-CASE-002 | 提交图片并读取结果 |
| SDK-CASE-003 | 提交文档并读取结果 |
| SDK-CASE-004 | 提交同一输入中的文本和图片并读取结果 |
| SDK-CASE-037 | 空闲时注入上下文，不启动执行，并在下次查询中使用 |
| SDK-CASE-038 | 执行中注入上下文，记录实际消费边界，并在后续查询中读取 |
| SDK-CASE-048 | 观察执行期间第二次输入的 SDK 发送回执与原生调度证据 |
| SDK-CASE-050 | 从同一次文本、图片及内嵌文档输入读取内容 |
| SDK-CASE-052 | 通过原生音频输入取得只存在于音轨中的内容 |
| SDK-CASE-053 | 将资源链接作为媒体附件提交并读取目标内容 |

### SDK-US-002

- 用户目标。观察工具执行并处理应用工具调用。
- 主类型。`tools`。
- 包含。文件工具、应用工具、外部 MCP 和 Go 动态工具。工具结果、任务完成、迟到结果丢弃和内置工具开关。
- 不包含。权限审批与问答。子 Agent 的身份与事件交付。

**Case 列表（能力）**

| Case ID | 完整流程 |
|---|---|
| SDK-CASE-007 | 处理应用工具请求并等待任务完成 |
| SDK-CASE-054 | 执行 Go 动态工具并在关闭后丢弃迟到的工具结果 |
| SDK-CASE-055 | 分别验证 ToolOptions 和 EffectiveTools 的内置工具开关 |

### SDK-US-003

- 用户目标。接收、等待并批准或拒绝权限请求。
- 主类型。`approval`。
- 包含。文件写入、命令和 MCP 工具调用的批准与拒绝。挂起审批、额外沙箱权限与权限预设。
- 不包含。无需授权的工具调用。选择题、文本题、表单与 URL 问答。

**Case 列表（能力）**

| Case ID | 完整流程 |
|---|---|
| SDK-CASE-012 | 持有审批期间观察事件与控制回执 |
| SDK-CASE-039 | 批准根 Thread 的默认 MCP 工具调用并读取结果 |
| SDK-CASE-040 | 批准已确认的子 Thread 的默认 MCP 工具调用并读取结果 |
| SDK-CASE-041 | 分别报告三种额外沙箱权限决定 |
| SDK-CASE-057 | 验证权限预设在创建和恢复附着时的生效边界 |

### SDK-US-004

- 用户目标。回答 Agent 提出的选择题或文本题。
- 主类型。`elicitation`。
- 包含。单选、自由文本与同一请求的多道问题。独立表单和 URL 请求的接受、拒绝与取消。
- 不包含。工具调用与沙箱权限审批。打开 URL 或验证外部授权结果。

**Case 列表（能力）**

| Case ID | 完整流程 |
|---|---|
| SDK-CASE-013 | 回答选择题并继续任务 |
| SDK-CASE-014 | 提供自由文本答案并继续任务 |
| SDK-CASE-015 | 回答一个请求中的多道问题 |
| SDK-CASE-042 | 回答独立表单 elicitation 的接受、拒绝和取消 |
| SDK-CASE-049 | 回答独立 URL elicitation 的接受、拒绝和取消 |

### SDK-US-005

- 用户目标。观察直接、嵌套、并行和后台子 Agent。
- 主类型。`subagent`。
- 包含。直接、嵌套、并行和后台子 Agent 的身份、关系和结果。子 Agent 详细事件交付策略。
- 不包含。已保存的子 Agent 历史与独立发现。子 Agent 的模型继承。

**Case 列表（能力）**

| Case ID | 完整流程 |
|---|---|
| SDK-CASE-016 | 观察直接子 Agent 的身份、输出与结果 |
| SDK-CASE-017 | 观察嵌套子 Agent 的实际父子关系 |
| SDK-CASE-018 | 观察并行子 Agent 的独立输出 |
| SDK-CASE-019 | 根任务结束后继续观察后台子 Agent |
| SDK-CASE-020 | 选择子详细交付策略并观察实际输出 |

### SDK-US-006

- 用户目标。设置模型与思考配置并观察生效情况。
- 主类型。`config`。
- 包含。模型选择与切换、思考设置、追加系统指令和子 Agent 模型继承。进程与 Shell 环境、附加目录和单次请求追踪。
- 不包含。权限预设与内置工具开关。输入内容及会话恢复后的对话延续。

**Case 列表（能力）**

| Case ID | 完整流程 |
|---|---|
| SDK-CASE-024 | 执行期间请求修改模型并观察结果 |
| SDK-CASE-025 | 创建会话时选择思考模式 |
| SDK-CASE-026 | 修改原生思考预算并执行任务 |
| SDK-CASE-028 | 验证思考展示配置透传和原生响应处理 |
| SDK-CASE-029 | 配置根会话并观察子 Agent 的实际继承情况 |
| SDK-CASE-058 | 验证 ProcessEnv 覆盖及每次附着的进程范围 |
| SDK-CASE-059 | 验证 ShellEnv 覆盖及其 Shell 作用域 |
| SDK-CASE-060 | 通过附加目录读取工作目录之外的夹具内容 |
| SDK-CASE-061 | 验证 Prompt 追踪上下文的单次请求传播 |

### SDK-US-007

- 用户目标。中断执行并关闭会话或连接。
- 主类型。`lifecycle`。
- 包含。执行中断及终态、Session 关闭、Core 停止和资源释放。远端断连、归档和取消归档。
- 不包含。会话历史读取和回放。普通恢复后继续对话。

**Case 列表（能力）**

| Case ID | 完整流程 |
|---|---|
| SDK-CASE-032 | 关闭远端连接并保持远端服务可用 |
| SDK-CASE-056 | 验证 Archive 和 Unarchive 的回执及原生归档状态 |

### SDK-US-008

- 用户目标。独立发现并读取已有会话及子 Agent 保存内容。
- 主类型。`history`。
- 包含。会话独立发现、元数据、主会话消息和已保存的子 Agent 内容。原生分页或切片、历史回放完成与实时事件交接。
- 不包含。普通恢复后的新输入与结果。子 Agent 的实时执行和详细事件交付。

**Case 列表（能力）**

| Case ID | 完整流程 |
|---|---|
| SDK-CASE-033 | 独立发现会话并读取元数据 |
| SDK-CASE-034 | 独立发现并读取保存的子 Agent 内容 |
| SDK-CASE-035 | 发现当前 Session 观察前已有的子 Agent |
| SDK-CASE-036 | 按原生分页或切片浏览保存的记录与内容 |
| SDK-CASE-051 | 验证历史回放完成事件和同一事件流的实时交接 |

<a id="stories-共同边界"></a>

### 共同边界

仿真测试必须使用原生真实交互证据。未触发的工具、审批、问答或子 Agent 行为保持未触发，不用伪造事件或循环重试凑齐通过。审批拒绝和主动中断是实际用户操作，可以成为仿真流程。

原生 Session、事件交付和历史查询的实现合同由各 SDK 自己维护。原生差异见
[适配说明](#用户故事的原生适配说明)，SDK 专项测试不因此成为新的 story 或 case。

真实录制、官方 SDK 验证和消费方仿真分别报告，不能跨证据层抵扣。默认质量检查离线运行；测试工具所用的合成进程不是仿真录制证据。

## 验证 case

旧场景定义 61 个 case，其中 18 个带旧准入层级，43 个带旧能力层级。命令取消新增 `SDK-CASE-062` 作为 Codex 的独立场景。当前发布要求由行为准入清单确定。
每个 case 的 `category` 取八类之一，可以是 `prompt`、`config`、`tools`、`approval`、`elicitation`、`subagent`、`history` 或 `lifecycle`。
用目录内的 `index.json` 找到对应的 story 文件，再按 case ID 查找。

固定录制门禁对每个 provider 运行同一套 18 项准入检查。准入 case 须有通过官方验证并采用的精确材料。当前 Go SDK 还须通过公共接口的业务断言、严格回放、完整消费和清理检查。准入项处于 `planned`、`unsupported`、未验证或失败状态时，门禁失败。缺失 provider binding 属于目录错误。

固定录制报告逐项列出准入阻塞。能力 case 的结果用于说明各 provider 的覆盖范围。只有 `live-selected-path` 的能力通过上述材料和回放检查后，报告才将它列为 `supported`。其余结果分别记录为 `planned`、`unsupported`、`unverified` 或 `failed`。

绑定的 `live-selected-path` 表示已有公开或原生执行路径。官方录制流程的实现状态见 `implementation`。已验证的能力需要精确材料、官方验证、采用及 SDK 业务断言。原生能力还受实际 CLI/SDK 版本影响。录制冻结版本、配置、原生数据及流程结果；回放只能断言捕获材料实际支持的行为。

### 准入清单

按 case 的 `category` 分组。`elicitation` 和 `subagent` 当前没有准入 case。

#### prompt

| Case ID | Story ID | 完整流程 |
|---|---|---|
| SDK-CASE-001 | SDK-US-001 | 连续提交文本输入并在结果后继续观察 |
| SDK-CASE-005 | SDK-US-001 | 执行期间将第二条文本完整写到原生连接 |

#### config

| Case ID | Story ID | 完整流程 |
|---|---|---|
| SDK-CASE-021 | SDK-US-006 | 创建会话时选择模型并执行任务 |
| SDK-CASE-022 | SDK-US-006 | 首次输入前修改模型并核对确认、生效顺序与可观察配置 |
| SDK-CASE-023 | SDK-US-006 | 两次执行之间修改模型并继续输入 |
| SDK-CASE-027 | SDK-US-006 | 独立报告创建时选择和运行时切换原生 effort |
| SDK-CASE-045 | SDK-US-006 | 分别验证 Open 和 Resume 的追加系统指令 |

#### tools

| Case ID | Story ID | 完整流程 |
|---|---|---|
| SDK-CASE-006 | SDK-US-002 | 观察文件工具的执行与任务完成 |
| SDK-CASE-046 | SDK-US-002 | 执行外部 stdio MCP 工具 |
| SDK-CASE-047 | SDK-US-002 | 执行外部 Streamable HTTP MCP 工具 |

#### approval

| Case ID | Story ID | 完整流程 |
|---|---|---|
| SDK-CASE-008 | SDK-US-003 | 拒绝文件写入审批并观察后续结果 |
| SDK-CASE-009 | SDK-US-003 | 批准文件写入审批并观察后续结果 |
| SDK-CASE-010 | SDK-US-003 | 批准命令审批并观察后续结果 |
| SDK-CASE-011 | SDK-US-003 | 拒绝命令审批并观察后续结果 |

#### history

| Case ID | Story ID | 完整流程 |
|---|---|---|
| SDK-CASE-043 | SDK-US-008 | 按原生顺序读取已保存的主会话消息 |

#### lifecycle

| Case ID | Story ID | 完整流程 |
|---|---|---|
| SDK-CASE-044 | SDK-US-001 | 按原会话 ID 恢复并继续对话。[跨类型例外](#sdk-us-001) |
| SDK-CASE-030 | SDK-US-007 | 在执行进度后中断并读取确认及终态 |
| SDK-CASE-031 | SDK-US-007 | 关闭 Session、停止 Core 并核对资源释放 |

用固定录制报告中的 `admission.blockers` 查看当前缺口。

## 流程语义

### 证据与通过条件

每个 case 的通过只覆盖下表声明的目标。提交成功、原生接受、实际执行和业务目标达成分别取证；
最终文本正常或协议回放成功不能代替目标断言。原生拒绝只有在目标明确允许观察拒绝时才可构成
通过；不能以“保留了拒绝”证明已实现图片理解、模型切换或思考配置。

配置证据区分请求值、原生接受回执、实际观察值及生效范围。配置接口正确传递原生参数与配置
实际影响任务是两个结论：没有观察值时可报告已接受，但不能声称已生效。原生接口没有读取能力
时如实记录该限制，不从任务文本、耗时、token 数量或模型自述反推配置。
下表要求实际生效证据的目标缺少证据时为 unverified；驱动无法执行时为 blocked，
已知原生没有该能力时为 unsupported。必需目标的这些状态均不豁免门禁。

以下是验收目标，不是对现有样本的通过声明。合同澄清后，旧报告不能自动证明新增或收紧的断言；
原始报告与录制保持不变，证据复核结果单独写入验证状态。

### 输入、工具、审批与问答

| Case | 验证目标与通过边界 | 不包含的承诺 |
|---|---|---|
| 001 | 同一会话完成两次文本输入；第一次结果后观察入口仍可用，第二次有对应事件与结果。 | 不要求两次输入之间有新事件，不要求 idle 晚于结果。提交回执不算执行结果。 |
| 002～003 | 分别发送原生图片和文档，核对回复包含只能从相应内容获得的值。 | 文件路径或提示词中的预置答案。 |
| 004 | 在同一次原生输入中保留文本和图片块。核对同一执行的回复遵循文本指令，并包含只能从图片获得的值。 | 含文档的混合输入见 `050`。 |
| 005 | 观察真实执行进度后，检查第二条非空文本与会话身份是否完整写到原生连接。写入失败须对调用方可见。 | 原生接受、`applied_*`、调度结果及第二条输入的执行结果。 |
| 006 | 观察实际文件工具调用、工具结果及整个任务的执行结果。 | 工具调用出现或工具结束不等于任务完成。 |
| 007 | 应用收到实际原生工具请求，按原请求返回结果，任务继续并完成。 | 普通内置工具事件不替代应用工具请求；历史记录不授予回答权。 |
| 008～011 | 分别实际收到文件／命令审批，通过原始有效句柄批准或拒绝；观察决策对应的后续行为及执行结果。拒绝后任务可报告无法完成。 | 自动批准、模型自行放弃和协议 Reject 不代替用户决策；拒绝不要求整个任务仍业务成功。 |
| 012 | 审批保持未回答时，既能收到独立的原生事件，又能发出控制操作并收到关联回执；随后回答审批并观察结束。 | 仅本地读取循环可运行、仅有一项证据、回答后才收到回执都不够。无审批或原生没有产生所需事件时不能算通过。 |
| 013～015 | 分别收到原生单选、自由文本、多题请求；按原生题目标识完整回答，观察任务继续及结果。 | 提示词中的问句或模型直接输出的问题文本不替代原生请求；多题不是多次独立单题。 |
| 039～040 | 使用原始请求批准 MCP 工具调用，核对相应工具结果。子 Thread 场景还须确认请求属于该子 Thread。 | 仅有根 Thread 的审批不能证明子 Thread 的回答权限。 |
| 041 | 分别报告本轮授予、本会话授予和拒绝。每一项记录原请求 ID、授予范围及处理结果。 | 跨轮执行权限效果。 |
| 042 | 对独立表单请求分别回答接受、拒绝和取消。核对原请求 ID、接受时符合 schema 的表单值，以及对应的 MCP 工具结果。 | URL elicitation 见 `049`。 |
| 048 | 在执行中追加输入并核对 SDK 可见的发送回执及原生接纳或调度证据。 | 完整写出的准入证据见 `005`。 |
| 049 | 对独立 URL 请求分别回答接受、拒绝和取消。核对原请求 ID、受控 URL、对应的 MCP 工具结果及根任务结果。 | 打开 URL 或验证外部授权。 |
| 050 | 在同一次原生输入中提交文本、图片及内嵌文档，核对同一执行的回复遵循文本指令并读取图片与文档值。 | 文本与图片的验收见 `004`。 |

统一接口的 Claude `DynamicTools` 验收使用受控对端验证 `Open`、claim、`Resume`、`ResumeWithReplay` 的发现和实时调用。对端核对启动清单、原生请求 ID、JSON-RPC ID、工具结果和后续 turn 事件。历史、通知和未知工具的执行次数为零。另核对原生取消、重复请求、并行会话的同名工具、关闭后丢弃迟到结果，以及外部 MCP 同名冲突。Pi 在原生创建或恢复前拒绝非空注册。Claude 的固定录制检验 `SDK-CASE-007` 的原生交互，统一接口的合成场景单独报告。

统一接口的 Codex `DynamicTools` 验收使用受控原生对端核对 `thread/start.dynamicTools` 的命名空间、反向请求 ID、结果与同一 turn 的后续事件。验证冷恢复、已加载 thread 再附着和 `ResumeWithReplay`。历史、普通通知、无归属请求和未绑定工具的 handler 执行次数为零。验证重复请求、原生取消、关闭后的迟到结果，以及同一连接上两个 thread 的同名工具。分别检查 stdio、已有流和 WebSocket 的 `initialize` 默认值与显式关闭。关闭实验 API 后，非空注册在 `thread/start` 或 `thread/resume` 前返回 `unsupported`。固定的 Codex `SDK-CASE-007` 继续检验原生反向交互，统一接口的合成场景单独报告。

### 子 Agent 与详细交付

| Case | 验证目标与通过边界 | 不包含的承诺 |
|---|---|---|
| 016 | 实际创建直接子 Agent，观察原生身份、已确认父子关系、输出与完成。 | 工具调用 ID、路径或模型文本提及的名字不自动成为子 Agent 身份。 |
| 017 | 实际产生至少两级委派，证实根 → 子 → 孙的两条父边，并保留相应输出与结果。 | 扁平子列表或根据显示路径推测层级不算嵌套关系证据。 |
| 018 | 至少两个子 Agent 的原生活动区间重叠，输出及完成分别归属到正确子身份。 | 依次运行两个子任务不算并行；无原生顺序／时间证据时不能推断重叠。 |
| 019 | 根执行结果之后仍观察到已确认后台子 Agent 的活动，并观察其最终结果。 | 根结果不表示 Session 已关闭或全部子任务已停止；不要求子任务脱离 Session／进程无限存活。 |
| 020 | 在 Open 前选择 preserve 或 suppress，分别用同一材料验证交付差异；suppress 至少隐藏一条白名单允许的子详情，保留其余事件的顺序与内容。 | 不是动态开关、原生输出关闭、历史删除或成本控制。不保证省略所有文本／思考；过滤范围只由 SDK 的子详细事件合同决定。 |

020 的过滤必须在子归属确认后进行。身份及关系事实、生命周期、终态、父工具结果、工具请求、
审批／问答权限、未知字段和混合内容遵循子详细合同中的保护规则，不能因“来自子 Agent”
就整体丢弃。历史读取和原始录制不受该策略影响。默认 preserve；策略在当前 Session 创建时
固定，不递归修改原生子配置。异常形状、错误策略、隔离与竞态由组件或组件集成测试覆盖。

### 模型与思考配置

| Case | 验证目标与通过边界 | 不包含的承诺 |
|---|---|---|
| 021 | 创建时明确选择模型，核对实际请求及原生返回／观察的模型身份，随后执行任务。 | 使用默认值或模型在文本中自报身份不代替显式选择证据。 |
| 022 | 首次输入前从已知模型 A 请求切换到不同模型 B；记录确认、输入顺序和可观察的生效范围。要声明切换生效，须有 B 的原生观察证据。 | 重设为同一模型只证明配置请求；空 ack 不证明切换生效。 |
| 023 | 第一次执行结束后从模型 A 改为不同模型 B，再提交第二次输入；核对第二次执行可观察的配置。 | 不要求重写第一次结果，也不把主会话配置自动推广到子 Agent。 |
| 024 | 当前执行仍活动时发送不同模型的配置请求；接受时记录可观察的生效范围，拒绝时记录原生原因；保留当前执行终态。 | 不保证正在执行的请求立即换模型，不自动中断、等待空闲、重建或重试。该 case 验证执行期配置处理；成功切换及后续输入使用新模型须由 022／023 证明。 |
| 025 | 创建时选择独立的原生思考模式，例如 Claude 的 enabled／adaptive／disabled；核对启动参数与对应原生配置证据。Claude enabled 携带预算时使用原生 --max-thinking-tokens 编码，须记录该映射。 | effort 或展示设置不替代模式；预算仅在原生明确将其作为模式编码时可作选择证据，不证明预算生效。没有独立模式的 agent type 报 unsupported；不要求会话创建后动态切换模式。 |
| 026 | 请求修改原生思考 token 预算，记录数值、回执及实际可观察的作用范围。只有范围得到证实时才能声明预算目标通过。 | 不将 effort 转换为 token 数，不把 ack、输出长度或耗时当作硬预算生效证明。原生已废弃预算不构成硬上限承诺。 |
| 027 | 创建时显式选择原生 effort A 并执行任务，首次结果后请求修改为不同 effort B，再提交第二次输入并观察结果；分阶段核对确切原生请求、接受与观察证据及生效范围。Claude 创建时使用 `--effort`；运行时先以 `get_settings` 核对 `applied.effort` 与 `applied.ultracode`，再发送同时携带 `effortLevel` 和按 SDK 规则计算的 `ultracode` 的 `apply_flag_settings`，随后提交第二次输入。Codex 创建时使用 `thread/start` 的原生配置字段，运行时使用 `thread/settings/update`，并以后续 `thread/settings/updated` 作为观察证据。 | 不统一各 agent type 的档位，不映射为模式或预算，不保证增加思考 token、提高质量或固定耗时。Claude 的第二次 `get_settings` 不属于当前 SDK 顺序，更新回执不冒充更新后的观察值；不保证当前执行立即切换，也不把后续文本自报或任务输出当作 effort 生效证明。 |
| 028 | 验证 Codex summary／Claude thinking_display 的原生字段和值透传、请求关联成功响应处理及后续执行完成；原生拒绝须按错误返回，不得伪装成接受。实际展示效果可作补充观察，不作为门禁条件。 | 隐藏展示不表示关闭推理，不保证节省推理成本；Codex summary 与 Claude display 不强行统一为相同内容。 |
| 029 | 当前流程仅验证模型：根会话明确设置模型后委派子任务，比较根请求、根观察值及子创建／运行时的原生模型事实，并记录来源与作用范围。 | 不证明思考模式、effort、预算或展示继承，不预设父子模型必须相同。原生明确给出默认或覆盖值可作为观察结论；子配置未暴露时保持未知，不能从主结果或 ack 推断已继承。 |

025 的独立模式与 027 的 effort 是不同目标。Codex 025 只有
model_reasoning_effort 证据，不能作为独立模式通过；保留材料并更正验证状态。
027 分别报告创建时选择和运行时切换。两项各自记录请求值、原生接受、可见配置及该轮结果。Claude 的运行时更新沿用当前 SDK
的预检顺序：先读取完整状态，再发送带 `effortLevel` 与 `ultracode` 的更新；预检值
属于更新前状态，更新回执属于接受证据，二者都不能冒充更新后的目标值。更新后没有
原生观察值时保持 unverified，不把创建参数当成动态能力，也不把
`set_max_thinking_tokens` 当作 effort。

### 中断、关闭与独立查询

| Case | 验证目标与通过边界 | 不包含的承诺 |
|---|---|---|
| 030 | 实际执行进度后发送中断，保留原生确认及执行终态，并区分正常完成先于中断的竞争结果。 | 仅请求写入成功不证明中断发生；已正常结束的执行不能充当成功中断证据。精确竞态由专项测试覆盖。 |
| 031 | 关闭 Session 后核对交互结束及会话自有资源释放。调用 Core Stop 后核对 Core 自有资源释放。重复 Stop 返回同一释放结果，资源只释放一次。随后的 Start、Open 和 Resume 均须拒绝。 | 普通任务结果和关闭其他 Session。 |
| 032 | 关闭远端连接，确认本连接结束，并通过独立连接或健康检查证实同一远端服务仍可用。 | 本地 stdio 进程退出不替代远端断连；不自动重连或恢复旧请求句柄。 |
| 033 | 产生保存记录并结束交互后，在显式存储范围中独立发现会话。按发现的 ID 读取并核对元数据。 | 主历史正文读取见 043。 |
| 034 | 产生并保存真实子 Agent；独立列举其身份并读取子内容，保留父子关联及原生顺序。 | 主会话中的子输出摘要不等于子历史；查询不授予 live 输入或回答权限。 |
| 035 | 在本 case 的一次 official record 中，通过官方 SDK 和真实 Agent 创建一个父会话及一个子 Agent；确认子完成、父子历史保存且 setup 观察结束后，在同一父会话上建立新的正式观察入口，通过发现接口列出已有子身份及已证实关系。setup 与正式观察使用同一 execution 的独立连接，正式观察零输入。自身材料保存 setup 原字节、身份、哈希与阶段因果证据；prepare 离线，verify/mock 只消费本 case 的材料。 | 不依赖 034 或外部种子，不在正式观察连接创建子 Agent，不把 setup 创建事件当作发现结果；不回补未观察过的实时事件，不从缓存猜测成员，不替代 034 的保存内容读取。 |
| 036 | 使用原生 cursor 或 offset/limit 等切片连续读取至少两个窗口，按原生顺序与边界核对内容；保留结束标志或原生可判定的结束条件。 | 不伪造 cursor、total 或原子快照，不要求每个 agent type 同时具备分页与切片；本地把一次全量结果分段不算原生分页。 |
| 037 | 完成一次查询后，通过原生 context-only 接口注入随机事实；经过无模型调用的控制屏障，再显式查询并核对精确事实。原始帧须证明注入未启动额外执行或 assistant 输出。 | Codex 使用 `thread/inject_items`、`threadId/items` 和 Responses API message/input_text，要求空对象回执；Claude 使用 `user.shouldQuery=false`，后续查询显式为 true。完整写入不是模型消费回执。 |
| 038 | 在实际执行进度后注入随机事实，保留原生接受、拒绝和消费顺序；结束当前执行后独立查询事实。 | 不保证当前执行消费；当前输出未包含事实与后续查询可读取分别报告，不替换为普通 prompt、steer 或重试。 |

### 主历史、普通恢复、追加指令和外部 MCP

| Case | 验证目标与通过边界 | 不包含的承诺 |
|---|---|---|
| 043 | 保存两轮主会话历史并结束交互。使用原 Session ID 通过 SDK 公共历史入口读取消息，核对用户消息与助手回复的角色、内容和原生顺序。读取阶段保持零输入和零模型执行。 | 会话发现、元数据、分页、cursor、子 Agent 历史、`ResumeWithReplay` 历史完成事件。 |
| 044 | 关闭 Session 后使用原 ID 调用普通 `Resume`。核对同一原生 ID，再提交一轮输入并验证回复延续先前会话的上下文。 | 回放历史、恢复旧工作或旧请求的回答权。 |
| 045 | 在 `Open` 和 `Resume` 各提供一条不同的 `AdditionalSystemPrompt`。分别核对原生配置及任务结果是否体现对应指令。 | 跨恢复自动保留旧指令。 |
| 046 | 通过 `OpenOptions.MCPServers` 配置 stdio 服务。核对实际工具调用、匹配的工具结果及整个任务的结果。 | 仅解析配置或打开会话、其他传输的工具结果。 |
| 047 | 通过 `OpenOptions.MCPServers` 配置 Streamable HTTP 服务。核对实际工具调用、匹配的工具结果及整个任务的结果。 | 仅解析配置或打开会话、stdio 工具结果。 |

用冻结计划验证旧录制。按现行合同复核时，用当期证据逐项得出结论。保留原始材料和报告。

- `005` 从原生帧复核执行期间的完整发送。`048` 独立验证发送回执与原生接纳或调度。
- `031` 从当期执行复核 Session Close、Core Stop、释放次数和停止后的拒绝结果。
- `033` 从保存记录复核发现和元数据。`043` 独立验证主消息顺序和读取阶段的零模型执行。
- `042` 从原请求和答复复核三种表单决定。`049` 独立验证三种 URL 决定。
- `004` 从同一次执行复核文本和图片及其回复。`050` 独立验证含文档组合。
- `027` 分别报告创建时选择和运行时切换。`041` 分别报告本轮授予、本会话授予和拒绝。

## 待实现与不支持

provider 绑定的 `planned` 表示该 case 尚无完整的公开执行路径。`unsupported` 表示已知原生能力不支持。
准入 case 须通过固定录制门禁。能力 case 的状态随该 provider 的路径和证据报告。

每个 agent type 的适用能力和当前驱动状态由录制目录显式声明。查询、配置和子 Agent 能力必须依据原生接口及实际执行证据，不从普通任务结果推断。

协议容错、审批句柄失效、未知字段、背压、取消竞态、安全与存储损坏等专项行为仍遵循 SDK 合同，由代码集成测试覆盖；它们不增加仿真 case 或填补实录证据缺口。

<a id="native-用户故事的原生适配说明"></a>

## 用户故事的原生适配说明

下表补充 Codex 与 Claude 的原生差异，SDK-US 列省略共同前缀。Pi 的 RPC 能力、扩展使用和限制见 [Pi 原生协议](../modules/pi/native-protocol.md)。

原生不支持、条件未触发、尚未实现和缺证据分别报告。共同目录中存在目标不代表每个
原生版本支持它；原生参数或接入范围的拒绝须明确记录。调用和适配边界见[原生 Session](../modules/client/session.md)、[统一 Agent](../modules/agent/design.md) 和[历史查询](../modules/client/history-query.md)。

| 原生适配主题 | 对应 SDK-US | 原生协议与参数说明 |
|---|---|---|
| Codex 请求与审批 | 002、003、004 | item/tool/call 的工具结果不算 command/file/permissions 审批；审批保留 decision 及 scope/policy/network 扩展；requestUserInput 按 question ID 回答。只有原始有效请求有回答权；协议 Reject 不冒充用户 Deny。 |
| Codex 输入与配置 | 001、006 | turn/start 与 steer/排队操作分开；执行期 start 的接受或拒绝保留，不自行 steer/重试。创建 model/config 与动态 thread settings 分开；experimental 拒绝、空 ack 与后续 observed settings 分开，不推断当前 turn 或子任务生效。 |
| Codex 查询与恢复 | 008 | list/read/turns/items 保留 typed optional、unknown、opaque cursor、summary/full、有效空和原生不支持；local app-server 与 remote server storage 范围不同。元数据查询不恢复或订阅，显式 resume 不能伪装成纯查询；保存 items 不是完整事件日志。 |
| Codex 连接与资源 | 007 | stdio 只终止自有进程；WS/WSS Close 不停止远端服务。保留 TLS、Origin、认证及错误隐私边界，不自动重连或恢复旧句柄。慢消费、失联、排空与清理分别可观察，公开 WSS 的部署验证须单独提供证据。 |
| Codex 子详细交付 | 005 | SessionOptions.ChildDetailPolicy 默认 preserve，suppress 仅封闭方法白名单；低层 ResumeThread 不接受该策略。保留 Raw、父工具结果、审批原权限、关系及 terminal，unknown/mixed 整帧保留。 |
| Claude 输入与回执 | 001、002 | stream-json 完整本地写入不表示模型接受/执行；priority/shouldQuery 保留原生含义，不添加 scheduler、steer 或通用 Turn。control_response 按原 request_id 关联；取消写入的 NotSent/OutcomeUnknown 不互换或重发。 |
| Claude 权限与问答 | 003、004 | 仅实际 can_use_tool 创建权限；AskUserQuestion 使用完整题文键，通过 UpdatedInput 保留 questions 和 unknown；普通 tool_use、tool_result、输入与历史均不授予回答权。多选统一 form 可接受字符串数组，adapter 写回原生前以 `", "` 连接为字符串；原生数组答案未验证并在本地拒绝。自动批准路径不保证发请求，延迟时可继续 Receive，撤销/终止/已答后不再授予权限。 |
| Claude 结果与后台状态 | 002、005 | 检查 result.is_error 和原生错误字段，不能只看 subtype:success；后续 idle、initialize 接受和请求转发选项均不证明模型或工具成功；root result 不证明子任务已停止。 |
| Claude 思考配置 | 006 | 创建 thinking enabled/adaptive/disabled 与动态 max_thinking_tokens/display 分开；省略、null-clear 和 0 分开。创建 `--effort` 与运行时 `apply_flag_settings.effortLevel` 分开；effort 不映射成 budget，ack 不作 observed 或子继承证明，`get_settings` 有效值只证明配置观察，不证明单次执行使用；原生 deprecated budget 不保证硬 token 上限。 |
| Claude 主历史与发现 | 008 | 独立查询要求 ConfigDir，不隐式读取 HOME；metadata 的 head/tail 采样与完整可见消息链分开，保留压缩及并行 tool-result 恢复规则与 unknown。offset/limit 是内容切片，不伪造 cursor、total、原子快照或 running；Session.ListSubagents 的本地子记录发现不等于独立子历史。 |
| Claude 子详细交付 | 005 | Options/SessionOptions.ChildDetailPolicy 包括显式 ResumeID，initialize 仍 forwardSubagentText:true；仅已确认 task/tool alias 的纯详细形状可过滤，mixed/unknown/system/结果/权限保留。 |
| Claude 独立子历史 | 008 | 显式 ConfigDir、父 UUID 与安全非 UUID agentID，独立 list/get；nested 布局、sidecar unknown、子 parentUuid 链、可见切片、资源/一致性/错误及 stricter-than-upstream 边界均明确。不用主链恢复，不建立 live 权限。 |
