---
okf_version: "0.3"
title: Agent SDK Go Harness
description: 统一 Agent 运行时、实时事件与 provider adapter 的模块设计入口。
license: Apache-2.0
---

# Agent SDK Go Harness

| 模块 | 调用者需要了解的行为 |
| --- | --- |
| [统一 Agent](modules/agent/design.md) | 从 Core 创建或恢复 Session，判断输入回执，回答交互，释放原生资源。 |
| [统一实时事件](modules/agent/events.md) | 从单个 Session 取流，识别事件与条目，消费增量和完整内容，判断流如何结束。 |
| [Claude adapter](modules/claude/design.md) | 确认原生 Session 身份，区分原生观察与工具交互，将一个 response 的多个 block 映射为[独立条目](modules/claude/item-identity.md)。 |

[SDK 接入示例](../agent/README.md)展示完整调用顺序。查询配置和追踪时见[统一 Agent 配置、输入与验收](../agent/docs/session.md)。原生 SDK、Replay、架构决策与开发规范从[仓库文档索引](../docs/index.md)进入。
