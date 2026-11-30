---
type: Guide
title: Claude adapter 会话合同
status: stable
description: 说明调用方恢复 Claude 会话所需的配置与身份，以及如何查阅恢复和工具事件合同。
tags: [claude, session, unified-agent]
---

# Claude adapter 会话合同

<a id="claude-resume-identity"></a>

## 恢复身份

构造 Claude Core 时提供绝对的 `ConfigDir`，并让原生 CLI 使用同一配置树。先启动 Core，再将保存的 Session ID 和绝对工作目录传给 `Core.Resume`。SDK 需要稳定版 Claude CLI 2.1.293 或更高版本。恢复成功后从新 Session 取流。独立浏览旧消息时可使用原生历史查询。[身份确认](../../../harness/modules/claude/design.md#身份确认) · [历史查询](../../../harness/modules/client/history-query.md)

## 在同一次附着上读取历史

调用 `Core.ResumeWithReplay(ctx, options)` 获得已附着的 Session。`ReplaySource().Native` 可解码为 `agentclaude.HistorySource`，其中的 `ID` 和 `Cwd` 可用于保存恢复材料。调用 `Events` 取得唯一事件流，按顺序消费历史。收到 `agent.EventReplayCompleted` 后，可在同一 Session 提交新输入。调用方负责关闭 Session，包括回放失败时。[回放范围与结束条件](../../../harness/modules/claude/design.md#恢复并读取保留的主链)

运行 `mise run sdk:test:component-integration` 可验证受控 Claude 对端与保存的 JSONL 主链，包括压缩、文件身份、分页漂移和消费失败。

## 恢复身份验收

遇到恢复失败时，按版本检查、预检、只读探针和返回前复核四个环节定位。检查错误类别即可，诊断中应避免输出原生状态响应中的账户和配置。[错误与验收场景](../../../harness/modules/claude/design.md#恢复身份验收)

## 工具事件映射

展示工具名时保留 Claude 的原生名称。需要按动作类别或 MCP server 分组时，使用事件的 `kind` 和 `provider`。[Claude 工具映射](../../../harness/modules/agent/events.md#provider-映射)
