---
type: Module Design
title: Claude 原生协议
description: 定义 stream-json 消息和控制信封的来源、手工维护方式及本地 CLI 兼容范围。
status: stable
---

# Claude 原生协议

## 协议来源与维护

Claude Code 通过 stdio 交换 stream-json 消息。SDK 手工维护消息、内容块、结果、控制请求与响应的类型及编解码规则。各类输入的用途如下。

| 来源 | 采用范围 |
| --- | --- |
| 官方 Python SDK，提交 `f93e29cc951cd5fddcaaed9f3c49c3c38dedd6ab`，对应 CLI 源目标 2.1.302 | 确认消息、内容、结果和控制操作的语义。Python 对象会展平部分字段，读写时须恢复实际信封的嵌套、判别字段和大小写。 |
| 官方 TypeScript SDK 0.3.302 | 交叉核对线上信封、结果变体与字段拼写。声明只供核对，SDK 独立编写原生类型和合成样例。 |
| 官方 TypeScript SDK 0.3.293 | 确定任务、父任务和工具调用的关联字段。统一层据此解释[条目身份](item-identity.md)。 |

## 兼容性

本地进程要求稳定版 Claude Code CLI **2.1.341 及以上**。启动 Session 前检查 CLI 版本，拒绝预发布版、无法唯一解析的版本以及超长输出。**2.1.293** 仅保留为会话历史、关系和回放的基线，不是启动门槛。2.1.302 是审阅消息定义时使用的源目标；来源表的版本不因启动门槛调整而改变。

原生客户端提供本地 stdio 输入、权限与问题回答、MCP elicitation、模型与思考设置及本地历史读取。未知信封和未知字段保留原始 JSON。新增控制操作须单独定义请求、响应和回答权限。成员归属、统一事件和回答引用由 [Claude adapter](design.md) 解释。

## 主会话重命名

原生 `SetTitle` 在当前 stream-json 连接发送 `control_request`。内层为 `{"subtype":"rename_session","session_id":"<已确认的主会话 ID>","title":"<原始标题>","source":"host"}`。`initialize` 不是身份确认。新开取得 `claim_session` 的身份后可派发，无需先发送聊天输入。恢复使用本次附着已确认的身份。Claude 拒绝不匹配的 `session_id`。

匹配 `request_id` 的 `control_response.response.subtype` 为 `success` 即确认原生接受，不要求附加响应内容。`error` 保留原生诊断。明确的 `Unsupported control request subtype`（可带 `: rename_session`）报告能力缺失。此请求不改变 Claude 客户端的启动版本门槛。

Claude 可以裁剪或清理标题。尚无 transcript 时，原生确认并不建立可供查询的历史记录。若需验证持久标题，使用相同主会话 UUID 和明确配置、项目范围调用 `GetSessionInfo`，核对 `CustomTitle`。通知和控制应答不替代独立读回。

## 后台任务与定向停止

适配器默认设置 `CLAUDE_CODE_SDK_READS_SESSION_STATE=1`，保留调用方显式环境设置。已知任务消息包括完整数组 `background_tasks_changed.tasks`、`task_started`、`task_updated.patch` 和 `task_notification`。2.1.341 可先发列表再发开始通知。列表成员可以缺少 `tool_use_id`，之后由同一 task 的开始通知确认。停止时可先收到 `task_updated.patch.status=killed`，随后收到 `task_notification.status=stopped` 及移除任务的列表。

原生 `StopTask` 在当前 stdio 连接上发送 `control_request`，内层为 `{"subtype":"stop_task","task_id":"<原生 task ID>"}`。响应以 `request_id` 关联，成功响应确认原生受理。任务终态由后续或已先到的任务通知独立确认。原生拒绝保留控制错误，明确的不支持响应报告能力缺失。超时或连接丢失沿用原生控制请求的未知结果语义。

## SDK MCP 控制请求

Claude 在 `control_request` 的 `mcp_message` 中携带 `server_name` 和内层 JSON-RPC `message`。宿主通过原始 `ReplyMCP` 应答。外层 `control_response` 使用原控制请求 ID，`response.mcp_response` 携带内层成功或错误和原 JSON-RPC ID。Claude 也把 `notifications/initialized` 包装为原生请求，宿主用同一外层句柄确认。

SDK 宿主 server 的配置随 `initialize.mcpServers` 以 `{"type":"sdk","name":"<name>"}` 声明，工具清单和 claim 中的 `sdk_mcp_servers` 仍按原路径提交。存在 MCP 声明时，启动参数加入 `--await-initialize`。外部声明的 `mcp_servers_applied` 确认和 `--mcp-config` 边界见[外部 MCP 配置](../client/session.md#interface-claude-external-mcp)。

SDK MCP 运行时回调可在 claim 完成前服务已注册的 server。原生端取消仍在运行的请求时，立即取消回调的 context。标记为回放的 SDK MCP 控制不授予运行时回调权限。[SDK MCP 固定材料验收](../../acceptance/validation-cases.md#输入工具审批与问答)

## 升级验收

登记来源版本或提交、原始字节摘要和许可。逐项比较消息方向、必需字段、判别值、嵌套及大小写变化，用独立合成样例覆盖已知和未知消息。分别核对最低支持版本的启动条件、录制中的控制交互和真实 CLI 接点。沿用来源的材料须符合其许可。[测试分层](../../principles/testing.md)
