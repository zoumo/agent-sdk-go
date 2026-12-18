---
type: Decision
title: Session 在证据不完整时继续运行
description: 说明输入回执、共享会话中的实时观察和操作权限为何需要独立判断。
status: stable
x-agent-sdk-go-decision-status: accepted
x-agent-sdk-go-decision-date: "2026-12-18"
---

# Session 在证据不完整时继续运行

## 背景

原生端可能已经接收输入，响应却在途中丢失。反过来，两个客户端可以共用同一台 Codex app-server 上的同一条 thread。一个客户端提交输入，另一个客户端即使从未提交过输入，也可能收到新 Turn 的通知。输入和事件无法按到达顺序一一配对。

## 决策

把不确定性限定在缺少证据的那件事上。按[输入回执](../modules/agent/design.md#回执)结算本次提交，按[实际写入和附着状态](../modules/agent/design.md#生命周期与状态)判断下一次输入能否提交。按[共享会话的实时观察](../modules/agent/events.md#共享会话的实时观察)交付事件。输入归属、中断目标和[回答权](../modules/agent/design.md#交互与回答权限)各自需要相应的原生证据。

## 取舍

等待事件或查询历史可能长期阻塞后续输入，即使找到相同文本也无法排除其他客户端提交的可能。自动重发又可能重复执行已经接收的工作。允许调用方继续提交独立输入，代价是调用方可能始终无法确认上一笔的结果。只展示本地提交关联的事件会遗漏共享会话的进展，消费方需要容纳没有本地提交引用的工作。
