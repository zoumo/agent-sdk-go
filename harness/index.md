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
| Codex、Claude 和 Pi 的原生类型从哪里来，哪些生成，哪些手工维护？ | [原生协议类型](modules/native-protocol/design.md) |
| 谁拥有录制材料、协议回放和业务断言？一次回放怎样结束？ | [Replay 架构](modules/replay/design.md) |
| 哪一层测试可以证明什么？ | [测试分层](principles/testing.md) |
