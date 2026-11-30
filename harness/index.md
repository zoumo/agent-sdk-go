---
okf_version: "0.3"
title: Agent SDK Go Harness
description: SDK 模块职责、接口、原生协议维护方式、Replay 架构与测试分层的权威设计。
license: Apache-2.0
---

# Agent SDK Go Harness

本目录是 SDK 的权威设计。模块正文规定行为和责任，配套 TypeSpec 定义可以调用的操作及其数据。修改前请读 [harness 维护规则](AGENTS.md)。

| 设计问题 | 合同 |
| --- | --- |
| Core 如何创建、恢复和释放 Session？调用者如何提交输入、回答交互、确认权限？ | [统一 Agent](modules/agent/design.md) · [Core 与 Session 合同](modules/agent/core.tsp) |
| 单个 Session 的消费者如何关联事件、处理增量和确认终止？ | [统一实时事件](modules/agent/events.md) · [事件联合](modules/agent/events.tsp) |
| Claude 的实时条目与原生 Session 如何对应？ | [Claude adapter](modules/claude/design.md) · [条目身份](modules/claude/item-identity.md) |
| 原生 Session 如何交付事件、处理子 Agent、独立查询历史？ | [客户端设计](modules/client/design.md) · [Session](modules/client/session.md) · [子 Agent 观察](modules/client/child-observation.md) · [历史查询](modules/client/history-query.md) |
| 各提供方的原生类型如何生成或维护？支持哪些版本与能力？ | [Claude](modules/claude/native-protocol.md) · [Codex](modules/codex/native-protocol.md) · [Pi](modules/pi/native-protocol.md) |
| Replay 怎样采集、发布和回放原生交互？协议与业务各如何验收？ | [Replay 架构](modules/replay/design.md) · [录制](modules/replay/record.md) · [严格 mock](modules/replay/mock.md) · [验证与采用](modules/replay/verification.md) |
| 如何划分用户故事和 case，各 provider 达成目标需要哪些证据？ | [SDK 共同验收](acceptance/validation-cases.md) |
| 哪一层测试可以证明什么？ | [测试分层](principles/testing.md) |

## 架构决策

* [ADR 0001](adr/0001-claude-mixed-user-content.md) - 说明 Claude 的原生 user frame 同时含 text 和 tool_result 时，统一层如何报告条目身份缺口。
* [ADR 0002](adr/0002-no-provider-neutral-plan.md) - 记录将 Plan 类型与通知留在原生 SDK 的决定，以及统一层对计划相关工具调用的处理。
* [ADR 0003](adr/0003-unified-start-or-steer.md) - 记录统一输入采用 Start or steer 的决定及其与原生 Session 的职责边界。
* [ADR 0004](adr/0004-environment-and-trace-scopes.md) - 记录 Core 进程环境、Session shell 环境、Claude Session 进程环境和 prompt trace 的独立作用域。
* [ADR 0005](adr/0005-session-permission-presets.md) - 记录 Session 权限预设、默认权限与沙箱映射，以及恢复时的生效检查。
* [ADR 0006](adr/0006-structured-prompt-content.md) - 记录结构化 Prompt 的内容块、原生输入映射和资源链接的默认行为。
* [ADR 0007](adr/0007-sdk-replay-package-ownership.md) - 规定 SDK、Replay 和测试的归属，以及新 provider 的接入顺序。
