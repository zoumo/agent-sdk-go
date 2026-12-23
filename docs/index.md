---
okf_version: "0.3"
title: Agent SDK Go 文档
description: 面向 Agent SDK Go 使用者和维护者的验证、架构与设计合同。
license: Apache-2.0
---

# Agent SDK Go 文档

## 使用与维护

* [仓库总览](../README.md) - 原生客户端（`client/codex`、`client/claude`、`client/pi`）、统一 `agent` 层与 `replay` 的用户入门入口。
* [Agent 版本支持列表与演进策略](agent-support.md) - 查看各 Provider 的支持区间和录制刷新条件。
* [Antigravity 1.6.1 与 1.6.2 升级验证](agent-validation/2026-12-23-antigravity-1.6.1-1.6.2.md) - 查看两版真实 CLI 矩阵、SDK-CASE-044 录制采用与门禁证据。
* [Agent 版本升级流程](agent-upgrade.md) - 执行版本对照、材料采用、验收与回滚。
* [测试指南](testing.md) - 使用 mise 运行 SDK 和 Replay 的测试层级、候选验收，并读取结果与耗时。
* [文档维护规则](AGENTS.md) - 规定 SDK 文档的归属、修改权限、源码引用和 OKF 维护方式。
* [开发规范](architecture.md) - 规定原生与统一 SDK 的模块和依赖边界、代码布局与编码约定。
* [测试规范](testing-standards.md) - 说明 SDK 测试的编写、隔离和执行证据要求，层级归属见[测试分层](../harness/principles/testing.md)。
* [Replay 文档](../replay/README.md) - 录制、回放、共同 case 与材料采用。
* [SDK 仿真指南](../tests/simulation/docs/design.md) - 准备夹具、建立宿主连接、运行 SDK 业务断言并收集证据。
* [SDK 仿真运行手册](../tests/simulation/README.md) - 运行固定录制门禁、单用例与外部录制仿真及 Pi 扩展回放。
* [TypeSpec 验证](testing.md#check-the-typespec-contract-and-examples) - 编译合同并检查示例覆盖。

## 架构与合同

* [SDK 架构](../harness/modules/client/design.md) - 定义原生 SDK 的共同行为、调用方职责、子 Agent 观察及取消、关闭和恢复边界。
* [共同验收](../harness/acceptance/validation-cases.md) - 说明 SDK 共同验收的用户目标、回放流程、原生适配边界及其与可执行验收矩阵的关系。
* [Session 合同](../harness/modules/client/session.md) - 定义原生 Session 的调用方职责、资源与状态归属、权限、事件交付和子 Agent 关系。
* [SDK harness](../harness/index.md) - 定位 Core、Session、权限与事件合同，以及原生类型维护、Replay 架构和测试分层。统一 Session 的选项见[配置与提交追踪](../harness/modules/agent/session-options.md)。
* [历史查询合同](../harness/modules/client/history-query.md) - 定义 Codex 与 Claude 独立查询历史时的发现范围、metadata 及主会话与子会话内容。
* [Replay 严格回放](../harness/modules/replay/mock.md) - 定义协议匹配、失败与多连接执行通过条件。

历次设计取舍见 [SDK 架构决策](../harness/index.md#架构决策)。术语见[仓库词汇表](../GLOSSARY.md)。
