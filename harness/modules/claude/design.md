---
type: Module Design
title: Claude 统一适配器
description: 定义 Claude adapter 与原生 Session 之间的身份、实时观察和回答权限边界。
status: stable
---

# Claude 统一适配器

Claude adapter 将一个原生 Claude Session 暴露为一个 `agent.Session`。Core 管理 Session 的创建准入，每个 Session 独占 CLI 进程、实时观察流和仍可回答的原生请求。[Core 与 Session 设计](../agent/design.md) · [Claude 包合同](../../../agent/claude/doc.go)

| 操作 | adapter 对调用方的保证 |
| --- | --- |
| 创建或恢复 | 新建时从原生 claim 响应取得 Session ID。恢复时先确认保存材料，再用只读状态查询核对原生 ID 和工作目录，返回前复核 transcript 身份。[恢复身份与验收](../../../agent/claude/docs/session.md#claude-resume-identity) |
| 观察 | 消息与思考按可识别的原生 content block 交付；一次 response 可以产生多条完整事件。每个工具结果与原调用关联。[实时条目身份](item-identity.md) · [工具身份映射](../../../agent/claude/docs/session.md#工具事件映射) |
| 回答或关闭 | adapter 将原请求绑定到不透明的交互引用。URL 交互在同一 Session 和 MCP 服务的原生完成通知到达后结算；等待期间关闭 Session 会使请求过期。[交互与回答权限](../agent/design.md#交互与回答权限) |

恢复后的实时流只交付当前附着的新观察。调用方需要保存记录时，通过[原生历史查询](../../../client/docs/history-query.md)读取 transcript。
