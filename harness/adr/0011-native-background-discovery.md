---
type: Decision
title: 以原生证据发现后台工作
description: 确定三类后台引用、发现与移除的证据门槛，以及跨 Turn 跟踪的独立责任。
status: stable
sources:
  - id: acp-v2-prompt-lifecycle
    resource: https://agentclientprotocol.com/protocol/v2/prompt-lifecycle
    title: ACP v2 Prompt Lifecycle
x-agent-sdk-go-decision-status: accepted
x-agent-sdk-go-decision-date: "2026-12-14"
---

# 以原生证据发现后台工作

## 背景

一次 Claude 2.1.293 诊断观察中，Bash 工具先返回，随后前台结束，明确报告的任务仍在运行直至收到终态。一次 Codex 0.177.3 诊断观察中，Turn 完成后才收到该 Turn 的命令结果。前者说明工具返回和后台任务结算可以分开。后者只证明命令事件需要跨 Turn 关联，无法证明该命令已转入后台。

## 决策

参考 [ACP v2 的前后台模型](https://agentclientprotocol.com/protocol/v2/prompt-lifecycle)，统一层只从原生明确的后台声明、通知或列表识别工作。每项工作使用恰好一类引用。

| 类型 | 引用 | 适用范围 |
| --- | --- | --- |
| `terminal` | `terminalId` | 明确在后台存活的原生进程。只观察其存活状态，原生标识不作 OS PID 使用。 |
| `tool_call` | `toolCallId` | 无独立进程、可关联到工具调用的后台工作。可保留等待或暂停中的工作，已结束的工具调用不会重新打开。 |
| `subagent` | `sessionId` | 明确在后台执行的子会话。任务离开列表后，已观察到的父子关系仍成立。 |

同一工作只列一次。工具只负责启动已列出的 Terminal 时，由 Terminal 表示工作。按明确终态或当前附着的权威完整列表移除已知条目，丢弃会复活已结束工作的旧响应。初始化无已知工作，或原生端不支持或从未报告后台能力时，可观察列表为空。单条消息省略字段、列表查询失败或结果缺页时，保留当前附着已知的工作。恢复后从当前附着重新同步。

按 [ADR 0008](0008-event-identity.md)，事件交付、可修订条目与业务关联分别定位。Terminal、工具调用或子会话引用用于关联实体，具体工作实例还依赖当前附着和原生生命周期证据。名称、事件 ID 或实体引用本身不授予定向控制权。Codex 跨 Turn 继续用原 thread、Turn 和 Item 关联输出及结果。后台列表独立采纳原生后台证据。

## 备选与取舍

按执行时长、跨 Turn、输出文字、Shell 语法、进程树或父子状态组合推断，能显示更多活动，但会把迟到结果或普通子会话误报为后台工作。只采纳明确报告会漏掉原生不可见的工作，它们无法得到宿主的后台回收保护。身份无法可靠关联时，记录能力缺口。

## 影响与证据范围

[Provider 能力矩阵](../modules/agent/provider-matrix.md#d-组原生与架构边界)按版本和证据记录实际能力。Claude 与 Codex 的诊断观察只支持上述时序。Codex 实验性 `thread/backgroundTerminals/list` 提供候选发现入口。其覆盖范围、Claude 的其他任务类别、两者的定向控制与恢复均需单独验收。Pi 脱离 Bash 的进程存活和 Antigravity ACP v1 的 Prompt 时序均未提供足够的后台发现证据。ACP v2 用于定义映射，本期不引入 v2 客户端。
