---
okf_version: "0.3"
title: Agent SDK Go 文档
description: 面向 Agent SDK Go 使用者和维护者的验证、架构与设计合同。
license: Apache-2.0
---

# Agent SDK Go 文档

## 使用与维护

* [测试指南](testing.md) - 使用 mise 运行 SDK 和 Replay 的测试层级、候选验收，并读取结果与耗时。
* [文档维护规则](AGENTS.md) - 规定 SDK 文档的归属、修改权限、源码引用和 OKF 维护方式。
* [开发规范](architecture.md) - Defines repository module and dependency boundaries, code layout, and coding conventions for the native and unified SDKs.
* [测试规范](testing-standards.md) - 说明 SDK 测试的编写、隔离和执行证据要求，层级归属见[测试分层](../harness/principles/testing.md)。

* [Replay 文档](../replay/docs/index.md) - 录制、回放、共同 case 与材料采用。

## 架构与合同

* [SDK 架构](../harness/modules/client/design.md) - 定义原生 SDK 的共同行为、调用方职责、子 Agent 观察及取消、关闭和恢复边界。
* [共同验收](../harness/acceptance/validation-cases.md) - 说明 SDK 共同验收的用户目标、回放流程、原生适配边界及其与可执行验收矩阵的关系。
* [Session 合同](../harness/modules/client/session.md) - 定义原生 Session 的调用方职责、资源与状态归属、权限、事件交付和子 Agent 关系。
* [SDK harness](../harness/index.md) - 定位 Core、Session、权限与事件合同，以及原生类型维护、Replay 架构和测试分层。统一 Session 的选项见[配置与提交追踪](../harness/modules/agent/session-options.md)。
* [历史查询合同](../harness/modules/client/history-query.md) - 定义 Codex 与 Claude 独立查询历史时的发现范围、metadata 及主会话与子会话内容。
* [SDK 仿真设计](../tests/simulation/docs/design.md) - Defines how the SDK and Replay share responsibility for fixed-recording simulation, strict replay, evidence, and regression gates.
* [SDK 测试连接 Replay](../tests/simulation/docs/library-mode.md) - Defines connection ownership, call order, and acceptance for Go SDK tests that use Replay for in-process replay.

历次设计取舍见 [SDK 架构决策](../harness/index.md#架构决策)。术语见[仓库词汇表](../GLOSSARY.md)。
