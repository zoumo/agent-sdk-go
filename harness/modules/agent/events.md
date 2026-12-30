---
type: Contract
title: 统一实时事件
description: 定义单 Session 实时流的交付、终止、事件身份、内容与工具语义。
status: stable
sources:
  - id: core
    resource: /modules/agent/core.tsp
    title: Core 与 Session 接口和回执
generated: { by: "codex/gpt-6", at: "2026-12-30T04:36:56Z" }
---

# 统一实时事件

每个 Session 通过唯一事件流交付原生观察。调用方从同一条流接收事件，按事件类型解释其 payload，按业务标识关联消息增量、完整内容和工具结果。[事件信封与各 payload 的 TypeSpec](events.tsp) · [内容与交互类型](values.tsp) · [各事件与内容块的完整示例](event-examples.tsp)

## 事件流与统一事件

`Events` 成功取流后，唯一消费者串行调用 `Next`。重复取流返回错误。取流本身不启动工作。每个 Session 的已接纳实时事件存入独立的内存 FIFO，包括首次取流前的早期事件。不设积压条数或累计字节上限。核验身份所需的未归属输入暂存、单帧和历史读取限制不属于实时积压。普通实时流取消一次读取仅结束当次等待。宿主负责及时读取、隔离耗时处理，并监控慢消费导致的内存增长。[Session 与流接口](core.tsp) · [ADR 0015](../../adr/0015-unbounded-live-event-fifo.md)

下图以 Codex 和 Claude 为例，展示先取流、先输入，以及连接终止后重新附着时，调用方应从哪个 Session 读取事件。

![Session 取流时序：首次取流交付早到事件，原生连接终止后从恢复得到的新 Session 取流](assets/session-events-sequence.svg)

### 共享会话的实时观察

原生服务支持多客户端共享同一 Session 时，当前附着收到的有效实时事件按所属 Session 交付。以 Codex 为例，客户端 A 和 B 附着到同一 app-server 的同一主 thread。B 提交输入后，A 的统一事件流应能观察此前未知的 Turn，即使 A 从未提交输入，或已经观察到 `idle`。关闭[原生事件](#原生事件)投影后仍须交付对应的统一事件。

仅凭 Turn ID 陌生、缺少本地提交或前台空闲，无法判定通知过期。其他 thread 的事件不得混入主工作，旧附着的迟到通知和已确认过期的事件不得重启工作。仅凭新 Turn 的出现无法将它关联到结果未知的本地输入，也不能单凭可见的 ID 发起中断或回答审批。[输入回执](design.md#回执) · [中断回执](design.md#中断回执) · [交互与回答权限](design.md#交互与回答权限)

验收覆盖两种初始状态。第一种，A 从未提交输入。第二种，A 的 Turn X 开始后，thread 报告 `idle`。在两种情况下，B 都启动新 Turn Y，A 按以下顺序观察同一条流。

1. Y 的消息增量先到，A 立即读到统一内容增量。此时尚无 Y 开始的证据。
2. Y 的 `turn/started` 到达，A 观察到 Y 活跃。在有 X 的场景中，X 迟到的 `turn/completed` 只结算 X，前台仍为 Y。
3. Y 的 `turn/completed` 到达，A 读到 Y 的终态。全程无需 A 追加输入。

### 用户观察与规范投影

`user.message` 只来自原生观察。适配器须在关闭原文交付时仍保留投影需要的来源、发生坐标、用途和可证的关联。`input.submitted` 仅由结构化提交返回。需要规范用户消息的调用方将这两路分别交给 [ProjectUser](design.md#用户消息归并)，按规范键应用返回的 `DialogueUser` 或修订。`Next` 不重复交付本地事实或规范视图。非用户事件按原路处理。[^core]

Claude 保留历史中一个 UUID 可有多个文本块。原生投影仍逐块交付，各有独立条目标识。调用方必须在序列化、裁剪元数据或跨进程传输之前，直接用 `Next` 返回的 Go 事件调用 `ProjectUser`，随后持久化规范行。每块的规范投影都包含该记录完整、有序的可交付文本，重复块保留，缩短修订不保留旧尾块。

记录级正文仅在内存中共享。`_meta.claude.userRecord` 序列化时只保留 `textBlocks` 计数。保留该标记但丢失记录对象时，投影返回 `invalid_argument / missing_user_record` 和空结果。不能用反序列化后的单块或去掉标记的残块覆盖整行。显式回放的 `replay.native` 仍按回放合同保留原始记录。

### 补读与实时交界

[ResumeWithCoverage](design.md#按原生锚点补读) 先缓冲新附着的实时观察，按原生正序交付核实过的主线历史，再按接收顺序交付缓冲和后续实时事件。按可信来源和发生键核对重叠，重复事实不新增条目，完整内容或影响规范投影的可信关联有变化时保留同键修订。旧工作和审批不取得执行或回答资格。

该入口使用普通 `EventStream`。历史来源通过元数据区分，覆盖结论由 `Coverage()` 返回，不发送 `session.replay_completed`。已附着但补读不能证明连续时，沿用 `session.error`，原因 `history_coverage_gap`。调用方保留已有观察和缺口，随后收到实时事件也不能消除未核实范围。[^core]

[^core]: [用户观察、结构化提交和覆盖报告](core.tsp)。

### 历史回放流

对 `ResumeWithReplay` 返回的 Session，首次 `Next` 开始读取已核实的历史。唯一消费者按以下顺序读同一个流。

1. 零条或多条历史内容事件。每条事件带 SDK 分配的 UUID 和 `replay` 来源。来源保留原生记录 ID、可用的父记录 ID 和原始 JSON。一个原生记录可以产生多个事件。原生时间可用时优先使用，并在 `_meta.timeSource` 标明依据。缺少原生时间时使用回放观察时间，标为 `import_observation`。
2. 一个 `session.replay_completed`。`payload.verification` 和 `payload.meta` 说明读取如何到达已选范围的末尾，空历史也有完成事件。
3. 当前附着的实时事件。回放期间先到的实时事件按原身份和原顺序保留，不设条数或累计字节上限。

历史内容复用完整的 user message、agent message、thinking、tool call 和 tool result。工具结果区分缺失、显式 null 和已提供值。纯控制记录可作为读取证据。旧状态、审批和工具调用没有当前执行或回答权限。[显式回放事件声明](events.tsp)

完成事件之前，原生读取或转换错误、实时事件编码或交接失败、读取取消、显式关闭、主动丢弃和实时观察结束都会终止该流。`Next` 反复返回首个终止错误。此前已交付的历史仍有效。失败时丢弃暂存实时事件，调用方负责关闭 Session。收到完成事件后，`Next` 恢复普通实时流的等待和取消语义。

### Codex 历史补偿和实时合并

远程 Codex 的每个 Session 在进程内保留主 thread 当前和前一个 Turn ID、当前 Turn 已交付给统一流的完整条目及其最近一次 payload 摘要。原生收到通知或读到一页历史不能单独证明交接成功。实时预览可定位 Turn，不能替代完整消息、思考或工具结果。只有成功交付或核对完该 Turn 后才推进断点。子 thread 有独立来源，不能改变主断点。

按[恢复历史边界](../codex/native-protocol.md#恢复历史边界)降序定位后，以 Turn 时间正序、Turn 内原生 Item 顺序补偿。

| 定位结果 | 补偿范围 |
| --- | --- |
| 当前 Turn 存在 | 补齐当前 Turn 缺少或内容变化的完整事实，随后交付更新的 Turn。 |
| 只有前一个 Turn | 排除前一个及更早的 Turn。例如原断点为 T2、T3，保留 T1、T2、T4、T5 时从 T4 开始。 |
| 两者都不存在或没有断点 | 仍核对身份、权限和当前工作，直接从本次附着的实时观察继续。 |

补偿与实时重叠时，逐条比较[条目身份](#事件信封)和最近交付的完整 payload。相同内容可以跳过，状态、输入、输出或正文有变化时交付整条更正；正文相同但晚到的非空 `clientId` 等可信关联影响规范投影时，须按同键修订交付，缺少关联的相同观察不能撤回已交付关联。时间、交付身份与不改变投影的来源元数据不参与比较。工具调用与结果各自核对。因重叠省略的实时业务事实仍交付本次接收的原文。检查点使用批内首个有效业务事件，独立原生事件不参与。`_meta.codex.method` 记录 `thread/resume` 或 `thread/turns/list`，补偿记录没有实时 `native`。每次交付有独立的 `eventId`。历史内容沿用实时业务事件，不设置 `replay`，不插入完成标记，不执行工具、不产生回答权。进行中的工具只补调用。进行中 Turn 的消息和思考缺少完成时间时可能仍在生成，等待完整通知。

候选附着在 Resume 响应前即按 Session 和连接代次独立暂存实时事件，不设条数或字节上限。慢分页叠加高输出会增加内存峰值。先交付历史，再按接收顺序读取实时队列，并核对暂存期间重叠的完整事实。关闭、取消、候选失败或再断线时释放未交接的候选队列与核对数据，保留统一流已接纳的前缀供排空。已交接的附着沿正常关闭规则排空。显式回放仍遵循[历史回放流](#历史回放流)限制。

暂存的 `item/completed` 属于已核对的补偿范围时，即使对应 Turn 已结束或另一个 Turn 正在运行，仍交付历史中缺少或内容变化的完整事实。较早 Turn 的补充内容不得回退断点或改变当前工作归属。

原生端可能没有保存断线期间的增量或完整 Item，历史也可能在读取时变化。允许缺口和少量重复，不保证恰好一次。断点不跨 SDK 进程保存。

### Session 附着、关闭与原因稳定性

[Codex Session 独立恢复](design.md#codex-session-独立恢复)期间保留原消费者和已接纳事件的顺序。流暂时没有事件时，`Next` 等待新事件或本次读取取消。替换附着不会产生 EOF、重新开放取流或增加恢复事件。旧请求沿用交互关闭事件结算，新请求使用新的回答引用。仅在 Session 终止时执行以下关闭步骤。

适配器从附着之初接收原生观察，直至观察结束。显式关闭开始后，新的取流请求失败。已开始交付实时事件的流继续排空已接纳事件。普通实时流若先自然结束，且此前没有显式关闭或取流，调用方仍可首次取流并排空已接纳事件。

决定不再消费时，调用方停止读取，检查流是否支持可选的 `DiscardableEventStream`，并调用 `Discard` 释放未读事件（包括回放期间暂存的实时事件）。此操作可重复调用，不关闭 Session，也不等待原生清理。返回后流不再接纳事件，新发起的 `Next` 不返回事件。与丢弃并发的读取若已取出事件，仍可返回该事件。未完成回放仍保留首个终止错误。

如在 Session 仍运行时丢弃，后续事件发布被拒可能使观察提前结束。`Discard` 不能代替 `Session.Close`。若已准备结束 Session，可先关闭再丢弃。要保留剩余事件时不调用 `Discard`，按普通关闭规则排空。

| 关闭阶段 | 调用者可观察的保证 |
| --- | --- |
| 封闭附着 | 停止接纳新操作，固定尚待结算的交互，只释放本 Session 拥有的原生资源。显式关闭与自然终止重合时只清理一次。 |
| 固定终止原因 | 等待原生观察结束，以首次观察终止给出的错误为准。若没有该错误，从最终原生状态确定原因。后续重复关闭不能覆盖已确定的原因。 |
| 结算与排空 | 按原生规则将待结算请求的关闭事件追加在先前已接纳的观察之后。此后流不再接纳新事件。读完正常结束的流得到结束标志；异常结束的流反复读取都得到同一错误。 |
| 解除资源归属 | 归还该附着对 Core 的占用后，`Session.Wait` 报告稳定终态。外部消费者尚未读完事件也能完成释放。普通实时流排空后，正常终止返回 EOF，异常终止返回与 `Wait` 相同的原因。 |

`Close` 重复调用返回同一原生清理结果。清理操作的结果、流的终止原因和 Agent 的工作结果分别报告。终止流不自动重连或补读历史。

### 事件信封

| 字段 | 含义 |
| --- | --- |
| `eventId` | 每次新交付独立分配随机 UUID，重试写入同一次交付时复用。消费者不能用它排序或分页。 |
| `sessionId` | 本次附着已确认的原生主 Session 身份。 |
| `time` | 优先使用原生观察时间。原生未提供时，由适配器在创建事件时赋予 UTC 时间。 |
| `itemId` | 消息、思考、工具调用及其分块使用的不透明条目标识。会话级事件不虚构条目。 |
| `type`、`payload` | 每个事件类型唯一对应一个 payload 分支。 |
| `_meta` | 可选 JSON 对象，承载已确认的原生来源、父子关系或诊断数据，须排除凭据及恢复材料。 |

`(sessionId, type, itemId)` 唯一确定一条记录。收到同一记录的新 `eventId` 时按交付顺序整条替换，不合并字段。每个分块拥有独立 `itemId`。类型单独参与判定，不编码进 ID。消费者不得解析 ID。业务标识可在不同来源或 Turn 重用，展示分组由客户端决定。只有当前 Session 的有效 `InteractionRef` 可用于回答。取舍见 [ADR 0008](../../adr/0008-event-identity.md)。

适配器将可证实的原生坐标放在 `_meta` 对应 Agent 的命名空间。实时、补偿与显式回放只有在证据充分时才共用条目。

| Agent | 完整条目的证据 |
| --- | --- |
| Codex | 主线程按 Turn 与原生 Item 的无歧义组合定位。子线程另含来源 thread。 |
| Claude | [response、block 和父级](../claude/item-identity.md)或工具调用 ID。历史缺少 block 坐标时按记录 UUID 和块序号隔离。实时用户聚合与历史逐块内容分开。 |
| Pi | 历史按 entry 定位，逐块交付时加入 block 序号。实时独立分配随机身份，重开不会复用计数。 |
| Antigravity | 仅在本次附着内为已关联的工具更新保留同一随机条目。无跨回放身份保证。 |

顶层 `native` 承载实时原文。`replay.native` 承载显式历史回放的来源。

同一 Session 按已接纳事件的原生接收顺序交付。不同 Session 没有共同的交付顺序。宿主转发时保留事件身份、时间和内容。宿主可将自己的信封字段作为 `Event<Envelope>` 的类型参数，一次扩展全部实时事件。应用资源名称、历史游标和持久化分类由宿主管理。

### 事件与 payload

正常完成的文本任务须在执行结束前交付完整的 `agent.message`。允许只交付最终消息。中间消息、分块和思考均可选。`user.message` 只投影原生用户消息。实时输入、Steer 与历史回放分别核实，发送回执不能证明回显。

Antigravity 在同一 Session 内按接收顺序保留最后一段 `agent_message_chunk` 的内容块。用量、命令、配置和会话信息更新保留该段的 `messageId`，思考、工具或用户内容切断该段。相邻分块都携带不同的原生 `messageId` 时开始新段；任一侧缺失时沿用当前段。只有该段从开始就能归属到已尝试写入的 Prompt，并且之后没有混入无法归属的分块，且确认已发送、无重叠歧义、收到匹配的成功 `end_turn` 时，才在 idle 前交付同一 SDK `messageId` 的完整消息。段内内容缺失、取消、异常断连或无原生完成依据时保留预览语义。

消息或思考的 `*_chunk` 携带需要追加的内容。完整事件可以直接到达，也可以按 `payload.messageId` 替换关联预览。流结束不能将残留预览升级为完整内容。Claude 还按原生 block 粒度区分同一 response 中的多条消息或思考。[Claude 实时条目](../claude/item-identity.md)

`session.state_update` 包含完整的 `SessionStatus`。前台 `state` 取 `idle`、`running`、`requires_action` 或 `unknown`。已知后台工作以 `background` 数组交付，未报告时为 `[]`。旧记录的 `state: null` 和缺失的 `background` 分别解码为 `unknown` 和 `[]`。`previousState` 是必填字符串，取值为 `idle`、`running`、`requires_action` 或 `unknown`。适配器无法确认前态时使用 `unknown`，此时消费者无法据此确认发生过状态转换。输入接纳、工具结果和已答复交互不能用作执行边界。消息增量仅在适配器能将其归属到当前主轮时可以证明已开始执行。信息、用量、可用命令或配置选项只有在原生观察能提供对应字段时才发布。请求与关闭事件关联到同一 `InteractionRef`，实际回答仍须由原 Session 校验。[交互与回答权限](design.md#交互与回答权限)

Antigravity 收到当前 Session、可唯一归属到当前主 Prompt 的首个真实思考、回复内容或工具调用时，先交付一次 `session.state_update(running)`，再交付同帧的内容事件。启用原生事件时，两者在同一批次共享原始帧。恢复和配置阶段按原生回复设定观察边界。历史、输入回显、命令、配置、用量、工具结果、终态以及其他 Session 的更新均不触发开始。ACP 分块不提供 Prompt ID，重叠或被中断的 Prompt 以及带无法确认归属的扩展帧不提供开始证据，SDK 不根据发送回执或后续结束反推开始。恢复回复之前收到带原生 `messageId` 的消息或思考分块时，SDK 记录原生帧的指纹。同一附着再次收到逐字节相同的帧时，SDK 保留原始来源，按历史预览身份交付分块，并从当前主轮的开始和完整消息中排除该分块。仅文本重复或仅 ID 重用不能识别重发。未携带 ID 的旧版分块仍按接收顺序判断归属。协议缺少独立的原生轮次坐标，无法区分逐字节相同的跨轮帧。

Codex 从 `thread/start`、显式或自动 `thread/resume` 的根线程快照初始化前台，后续由根 `thread/status/changed` 更新。`idle` 对应 `idle`，`active` 对应 `running`，带 `waitingOnApproval` 或 `waitingOnUserInput` 时对应 `requires_action`。断连、`notLoaded`、系统错误与未知状态对应 `unknown`。Turn 边界事件保留来源、结束原因和错误并携带当前快照。Turn、子线程和交互本身不改变根状态。自动恢复先处理暂存请求，响应后的新状态优先于恢复快照。没有通知重放时仍可从快照查询当前状态。

Codex 已知来源时在 `_meta.codex.sourceThreadId` 保留根或子线程 ID，已知父线程时另附 `parentThreadId`。来源缺失时不推断父级。迟到的完成只结算对应的原生请求。

后台工作集合变化时，适配器先提交快照，再以同一事件类型按序发布。仅后台变化时，前态和当前前台状态相同，事件省略 `stopReason` 和 `error`。查询和订阅并用时，消费者可收到积压快照，并用事件触发重新查询。来自实时原生帧的后台快照按同源批次交付，与同帧的工具结果共用一份原文。独立查询或恢复后对账生成的快照没有实时原文。前台状态与已知后台工作共用实时快照的决策见 [ADR 0010](../../adr/0010-session-status-snapshot.md)。

### 用量更新

`session.usage_update` 只携带发生更新的 `context`、`turn`、`totals` 块，至少一块存在。省略一块表示该事件未更新它，不表示清空或归零。三块不可互相推导。

`context` 是一次原生上下文观测。`observedAt` 是适配器取得样本或确认失效的时间。`available` 必须带非负 `usedTokens`，可选正数 `windowTokens`、`usedPercent` 和 `model`。没有窗口时省略 `windowTokens`，不能制造零或百分比。`unknown` 不携带读数，收到后作废先前快照。压缩可以让占用下降。

`turn` 是已结算且可归属到一个逻辑回合的前台用量。`turnId` 必须来自原生回合身份或适配器持有的稳定逻辑回合身份。同一 `turnId` 的顺序更新替换旧值，不累加；无法正确归属时省略。

当 `turn` 或 `totals` 提供 `totalTokens` 时，可同时提供缓存读取量 `cacheReadTokens` 和缓存创建量 `cacheWriteTokens`。两项独立可选，均为非负 int64。显式零表示已知为零，缺失表示未知。明细沿用该块的归属，不再加到总数上。新总数替换整组计数，未报告的明细随之清空。仅有费用时不得携带明细。

Claude 的回合读写来自 `usage.cache_read_input_tokens` 和 `usage.cache_creation_input_tokens`，累计按 `modelUsage` 中各模型的 `cacheReadInputTokens`、`cacheCreationInputTokens` 分别求和。构成总数的分项缺失时不发布不完整的总数或明细。Codex 使用 `total.cachedInputTokens` 和 `total.cacheWriteInputTokens`，缺少对应字段时省略该项。Pi 使用会话统计的 `tokens.cacheRead` 和 `tokens.cacheWrite`。Antigravity 使用成功结算的 prompt 的 `usage.cachedReadTokens` 和 `usage.cachedWriteTokens`。

`totals` 是绝对值，不按事件相加。`scope` 区分原生会话统计和本次附着统计，`coverage` 区分主循环、已证实的 Agent 树及后端原生归属。`totalTokens` 与 `cost` 至少一个存在，并分别替换；只报费用不会清除已知计数。不同 scope 或 coverage 的读数不相加。

### 工具身份、Provider 与 Kind

调用、分块和结果使用 `payload.toolCallId` 保留原生调用标识。相关审批使用相同的 `request.toolCallId`。`provider` 与 `toolName` 共同标识工具；`kind` 只描述动作类别，供显示、统计和粗粒度路由使用。消费者不能据 `kind` 决定授权。

`toolName` 必须非空。按以下顺序取值：优先使用原生显式工具名，其次采用有一一对应关系的原生枚举映射，最后保留原生 item 类型的原始拼写。工具结果保留已确认的调用身份与分类。消费者不应根据命令字符串、patch、参数或输出重新分类。

| `provider` | 工具来源 |
| --- | --- |
| `agent` | Agent 自带或适配器已确认归属 Agent 的工具 |
| `dynamic` | 应用或运行时动态注册的工具 |
| `mcp` | 已确认属于 MCP，缺少可靠的 server 身份 |
| `mcp:<server>` | 已确认属于特定 MCP server。后缀非空，保留其中全部字符，包括冒号。 |

`kind` 的动作类别为读取 `read`、编辑 `edit`、删除 `delete`、移动 `move`、搜索 `search`、执行 `execute`、规划或推理 `think`、获取外部数据 `fetch`、切换会话模式 `switch_mode` 和其他 `other`。同类动作可作用于不同资源，例如本地文件搜索和网络搜索都属于 `search`。

#### 工具分块例外

`agent.tool_call_chunk` 的 payload 只有 `toolCallId` 和有序的 `content`。它可以早于完整工具身份到达。调用方用 `toolCallId` 关联后续事件，保留增量但不猜测工具名、provider 或 kind。

#### 工具状态边界

受控 MCP 调用须观察到 `agent.tool_call` 与终态 `agent.tool_result`，按所属 Session 与原生 `toolCallId` 关联，保留工具名称、provider 与 kind。按原生阶段判定终态，断连不能补造结果。工具业务成功、完整参数和输出、耗时及退出码均非生命周期验收条件。

调用可以省略 `status`，结果必须有状态。允许值为 `pending`、`in_progress`、`completed`、`failed`、`declined`、`unknown`。状态表示适配器从原生生命周期中观察到的阶段。Claude 的调用省略状态，结果报告完成或失败。Pi 对已识别的工具在开始时报告 `in_progress`，在结束时按原生错误标志报告完成或失败。

#### JSON schema 与兼容性

完整调用和结果都要求非空 `toolName`、合法 `provider` 和 `kind`。缺失或为 null 的身份字段、未知的 kind、空 server 后缀和旧的 `name` 成员均被拒绝。调用与结果可以使用相同的 `itemId`，各自有独立的 `eventId`。准确字段和可选性见[事件合同](events.tsp)。

#### Provider 映射

| Codex 原生观察 | `toolName` | `provider` | `kind` |
| --- | --- | --- | --- |
| `commandExecution` 的来源为 `unifiedExecStartup` 或 `unifiedExecInteraction` | 分别为 `exec_command`、`write_stdin` | `agent` | `execute` |
| `commandExecution` 的 `source` 为 `agent`、`userShell`、缺失或未知 | `commandExecution` | `agent` | `execute` |
| `imageView`、`fileChange`、`webSearch` | 分别为 `view_image`、`fileChange`、`webSearch` | `agent` | 分别为 `read`、`edit`、`search` |
| `sleep`、`imageGeneration`、`collabAgentToolCall` | 前两者保留原生类型；协作调用使用 `item.tool` 的原生枚举值 | `agent` | `other` |
| `mcpToolCall` | 原生工具名 | 有 server 时为 `mcp:<server>`，否则为 `mcp` | `other` |
| `dynamicToolCall`、`functionCallOutput` | 分别为 `namespace + tool` 和 `namespace + name`，直接拼接。namespace 为空时分别取 `tool` 和 `name` | `dynamic` | `other` |

Claude 保留完整原生 `tool_use.name`。本地工具的 provider 为 `agent`。MCP 工具使用 `other`，有可靠 server 身份时使用 `mcp:<server>`。仅凭名称识别 server 时，去掉 `mcp__` 后必须恰有一个 `__` 分隔符且两侧非空。无法唯一拆分且无其他权威来源时使用 `mcp`。若原生 server 列表能确认边界，使用该 server；plugin 或 connector 的 server alias 保留原生 token，完整工具名始终原样交付。

| Claude 原生工具 | `kind` |
| --- | --- |
| `Read` | `read` |
| `Edit`、`Write`、`MultiEdit`、`NotebookEdit` | `edit` |
| `Bash` | `execute` |
| `Glob`、`Grep`、`WebSearch` | `search` |
| `WebFetch` | `fetch` |
| `TodoWrite`、`TaskCreate`、`TaskUpdate` | `think` |
| `ExitPlanMode` | `switch_mode` |
| `Agent`、`Task`、其余未分类的工具 | `other` |

Pi 对有调用标识的已识别工具保留原生名称。`read` 与 `ls` 属于 `read`，`bash` 与 `powershell` 属于 `execute`，`write` 与 `edit` 属于 `edit`，`find` 与 `grep` 属于 `search`，单题工具 `agent_sdk_ask` 属于 `other`。这些工具的 provider 为 `agent`。Pi 识别的 MCP 工具使用 `mcp` 和 `other`；没有正面来源证据的扩展工具保留原生诊断。

Antigravity 按 `toolCallId` 关联 `tool_call` 与 `tool_call_update`。它优先使用原生 `name`，缺少名称的初始调用使用 `tool_call`。无法关联且缺少名称的更新计入映射缺口。开启原生事件时，以 `unsupported` 交付该帧。适配器使用原生 `kind`，未识别的值映射到 `other`。名称前缀为 `mcp__` 时标为 MCP，只有唯一且非空的 server 与 tool 分隔才使用 `mcp:<server>`。

#### 工具分类

SDK 使用动作类别时按工具身份分类。例如 Codex 的 `commandExecution` 固定属于 `execute`，即使具体命令执行读取或搜索；MCP 及动态工具保留 `other`。Claude 的 `WebSearch` 属于 `search`，`Agent` 和 `Task` 属于 `other`。调用方应使用本合同明确的映射。

统一层没有独立的计划事件。Claude 计划相关工具保留为工具调用。Codex 的 plan item、`item/plan/delta` 和 `turn/plan/updated` 通过原因是 `consumed` 的原生事件交付。

### 原生事件

[会话选项](session-options.md#原生事件开关)默认开启原生事件。以当前 Session 的原生接收流为边界，每次接收按原始顺序交付一份顶层 `native`，消费方自行决定是否处理。SDK 在业务过滤或去重前识别来源，控制帧、内部消费、未知扩展、迟到帧和重复到达也逐次交付。其他会话输入、SDK 合成记录及独立加载的历史记录不进入该投影。原文包含非空 `agentType` 与 JSON 对象 `raw`。保留未知字段、显式 null 和数值精度，空白和字节布局可变。

| 同源统一输出 | 启用时 |
| --- | --- |
| 完整转换为一条 | 统一事件携带 `native` |
| 完整转换为多条 | 先发 `session.native_event`，原因 `expanded`，随后发统一事件 |
| 业务过滤或内部消费后为空 | 单发 `session.native_event`，原因 `consumed` |
| 完全或部分无法映射 | 先发 `session.native_event`，原因 `unsupported`，随后发所有可用统一事件 |

独立事件的 payload 只含 `reason`，信封必须含 `native`，不含 Item 或 Replay。同源统一输出不再附原文。整个批次通过既有的单消费者流原子发布，批次不交错。独立事件不改变工作状态、检查点或交互登记。历史加载证据仍由 `replay.native` 提供。两种开关状态下，适配器的 `_meta` 只保留诊断坐标等扩展信息。

解码 `native` 和独立事件 payload 时沿用统一事件的 JSON 字段名匹配规则，忽略未知扩展字段。`raw` 以 `json.RawMessage` 承载，保留数组顺序和有效 Unicode。对象的重复成员及成员顺序、孤立 UTF-16 代理项和转义写法不保证原样还原。

已知协议错误沿用原有错误路径，例如 Claude 无法确定文本 block 坐标时可发布 `session.error`。转换失败时仍保留有效接收的原文。关闭时省略独立事件与业务事件的顶层 `native`，并省去仅为交付原文所需的复制或编码。映射缺口遥测与开关无关，不记录原文、请求正文或凭据。消费者通过 `Next` 判断流是否排空，通过 [Session.Wait](design.md#等待与终态) 判断 Session 是否终止。
