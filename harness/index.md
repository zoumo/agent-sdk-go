---
okf_version: "0.3"
title: Agent SDK Go Harness
description: SDK 模块职责、接口、原生协议维护方式、Replay 架构与测试分层的权威设计。
license: Apache-2.0
---

# Agent SDK Go Harness

本目录是 SDK 的权威设计。模块正文规定行为和责任，配套 TypeSpec 定义可以调用的操作及其数据。修改前请读 [harness 维护规则](AGENTS.md)。

## 统一 Agent

* [Codex 历史补偿和实时合并](modules/agent/events.md#codex-历史补偿和实时合并) - 定义两个 Turn 断点、内容身份、重叠与缺口、暂存释放和[分页边界](modules/codex/native-protocol.md#恢复历史边界)。[验收条件](modules/agent/design.md#历史补偿验收)
* [Codex Session 独立恢复](modules/agent/design.md#codex-session-独立恢复) - 定义首次尝试后的独立期限、排队、[原生重新附着](modules/codex/native-protocol.md#统一层重新附着)、拒写、回答权与工具副作用隔离及[验收条件](modules/agent/design.md#独立恢复验收)。
* [Codex 共享连接恢复](modules/agent/design.md#codex-共享连接恢复) - 定义 Core 的恢复期限、退避、代次交接、独立就绪、在途结算与[验收条件](modules/agent/design.md#共享连接恢复验收)。
* [统一 Agent 的 Core 与 Session](modules/agent/design.md) - 定义四种适配器的[连接归属与代次](modules/agent/design.md#connection-归属与代次)、[等待与终态](modules/agent/design.md#等待与终态)、显式历史回放、权限预设、输入回执、回答权及与宿主的边界。
* [统一 Session 配置与提交追踪](modules/agent/session-options.md) - 定义打开、恢复和更新 Session 时的配置合成、原生映射、回执与提交追踪。
* [Provider 能力矩阵](modules/agent/provider-matrix.md) - 汇总统一 Agent 四组能力边界及 Codex、Claude、Pi、Antigravity 的能力取值。
* [统一事件](modules/agent/events.md) - 定义单 Session 实时流、历史回放流的交付、终止、事件身份、内容与工具语义。
* [Claude 统一适配器](modules/claude/design.md) - 定义 Claude adapter 与原生 Session 之间的身份、实时观察和回答权限边界。
* [Claude 实时条目身份](modules/claude/item-identity.md) - 说明原生 response、content block 和工具标识如何关联统一流里的增量和完整事件。
* [Core 与 Session 接口](modules/agent/core.tsp) - 声明[Codex 连接配置](modules/agent/design.md#codex-连接配置)、Core 和 Session 的操作与回执。
* [事件联合](modules/agent/events.tsp) - 声明实时和显式回放的事件信封与各类 payload。
* [实时事件与内容块示例](modules/agent/event-examples.tsp) - 展示各分支的完整值。

## 原生客户端与协议

* [原生 SDK 通用架构](modules/client/design.md) - 定义原生 SDK 的共同行为、调用方职责、子 Agent 观察及取消、关闭和恢复边界。
* [原生 Session 深模块设计](modules/client/session.md) - 定义原生 Session 的调用方职责、资源与状态归属、权限、事件交付和子 Agent 关系。
* [原生 Session 的子 Agent 观察与交付](modules/client/child-observation.md) - 定义 Codex 与 Claude 的成员与父级证据、子事件交付策略和覆盖边界。
* [独立历史查询](modules/client/history-query.md) - 定义 Codex 与 Claude 独立查询历史时的发现范围、metadata 及主会话与子会话内容。
* [Antigravity ACP 原生协议](modules/antigravity/native-protocol.md) - 定义 Antigravity ACP v1 的协议基线、进程隔离、兼容边界与升级验收。
* [Claude 原生协议](modules/claude/native-protocol.md) - 定义 stream-json 消息和控制信封的来源、手工维护方式及本地 CLI 兼容范围。
* [Codex 原生协议](modules/codex/native-protocol.md) - 定义 app-server schema 的来源、生成与兼容范围，以及 [stdio、Unix 和 WebSocket 连接](modules/codex/native-protocol.md#原生连接入口)的初始化、断线与资源归属。
* [Pi 原生协议](modules/pi/native-protocol.md) - 定义 Pi RPC、JSONL 和保存的 Session 格式的基线、手工维护方式及兼容边界，包括[已保存历史分页快照](modules/pi/native-protocol.md#已保存历史分页快照)。

## Replay 与验收

* [Replay 录制与回放架构](modules/replay/design.md) - 定义 Replay、SDK 和官方 driver 的职责，以及各动作的输入、产物和验收入口。
* [Replay Fixture 与 execution](modules/replay/fixture.md) - 定义准备与导入、连接领取、宿主串行范围、隔离环境及释放条件。
* [Replay 材料格式与所有权](modules/replay/material.md) - 定义 material、证据域的布局与校验闭包、原生历史绑定、导出和格式兼容。
* [Replay 录制与发布](modules/replay/record.md) - 定义原生双向采集、目标与连接、材料封存、current 提交点和失败恢复。
* [Replay 严格 mock](modules/replay/mock.md) - 定义协议匹配、提供方关联规则、[Codex 流注入](modules/replay/mock.md#codex-流注入)、进程内流的归属、完整消费信号和多连接通过条件。
* [Replay 官方验证与采用](modules/replay/verification.md) - 定义官方 driver 的业务事实、精确材料与 execution 的关联、审核与发布条件。
* [SDK 共同验收](acceptance/validation-cases.md#行为目录与发布准入) - 定义行为目录、版本化准入清单、旧验收义务与证据要求。
* [SDK 与 Replay 的测试分层](principles/testing.md) - 按被测对象和主要断言划分五个测试层级，规定依赖、通过条件与证据范围。

## 架构决策

* [ADR 0001](adr/0001-claude-mixed-user-content.md) - 说明 Claude 的原生 user frame 同时含 text 和 tool_result 时，统一层如何报告条目身份缺口。
* [ADR 0002](adr/0002-no-provider-neutral-plan.md) - 记录将 Plan 类型与通知留在原生 SDK 的决定，以及统一层对计划相关工具调用的处理。
* [ADR 0003](adr/0003-unified-start-or-steer.md) - 记录统一输入采用 Start or steer 的决定及其与原生 Session 的职责边界。
* [ADR 0004](adr/0004-environment-and-trace-scopes.md) - 记录 Core 进程环境、Session shell 环境、Claude Session 进程环境和 prompt trace 的独立作用域。
* [ADR 0005](adr/0005-session-permission-presets.md) - 记录 Session 权限预设、默认权限与沙箱映射，以及恢复时的生效检查。
* [ADR 0006](adr/0006-structured-prompt-content.md) - 记录结构化 Prompt 的内容块、原生输入映射和资源链接的默认行为。
* [ADR 0007](adr/0007-sdk-replay-package-ownership.md) - 规定 SDK、Replay 和测试的归属，以及新 provider 的接入顺序。
* [ADR 0008](adr/0008-event-identity.md) - 区分事件交付、可修订条目、业务关联和原生回答权。
* [ADR 0009](adr/0009-interrupt-acceptance.md) - 说明[中断回执](modules/agent/design.md#中断回执)如何区分写出、原生接纳和工作终态。
* [ADR 0010](adr/0010-session-status-snapshot.md) - 确定 Session 前台状态与已知后台工作共用实时快照，以及宿主的超时责任。
* [ADR 0011](adr/0011-native-background-discovery.md) - 确定后台工作的三类引用及原生发现证据。
* [ADR 0012](adr/0012-background-cancel-capability.md) - 说明后台取消对象的授权边界及停止证据。
* [ADR 0013](adr/0013-session-uncertainty.md) - 说明提交结果未知时如何继续运行，以及共享会话中的事件可见性与操作权限。
* [ADR 0014](adr/0014-opencode-shared-mcp.md) - 记录 OpenCode Server 在同一 Location 共享 MCP 配置的边界与升级复验条件。
* [ADR 0015](adr/0015-unbounded-live-event-fifo.md) - 记录实时事件无界 FIFO、五种 Agent 的独立限额和宿主责任。

## 维护记录

* [更新记录](log.md) - 按日期查阅文档变更。
