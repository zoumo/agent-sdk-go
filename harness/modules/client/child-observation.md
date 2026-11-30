---
type: Specification
title: 原生 Session 的子 Agent 观察与交付
status: stable
description: 定义 Codex 与 Claude 的成员与父级证据、子事件交付策略和覆盖边界。
---

# 原生 Session 的子 Agent 观察与交付

<a id="lineage-shared-relationship-rules"></a>

## Shared relationship rules

Parent relationships are optional and require confirmation. Each Session owns its parent graph separately from its membership evidence. Parent validation depends only on identities and confirmed edges. Graph reachability proves only a known parent path, not the full extent of Session observation membership.

Native adapters establish membership, identities, aliases and parent edges using version-supported evidence. An identity can be a confirmed member while its parent is unknown. Communication targets alone do not establish parentage; only evidence for the particular native operation may do so. No missing root edge or creation fact is invented. A conflict preserves the accepted parent; self-links and cycles are rejected even in components that have not reached a root. Ancestor queries include confirmed parents, nearest first.

`Confirm` validates candidate vertices, edges, cycles and the maximum depth of
every affected descendant chain before committing. Rejected candidates retain
no vertex or relationship.
`ConfirmRoot` also rolls back a newly observed root or root designation when its
child edge is rejected. A newly
arriving ancestor can exceed an existing descendant's depth, so admission checks
the child's complete observed descendant subtree; maintained subtree heights
cover unchanged chains. `Merge` atomically contracts two caller-confirmed equivalent
identities, rewrites every descendant edge and removes the discarded vertex. It
rejects conflicting parents, ancestor contraction and excessive resulting depth.
Identity equivalence is established by the native adapter, never by the graph.

The graph's integer limits are literal: zero relations permits no edge; zero depth permits only depth-zero vertices. Public native options document their own default mapping. Admission validates all affected chains atomically; a rejected orphan edge cannot reserve vertices.

Graph, member, alias and request limits are distinct resources. Node accounting includes parent-only identities. Native adapters document count/byte limits and report rejected relationship evidence as a coverage/resource gap. A bounded parent index is not a preset maximum Session observation depth and cannot suppress already confirmed member events. It must not fabricate a root edge to fit a bound. If safe continued observation is impossible, termination is explicit and accepted events remain drainable.

The native adapter owns identity equivalence, source provenance, creation interpretation, aliases and observation gaps. Unknown run identifiers remain opaque without fixed native comparison semantics. SDK relationship announcements may avoid duplicates; this does not authorize filtering native events by UUID or entity identity, or keeping an unbounded occurrence ledger on every root message.

Answers require the original live native request handle. Relationship records carry context only; they do not grant answer, input or configuration authority. No TreeRecord or TreeEvent Interface is introduced. See [event delivery](session.md#delivery-event-delivery) for acceptance, isolation and drain semantics.

<a id="child-detail-可选子详细事件交付"></a>

## 可选子详细事件交付

本页规定 [子输出边界](design.md#子-agent-输出边界) 的确定性扩展合同，
是实现目标，不声明 API 已提供。两原生包各自实现，不能新增根 Client/config wrapper。
详细验收见下文，历史另见[子历史](history-query.md#children-claude-独立本地子历史)。

<a id="child-detail-原生公开选项"></a>

### 原生公开选项

两包各自在原生客户端包声明以下值（不是共享类型，不进入 native wire types）：

```go
type ChildDetailPolicy string
const (
    ChildDetailPreserve ChildDetailPolicy = "preserve"
    ChildDetailSuppress ChildDetailPolicy = "suppress"
)
// 新字段：SessionOptions.ChildDetailPolicy ChildDetailPolicy
```

空字符串和 preserve 完全等价；suppress 仅抑制下面白名单中的已确认 child detail。
其他字符串（包括大小写变体）在进程启动、连接注册或 RPC 写入前返回包装本包
ErrInvalidInput 的错误，不忽略、不 clamp、不回退。选项在 Open 前复制并固定，
对该 Session 全部后续 Submit 和子成员生效，无 setter、自动切换或全连接策略。
默认与现有帧交付及原生字段逐字兼容；调用者修改原 options 不改变 Session。

| 原生入口 | 精确范围 |
|---|---|
| codex.Open(ctx, codex.SessionOptions{ChildDetailPolicy: …}) | 新建或显式 Resume 的 Session；Client 和 Stdio 两种连接所有权一致。共享 Client 上各 Session 独立。 |
| codex.Client.ResumeThread(ctx, types.ThreadResumeParams) | 原生低层显式 resume 保持原签名，无 ChildDetailPolicy wire 字段，不新建 Session、不重设现有策略；其附着/执行副作用保留。Session 级恢复由 Open 的 Resume 参数选择，不通过此低层方法先恢复再附着。 |
| claude.Open(ctx, claude.SessionOptions{ChildDetailPolicy: …}) | claude.Options 同名字段，经现有 SessionOptions 定义传递。零值创建和显式 ResumeID 均在 Open 固定策略；ResumeID 仍是原生恢复请求，不等于历史/纯订阅。 |
| 两端 Client 原生读取、独立历史及诊断 | 不受该策略影响；无额外 child 输出参数。 |

Claude 默认 initialize 显式发送 forwardSubagentText:true；调用方可用 Initialize 原生选项
显式选择该字段的值或省略。ChildDetailPolicy 不改写这些初始化选项，不能因 suppress 改成
false/省略。过滤不是源输出控制，不修改提示词、工具、原生内部结果回父或模型配置。
省略详细交付不能承诺降低上游 token/运行费用、源帧大小或全部内存使用。

<a id="child-detail-归属处理顺序及保护规则"></a>

### 归属、处理顺序及保护规则

先按[事件交付](session.md#delivery-event-delivery)完成原生校验、所有权判断、控制 registry 更新和
成员/关系/工具 alias/生命周期处理，再决定本帧是否进入唯一 FIFO。已确认 child
指当时已确认 Session 成员且不是根；不要求完整父图。Codex 使用确认的 threadId；
Claude 使用满足 SDK 最低版本要求的 live init、已确认 task 成员及 task/tool alias
对应的 AssociationID；消息 agent_id 只能引用已确认 task，不能单独建立成员。
任意 parent_tool_use_id、文本或路径猜测都不充分。版本范围由 SDK 统一门禁维护，
关系与过滤不另设精确版本白名单。

未知源/未知版本/解码错误/未知方法或变体均不因过滤丢弃；原已归属的保留，未归属的
仍按原容量/到期规则隔离，不广播、不补投。foreign 诊断也不能当 child 删除。
后续确认不重评旧帧、不把隔离材料回填 live。共享连接的回答权仍只有原 controller。

以下事实始终保护，优先于所有白名单：

- 所有真实审批、问题、工具调用请求的原始句柄、Raw/Params、取消/撤销/解决和控制响应；
  单次回答、原 context 及 OutcomeUnknown 规则不变，不产生自动回答或 observer 权限。
- 根/父原生工具结果，尤其 spawn/wait/Agent 子任务结果及失败；不能从结果文本猜成 child。
- 原生身份/关系/创建或关联、任务开始、后台状态、完成、失败、取消、错误和 SDK 覆盖证据。
  根结果、子工具完成、子任务 terminal 和后台停止仍是不同事实。
- 一个帧同时携带上述事实与 detail，或携带未知语义时，保留整个帧。

保留帧的 Raw、Params、原生 payload/unknown/omitted/null 和相对次序不变；不拆分、
删字段、重新 marshal 或制造一个看似原始的帧。不制造 filtered 占位事件或第二队列。
未知扩展字段默认视为 mixed，保留整帧；白名单只允许固定 schema 的已知字段集合。
普通关联用 threadId/turnId/itemId/UUID，以及审阅版本中引用已确认 task 的消息
agent_id 等字段不单独构成新关系事实；agent_id 与已知 tool alias 冲突时保留整帧。但原生
身份扩展/任务 parent/终态字段构成保护事实。过滤发生在入队前，不能妨碍控制进展；
Close 排空、Abort 放弃 backlog、取消等待、资源限制和原生处理顺序保持原合同。

<a id="child-detail-codex-逐方法分类"></a>

### Codex 逐方法分类

下面是封闭白名单，要求已确认 child、成功通过该方法的固定 schema 形状校验（不要求已有 typed binding）、仅固定 schema 字段、无保护事实。
未列方法一律保留，包括未来 delta。

| 方法或 envelope | suppress 行为 |
|---|---|
| item/agentMessage/delta | 可抑制纯 delta。 |
| item/reasoning/textDelta、item/reasoning/summaryTextDelta、item/reasoning/summaryPartAdded | 可抑制纯思考进度。 |
| item/commandExecution/outputDelta、item/fileChange/outputDelta、item/mcpToolCall/progress | 可抑制纯工具进度；请求审批与结果不是进度。 |
| item/started、item/completed（所有 item 变体） | 整帧保留：item 生命周期/工具结果；其中的全文可能仍可见。这是明确的过滤局限。 |
| thread/*、turn/*、error、serverRequest/resolved、SDK Observation、IncomingRequest | 全保留；thread/started 与 collabAgentToolCall/subAgentActivity 关系处理照常。 |
| 其他方法、未知 item/字段、DecodeError | 按现有归属保留/隔离，不推断为白名单。 |

<a id="child-detail-claude-逐-envelope-分类"></a>

### Claude 逐 envelope 分类

同样只对已确认 child 且成功解析的封闭已知形状抑制。已知字段集以审阅的
stream-json 版本为界，unknown content block/扩展一律 mixed。

| envelope/内容 | suppress 行为 |
|---|---|
| assistant.message.content 全为 text/thinking/redacted_thinking；无 error、tool_use_result 或工具块 | 可抑制纯详细消息；已知 usage、stop_reason 是消息元数据，不等于任务 terminal。 |
| stream_event.event.type=content_block_delta；delta.type 为 text_delta/thinking_delta/signature_delta/input_json_delta | 可抑制纯增量；input_json_delta 仅工具参数进度，不含控制请求。 |
| stream_event 的 message_start/message_delta/message_stop/content_block_start/content_block_stop/ping 及未知 API 类型 | 保留整帧；边界/usage 等不会被误作任务完成，也不维护额外配对状态。 |
| assistant 含 tool_use/server_tool_use 或未知块；user 含 tool_result；任何其他 user | 全保留，保留工具归属/结果和 mixed 内容。 |
| system（包括 task_started/task_progress/task_notification/background_tasks_changed）、result、control_request/control_response/control_cancel_request、rate_limit_event、conversation_reset | 全保留。task_progress 可混有任务身份/状态，不做纯文本猜测。 |
| 其他 envelope/字段、错误、unknown source | 按现有归属保留/隔离。 |

本策略是尽力减少已审阅的纯 detail，并非 child 内容安全擦除接口；完整 item、mixed
assistant、系统通知和未知帧仍可能含文字/思考/工具内容。调用者不得将其当脱敏保证。

<a id="child-detail-专项验收"></a>

### 专项验收

合成检查通过两端公开 Receive 与原始 peer trace 验证过滤，不计为仿真 case 通过。

| 场景 | 公开操作与独立预期 |
|---|---|
| 默认与固定策略 | 两原生 Open 未填/空/preserve 的输出逐帧相同；交付策略无新 wire 设置；Claude 默认 initialize 的 forwardSubagentText 为 true，显式 Initialize 配置独立于交付策略。非法值在 fake peer 收到启动/RPC 前拒绝。Claude ResumeID + 两策略仍固定本次策略；Codex 低层 ResumeThread 不接受 SDK 策略；Open 的 Resume 固定本次 Session 策略。 |
| 纯详细帧 | 经原生关系确认后发送矩阵每个白名单方法/shape；preserve 交付，suppress 不交付。根同类帧照常。比较保留帧原始 bytes、来源、重复和 FIFO 相对次序，不能只统计条数。 |
| 未知与混合帧 | child-before-confirmation 隔离且不回填；已入 Session 但来源不充分的帧保留。加入 unknown 字段/块、decode error、未列方法、known member unknown parent、sibling 和 foreign。mixed 详细+tool_result/关系/terminal/error 整帧与 Raw 不变；身份不从字符串猜。 |
| 原请求权限 | 过滤开启时真实 child 原审批仍单次 Approve/Deny/Answer，保留取消 context、已答/撤销/终止和 OutcomeUnknown；观察及历史无回答权。普通 tool_use 不变成权限请求；未知来源请求保持原 registry 规则。 |
| 生命周期 | 父 spawn/wait/Agent 结果、关系/身份及子成功/失败/取消保留。root terminal 后仍可 Receive 子 terminal；背景未触发不能断言后台完成。慢消费者不阻碍控制回复/取消；Close 排空，Abort 丢 backlog，无额外队列。 |

三个证据 seam 分开：公开 Receive 判定过滤效果；原始 peer trace/录制原 bytes
判定源输出及未改写；独立本地文件 API 判定 child saved content。合成 mock 检查不证明
真实 child emitted/received/parent consumed。相同原始 capture
分别跑默认/过滤可比较保留 ordinal 子序列，不重写原录制以伪装过滤输入。

<a id="child-detail-真实拓扑与取证"></a>

### 真实拓扑与取证

以下拓扑规定需要观察的证据；执行与发布规则统一遵循[录制模块设计](../replay/verification.md)。

- direct：root 请求 A 返回固定标记 ALPHA；记录创建证据、子文本、父工具结果和 terminal。
- nested/parallel：root 请求 A、B，A 请求 C，分别只返回 ALPHA/BRAVO/CHARLIE；
  记录每条实际父边、累计 attempts 和深度，不能从输出词推断成功创建。
- parent-first/background：root 返回 ROOT，背景 A 后续返回 ALPHA；分别观察根结果、
  父工具结果、子 terminal/失败和实际背景状态。按已冻结场景等待后续证据；等待结束或显式限制触发时报告缺口，不追加输入或重试强造。
- Claude storage：对每次运行实际新建 child 文件、sidecar 与 wire trace 分别取证，
  文件 agentID/父 UUID 用类型化映射关联；文件不存在/身份未知是缺口。

能力已实现、原生版本不支持、条件未触发、认证或原生策略拒绝、显式限制触发、仅有合成证据与保留的真实片段分别报告。未观察到完成不是成功背景验证，未实际运行不是 live pass。
