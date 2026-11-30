---
type: Guide
title: 统一 Agent 配置、输入与验收
description: >-
  说明调用方如何配置、恢复和使用统一 Session，并定位对应的行为合同。
status: stable
tags: [unified-agent, session, events]
---

<a id="统一-agent-coresession-与事件流"></a>

# 统一 Agent 配置、输入与验收

<a id="分层与依赖"></a><a id="sdk-构造与-core"></a><a id="core-接口"></a><a id="session"></a>
<a id="生命周期与状态"></a><a id="回执"></a><a id="输入操作的-provider-实现"></a><a id="context-inject"></a>
<a id="仅注入上下文"></a><a id="交互与回答权限"></a><a id="错误模型"></a><a id="能力接口"></a>
<a id="历史查询不进入统一能力面"></a><a id="mass-与-sdk-的职责边界"></a><a id="实时观察与关闭"></a><a id="原生历史导入"></a>

会话启停、输入回执与回答权限见 [Core 与 Session](../../harness/modules/agent/design.md)。

<a id="事件流与统一事件"></a><a id="session-附着关闭与原因稳定性"></a><a id="事件信封"></a><a id="事件与-payload"></a>
<a id="工具身份provider-与-kind"></a><a id="工具分块例外"></a><a id="工具状态边界"></a><a id="json-schema-与兼容性"></a>
<a id="provider-映射"></a><a id="与-acp-adapter-的差异"></a>

取流顺序、关闭与重新附着见[实时事件与时序图](../../harness/modules/agent/events.md#事件流与统一事件)。

## 打开与恢复配置

在已启动的 Core 上，以绝对工作目录打开 Session。下面的例子为 Codex 或 Claude 选择人工审批。恢复时把原 Session ID 与本次完整选项交给 `Core.Resume`。Pi 仅支持 `fullAccess`。[权限预设](../../harness/modules/agent/design.md#权限预设)

```go
options := agent.OpenOptions{
    Cwd:                    cwd,
    PermissionPreset:       agent.PermissionPresetManualReview,
    AdditionalSystemPrompt: "修改文件前先说明原因。",
}
session, err := core.Open(ctx, options)
if err != nil {
    return err
}
defer session.Close(ctx)
```

### Restrict local tools

通过 `options.Features.RestrictLocalTools` 请求限制本地工具。打开后读取 `session.EffectiveFeatures()` 查看 adapter 应用的限制。Codex 仍可能提供 `apply_patch`。[各 provider 限制的工具](../../harness/modules/agent/session-options.md#本地工具与追加指令)

### Additional system prompt

将内联文本放入 `AdditionalSystemPrompt`；恢复时再次提供完整文本。Claude 会将其传入进程启动参数，避免在此放入凭据。[追加指令合同](../../harness/modules/agent/session-options.md#本地工具与追加指令)

### 环境配置

<a id="environment-configuration"></a>
<a id="core-进程环境"></a><a id="session-processenv"></a><a id="session-shellenv"></a>

要改变 CLI 启动环境，在具体 adapter 的 Core 配置中传入完整环境。只覆盖本次 Session 自有进程的变量时用 `ProcessEnv`；要向模型执行的 shell 提供变量时用 `ShellEnv`。按 provider 选择支持的作用域，空字符串会把变量设为空。[环境配置与校验](../../harness/modules/agent/session-options.md#进程环境与-shell-环境)

### MCP 配置

<a id="mcp-configuration"></a><a id="mcp-runtime-overlay"></a><a id="runtime-与-session-合成"></a>
<a id="宿主合成-session-的-mcp-配置"></a><a id="adapter-映射"></a><a id="校验生命周期与敏感值"></a>

在宿主中按服务名合成最终的 `MCPServers`，再调用 `Open` 或 `Resume`。同名 Session 项替换整个默认项。每项显式选择 stdio 或 Streamable HTTP；凭据可从受限文件系统读取。需要确认服务就绪时，检查原生连接或工具调用结果。[配置合成与字段映射](../../harness/modules/agent/session-options.md#外部-mcp-服务) · [Go 调用示例](../mcp_example_test.go)

### 会话级模型与 effort

<a id="启动与恢复"></a><a id="运行时更新"></a><a id="adapter-映射-1"></a><a id="不支持的共享配置"></a>

打开或恢复时用 `options.Config.Model`、`options.Config.Effort` 提交原生字面值。会话中需要调整时，先判断 Session 是否实现 `agent.ConfigController`，再通过 `SetConfig` 逐项更新。有先后要求时等待前一项返回。请区分原生接受回执与实际生效的观测证据。[配置更新与回执](../../harness/modules/agent/session-options.md#模型与-effort)

### 能力与功能

用 `session.Capabilities()` 检查该 Session 声明的能力。用 `session.EffectiveFeatures()` 读取这次打开实际应用的功能。需要注入上下文或修改配置时，再检查对应的可选接口。[能力接口](../../harness/modules/agent/design.md#能力接口)

## 输入与内容块

按原顺序构造非空的 `Input.Content`，每个块只选一个分支。图片、音频和内嵌资源的二进制正文使用 Base64 原文。提交前可按 provider 核对格式和 MIME 支持。[内容块映射](../../harness/adr/0006-structured-prompt-content.md) · [输入回执](../../harness/modules/agent/design.md#回执)

## Prompt trace

把 carrier 放在本次提交的 context 中：

```go
ctx = agent.WithTraceContext(ctx, traceCtx)
receipt, err := session.StartOrSteer(ctx, input)
```

使用回执判断提交结果。SDK 的提交 span 只覆盖这次调用，排队后的工作如何关联由原生端决定。[提交追踪与失败边界](../../harness/modules/agent/session-options.md#单次输入的-trace)

## 验收

会话行为见 [Core 与 Session 验收](../../harness/modules/agent/design.md#验收入口)，完整用户流程见 [SDK 共同验收](../../harness/acceptance/validation-cases.md)。维护代码时可分别查阅[包依赖规范](../../docs/architecture.md)、[测试编写规范](../../docs/testing-standards.md)和[测试执行指南](../../docs/testing.md)。
