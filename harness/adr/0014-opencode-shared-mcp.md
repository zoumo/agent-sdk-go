---
type: Decision
title: OpenCode Server 同一 Location 内的 MCP 配置共享
description: 说明共享注册对工具和凭据的影响、适用的部署边界及改用原生会话注册的条件。
status: stable
x-agent-sdk-go-decision-status: accepted
x-agent-sdk-go-decision-date: "2026-12-19"
---

# OpenCode Server 同一 Location 内的 MCP 配置共享

## 决策

暂时接受同一 OpenCode Server、同一 Location 内的 MCP 配置共享。这样多个 Session 可以在同一工作目录复用服务和工具，代价是宿主必须管理整个 Location 的信任边界。需要独立保管凭据或允许互不信任的客户端自行管理工具时，按信任域部署独立的 Server，隔离服务配置、凭据来源和访问权限。分别创建 Core 或连接同一服务两次仍会共享注册表。

## 注册与调用

调用方在 Open 和 Resume 时提供本次附着的[外部 MCP 服务列表](../modules/agent/session-options.md#外部-mcp-服务)。[OpenCode v2.6.4 协议](https://raw.githubusercontent.com/anomalyco/opencode/v2.6.4/packages/protocol/openapi.json)按 Location 列出注册项（`GET /api/mcp`），按 Location 和服务名添加、替换或删除注册项（`PUT`、`DELETE /api/experimental/mcp/{server}`）。Session 权限约束工具调用，注册表仍由 Location 持有。

- **同名覆盖。** A 注册 `report`，B 用另一份 Authorization 注册同名服务。B 替换了 A 的配置。即使 A 仍获准调用 `report`，后续请求也可能带上 B 的凭据。A 关闭时按名称删除还会误删 B 的注册。
- **异名可见。** 为两次附着分配不同的注册名可避开覆盖。Location 管理接口仍可列出两项，权限宽松的会话可能发现并调用两组工具。请求携带的 Session ID 只能关联调用，凭据归属要看 MCP 实际收到的认证信息。

## 受控会话的边界

宿主明确选择受控部署后，才可在共享 Location 下发私有配置。宿主须能约束所有客户端、子会话和恢复路径。注册前确认每个会话默认拒绝 SDK 保留名称下的工具，只放行当前附着独有的注册名。最终列表为空的会话也要执行拒绝规则。撤销时只清理能证明归属的注册项。

如果其他客户端可以改写注册或权限、接管原会话或新建无限制的会话，独有名称和权限规则只能约束受控会话。无法确认上述部署条件时，在发送私有配置前拒绝该请求。宿主仍可使用允许整个 Location 共享的预配置工具。

## 上游跟踪与替代条件

截至 2026-12-19，按会话注册 MCP 的 [PR #52305](https://github.com/anomalyco/opencode/pull/52305) 已关闭且未合并，按会话选择服务的 [Issue #37168](https://github.com/anomalyco/opencode/issues/37168) 已以 `not_planned` 关闭。即使可按会话筛选工具，同名注册仍可能共用凭据。

升级 OpenCode 时复查上述讨论、后续变更和目标版本的官方 OpenAPI。若发布的 Server API 支持按 Session 绑定独立配置及凭据，并能独立替换和释放，按以下步骤复验。

1. 在隔离环境中启动目标版本，同一 Location 创建 A、B、C。A 和 B 使用相同逻辑名、不同测试凭据，C 传空列表。另用独立客户端接入原会话并创建无约束会话，检查注册可见性和调用权限。
2. 检查工具发现，分别尝试 A、B 调用自己的工具和对方的工具，以及 C 和无约束会话调用两者。核对实际尝试、工具结果与 MCP 接收端记录的 Session ID、工具名、脱敏凭据标签和次数。只有授权调用能到达对应端点。缺少调用尝试时将该项记为未验证。
3. 轮换 A 的凭据，覆盖断线恢复、服务重启、旧附着关闭与新附着重叠，再执行上述检查。确认 A 使用新凭据、B 的工具和凭据保持正确，旧注册无法再被调用。

只有原生机制通过这些检查并保留调用方依赖的工具名，才用它替代共享注册方案，以后继 ADR 记录适用版本和迁移边界。仅有提案、ACP 专用能力或发现列表过滤时，继续沿用本决策。
