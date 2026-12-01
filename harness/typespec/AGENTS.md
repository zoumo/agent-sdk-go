---
type: Agent Instructions
title: TypeSpec 合同维护规则
description: 规定 Core、Session、值类型与实时事件合同的归属和校验方式。
status: stable
generated: { by: "codex/gpt-6", at: "2026-11-30T15:19:28Z" }
---

# TypeSpec 合同维护规则

写入合同前遵循 [harness 写入授权](../AGENTS.md#写入授权)。修改声明时按下表选择所属文件，保持 `AgentSDK` 命名空间，从 [main.tsp](main.tsp) 编译完整合同。

| 声明 | 用途 |
| --- | --- |
| [Core 与 Session 接口](../modules/agent/core.tsp) | Core 启停与打开 Session、当前附着上的操作、能力与回执。句柄上的调用表示进程内逻辑操作。 |
| [事件](../modules/agent/events.tsp) | 实时事件信封及按 type 绑定的 payload 分支。 |
| [示例](../modules/agent/event-examples.tsp) | `AgentSDK.Examples.EventExamples` 的 `@example` 覆盖实时事件和内容块。新增分支时更新此处。 |
| [值类型](../modules/agent/values.tsp) | JSON 值、内容块和交互请求与回答。 |

下游通过包名 `@zoumo/agent-sdk-typespec` 导入 Core、事件与值类型。示例入口为 `@zoumo/agent-sdk-typespec/examples`，TypeSpec 从该入口读取示例，Node.js 从同一入口导入 `exampleSerialization`。新增或移动源文件时须保留这些公开入口。

Markdown 模块设计补充身份归属、排序、结算和跨字段校验。TypeSpec 表达逻辑接口和已经定义的 JSON 值；它不指定网络传输。变更原生协议时，查阅相应提供方的来源与兼容合同。[Claude](../modules/claude/native-protocol.md) · [Codex](../modules/codex/native-protocol.md) · [Pi](../modules/pi/native-protocol.md) · [Antigravity](../modules/antigravity/native-protocol.md)

修改 Markdown 引用时检查[引用边界](../AGENTS.md#okf-文档与引用)。修改声明或示例后，完整合同须编译通过且无警告。每个实时事件与内容块分支至少有一个可序列化的示例。
