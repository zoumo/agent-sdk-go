---
type: Contract
title: Claude 实时条目身份
description: 说明原生 response、content block 和工具标识如何关联统一流里的增量和完整事件。
status: stable
sources:
  - id: mass-design
    resource: "https://github.com/zoumo/mass/blob/c32caa475c6a008e3c219d2940f42c70e1c6a1a6/harness/modules/runtime/claude-item-identity.md"
    title: Claude 条目身份的早期设计
---

# Claude 实时条目身份

Claude 的一个 assistant response 可以先思考、再输出文本、再调用工具。消费端按 `ItemID` 归组，每个可见文本或思考 block 独立闭合。每次交付的事件有自己的 `EventID`。例如，同一 response 的第 0 个 thinking block 和第 1 个 text block 即使交错到达，也有不同的条目身份。[统一事件信封](../agent/events.md#事件信封)

## 身份从哪里来

| 原生事实 | SDK 使用的条目身份 |
| --- | --- |
| 主会话的文本或思考 | 由 response 的 `message.id` 和原生 block index 组成，如 `msg_A:0`。chunk 与完整事件的 `MessageID` 都等于该 `ItemID`。 |
| 子 Agent 的文本或思考 | 同样的坐标再带上原生 `parent_tool_use_id`，如 `tool_X:msg_A:0`。 |
| 工具输入增量、调用、结果 | 都使用同一次调用的 `tool_use.id`，结果从 `tool_result.tool_use_id` 取得关联。 |

消费端把整个 `ItemID` 当作不透明值。诊断时可读取事件元数据中的 `_meta.claude.responseId`、`blockIndex`，以及原生观察提供的 `parentToolUseId`。[身份构造](../../../agent/claude/blocks.go) · [事件转换](../../../agent/claude/events.go)

## 增量与完整事件怎样闭合

1. `message_start` 确立当前主会话或子 Agent 的 response 身份。文本或思考 delta 带原生 index，adapter 据此发布对应的 `agent.message_chunk` 或 `agent.thinking_chunk`。消费端按交付顺序追加同一条目的预览。
2. `content_block_stop` 结束原生增量阶段。完整 assistant frame 到达后，adapter 用 block 自带的坐标匹配。只有一个文本或思考 block 时，还可采用帧坐标或能唯一确定的已跟踪同类 block。多 block 帧需要能逐项确认坐标。
3. 收到 `agent.message` 或 `agent.thinking` 后，用完整内容替换该条目的预览。完整事件可独立到达。其他条目继续等待各自的完整内容；`message_stop`、idle 和流结束都不能补出缺失的完整内容。

已完成 block 的迟到 delta 会被忽略。空字符串不产生完整内容事件，非空空白文本保留原样。隐藏的 thinking 和 signature delta 不产生可见文本。同一 response 范围内抑制重复的 assistant 帧，新 response 有自己的身份跟踪范围。[实时流验收用例](../../../agent/claude/event_parity_integration_test.go) · [空内容与终止用例](../../../agent/claude/session_internal_test.go)

## 无法确定身份时

缺少可证明的坐标时，adapter 用 `session.error` 报告原因，例如 `assistant_block_coordinate_missing`。带 `aborted` 的帧报告 `assistant_aborted`，已交付的预览仍是预览。单条 user 帧同时包含文本和工具结果时，adapter 报告 `user_message_mixed_content_unsupported`，整帧不产生部分消息或工具结果。[Claude 混合内容决策](../../../docs/adr/0001-claude-mixed-user-content.md)

本合同适用于实时观察。原生历史查询交付保存的记录；MASS 的历史导入另行解释 record UUID、parent UUID 和 replay 来源。[原生历史查询](../../../client/docs/history-query.md) · [MASS 历史导入](https://github.com/zoumo/mass/blob/main/harness/modules/service/load.md)
