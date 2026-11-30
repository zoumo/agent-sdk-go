---
type: Module Design
title: Claude 统一适配器
description: 定义 Claude adapter 与原生 Session 之间的身份、实时观察和回答权限边界。
status: stable
---

# Claude 统一适配器

Claude adapter 将一个原生 Claude Session 暴露为一个 `agent.Session`。Core 管理 Session 的创建准入，每个 Session 独占 CLI 进程、实时观察流和仍可回答的原生请求。[Core 与 Session 设计](../agent/design.md) · [Claude 原生协议与兼容性](native-protocol.md)

| 操作 | adapter 对调用方的保证 |
| --- | --- |
| 创建或恢复 | 新建时从原生 claim 响应取得 Session ID。恢复时先确认保存材料，再用只读状态查询核对原生 ID 和工作目录，返回前复核 transcript 身份。[身份确认](#身份确认) |
| 观察 | 消息与思考按可识别的原生 content block 交付；一次 response 可以产生多条完整事件。每个工具结果与原调用关联。[实时条目身份](item-identity.md) · [工具身份映射](../agent/events.md#provider-映射) |
| 回答或关闭 | adapter 将原请求绑定到不透明的交互引用。URL 交互在同一 Session 和 MCP 服务的原生完成通知到达后结算；等待期间关闭 Session 会使请求过期。[交互与回答权限](../agent/design.md#交互与回答权限) |

恢复后的实时流只交付当前附着的新观察。调用方需要保存记录时，可在原生层独立查询 transcript。

## 身份确认

新建时，adapter 在发送第一条业务输入前，通过原生 claim 确认工作目录并取得 Session ID。恢复时，调用方须提供原有 Session ID、绝对配置目录和工作目录。启动前的元数据必须完整，保存的 ID、目录和普通 transcript 文件须与请求匹配。

进程启动后，adapter 在同一连接上发送带请求 ID 的只读状态查询，只接受对应响应中唯一的 Session ID 和工作目录。通知、初始化成功或历史记录均不足以确认恢复。状态响应中的其他账户和配置字段不进入统一事件。返回 Session 前再次核对保存材料的文件身份与目录，允许正常追加记录。恢复期间出现身份冲突、材料替换或探针失败时，关闭本次进程并报告失败。旧 Session 的回答句柄随旧附着失效。
