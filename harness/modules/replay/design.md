---
type: Module Design
title: Replay 录制与回放架构
description: 定义 Replay、SDK 和官方 driver 的职责，以及各动作的输入、产物和验收入口。
status: stable
---

# Replay 录制与回放架构

Replay 为多语言 SDK 测试提供原生协议对端。录制时，SDK 发起业务操作，Replay 在 SDK 与 Agent 之间采集双向消息。回放时，同一个 SDK 或另一个消费者向 mock 发送请求，mock 按材料匹配请求并交付响应。业务断言由发起操作的 SDK 宿主或官方 driver 负责。SDK 的生产会话独立于 Replay。

| 设计问题 | 合同 |
| --- | --- |
| 如何导入来源、准备隔离环境并协调多连接？ | [Fixture 与 execution](fixture.md) |
| 一条原生消息怎样成为录制材料？发布途中失败如何恢复？ | [录制与发布](record.md) |
| 原始字节、历史、哈希和执行回执分别归谁？如何兼容旧格式？ | [材料格式与所有权](material.md) |
| 哪些请求 ID 可以重绑定？何时可以半关闭？怎样判断整体通过？ | [严格 mock](mock.md) |
| 录制和回放为哪些 SDK 用户流程提供证据？ | [SDK 共同验收](../../acceptance/validation-cases.md) |
| 官方业务断言、材料验证和显式采用各需要哪些证据？ | [官方验证与采用](verification.md) |

## 入口与职责

CLI 负责进程、标准流和退出状态。CLI 与 Go 库共用 prepare、record、mock 和 export 的合同。Go 库还提供进程内 mock，启动时返回实际 execution 环境，收尾时返回连接及 execution 报告。官方录制、验证和 driver 编排通过 CLI 工作。

## 行为与录制身份

执行由 provider、行为键、变体和合同版本标识。CLI 与库只按行为键选择执行项。含具名变体时必须以 `key[variant]` 或独立的 variant 参数指定变体。材料 ID 可用于查询来源，不能作为执行选择器。行为目录声明每个执行项的断言和材料引用。Replay 用材料引用读取 `behavior/drivers.json` 的输入模板与 `behavior/bindings` 的原生路径，生成并冻结计划。计划中的 `caseId` 和 `storyId` 保留录制来源。多个执行项可以复用同一份材料，各自仍须证明所选断言。

版本化准入清单独立选择必需的执行项。验收报告绑定清单摘要、SDK 版本和实际材料哈希。调整清单只改变本次验收范围。读取历史录制时保留原字节和来源，按当前执行身份、驱动合同及材料摘要核对复用资格。

## 领域模型

| 概念 | 定义 |
| --- | --- |
| Fixture | 由 prepare 创建、由调用方管理和删除的运行环境与持久数据根；不是 Agent 原生 session。 |
| Initial source | prepare 选择的 case、plan 或已有 recording；只决定初始状态，不限制后续动作。 |
| Recording package | fixture 中由 material ID 命名的持久包，包含一次成功采集的材料核心，以及引用该材料的 execution、record 和 verification 证据。 |
| Material | recording package 内封闭、不可变的回放输入，包含唯一 material plan、source 原件、manifest、raw、规范历史和来源闭包。 |
| Current recording | fixture 当前选中的唯一 recording package；verify、mock 和 export 以其中的 material 为输入，record 成功时替换它。 |
| Action execution | 一次 record 或 mock 产生的 execution，具有独立 descriptor、overlay、receipt 和失败证据。 |
| Action result | record 或 mock 返回的连接/execution 状态、材料及证据路径。 |
| Receipt | 连接或进程的持久结果，记录协议、退出、清理和诊断。 |
| Verification | 一次官方验证的事实与结论，绑定精确 material、driver 身份及实际参与的 mock execution；不拥有协议连接或 execution。 |
| Admission | 把具备资格的材料显式归档并写入默认 case 库的动作。 |
| Export | 把 current recording 中封闭 material 的原字节复制到 fixture 外的只读导出动作。 |

Recording package 是 fixture 与私有归档共用的持久结构，最终 case 只发布 material。material 封闭后，
后续 execution、record 和 verification 只在该 package 内追加自己的证据域；
每个文件只有一个 owner，material 不记录派生证据或运行目录。

Material 是回放输入，不必先经过 verify。Verified 是精确 material 上的独立证据，
不是 material 的固有类型，也不会随着 current recording 切换而转移。

## 命令与数据边界

| 命令 | 数据选择 | 主要产物 | 是否改变 current recording |
| --- | --- | --- | --- |
| `prepare` | `--case`、`--plan` 或 `--recording` | fixture、环境基线、初始 material | 初始化，可设置一次 |
| `agent record` | 仅 fixture 中的 record source 和 fixture 设置 | execution、成功后的新 material | 成功时原子替换 |
| `official record` | fixture 中的官方 case/binding 和 record source | driver 事实、record execution/material 引用 | 由 agent record 成功发布时替换 |
| `official verify` | 仅 fixture 中的 current recording | driver 事实、mock execution 引用、verification 证据 | 否 |
| `agent mock` | 仅 fixture 中的 current recording | execution、协议与进程 receipt | 否 |
| `export` | 仅 fixture 中的 current recording | fixture 外的完整 material | 否 |

agent record/mock 和 official record/verify 不接受 `--case`、`--plan` 或 `--recording`，也不接受
直接指向材料的路径。所有材料选择已经在 prepare 完成。`agent mock` 不接受 Agent 版本
查询或元命令。

agent record、official record 的 `--cmd` 和 `--` 后参数只描述本次真实 Agent 启动，
远程连接参数描述已有服务，不改变 fixture 的
source 或 current recording。mock 的连接和超时参数属于本次 execution；verify 的
超时属于本次验证，不创建连接或 execution。

## 验收

通过公开 CLI 或库入口验收下列场景。SDK 宿主负责业务断言，Replay 分别记录协议执行和材料发布的事实。[测试分层](../../principles/testing.md)

| 场景 | 通过条件 |
| --- | --- |
| 来源独立与跨目录复用 | prepare 后删除原输入仍可执行。export 后删除原 fixture，在新目录重新 prepare、mock、export，核对材料库存和字节一致。 |
| 录制途中失败 | 分别在发布 material、替换 current 和交付最终通知时中断。恢复后能根据持久事务确定已提交的材料、保留失败证据，重试不会重复采用。 |
| 宿主与多连接 | 同一 fixture 的两个独立宿主从读取 route 前开始串行。一次 execution 的声明连接可按计划加入，各自的 EOF、退出和清理均进入最终汇总。 |
| 严格匹配与半关闭 | 核对帧顺序、请求关联及握手。提前 EOF、多余字节、取消、超时和清理错误各有可辨认的失败结果。正常半关闭后持续读至 EOF，再检查所有连接的终态。 |
| 材料完整与格式兼容 | 拒绝错 ID、坏哈希、缺失文件、越界引用与未知格式。按旧合同导入并原字节导出受支持的旧材料。分别检查录制历史、派生历史和执行环境。 |
| 官方验证与采用 | 用相同材料分别运行普通 mock 和官方 verify。验证只引用本次 driver 的业务结果、execution 和全部连接。采用只归档审核选定的证据，最终发布精确的 material。 |
