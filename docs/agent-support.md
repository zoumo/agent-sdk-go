---
type: Development Standard
title: Agent 版本支持列表与演进策略
description: 每个 Provider 的支持区间、版本证据和录制基线规则。
status: stable
tags: [compatibility, replay]
---

# Agent 版本支持列表与演进策略

选择与所用 SDK **同一 tag 或提交**的本页。每个 Provider 只有一个支持区间，原生客户端和统一适配器共用。升级时执行[升级流程](agent-upgrade.md)。具体能力、平台、传输和实验选项仍由各自的[协议合同](../harness/index.md)定义。

## 支持列表

以下四个区间首次登记时两端相同。使用低于表中下限的 CLI 或远端服务时，请先升级到对应版本。每次升级同步更新本表、基线记录和材料来源。历史会话的读取规则见各 Provider 合同。

| Provider | 最低支持版本 | 最新验证版本 | 运行条件 |
|---|---|---|---|
| Claude Code | 2.1.341 | 2.1.341 | [本地启动](../client/claude/version.go)检查 CLI 版本。[历史数据](../harness/modules/claude/native-protocol.md)按记录格式读取。 |
| Codex | 0.179.0 | 0.179.0 | 核对实际 [app-server](../harness/modules/codex/native-protocol.md) 身份，按握手协商。0.177.3 是类型生成输入。 |
| Pi | 1.10.0 | 1.10.0 | [原生 RPC](../harness/modules/pi/native-protocol.md)按协议协商。需要 Session 扩展的操作还检查版本与就绪状态。 |
| Antigravity | 1.6.1 | 1.6.2 | macOS arm64 上的 [agy acp](../harness/modules/antigravity/native-protocol.md)，协商 ACP v1。 |

## 首次基线记录

首次登记的支持区间与录制基线见 [PR #221](https://github.com/zoumo/agent-sdk-go/pull/221)。

2026-12-19 在 macOS arm64 上验证。升级前各 Provider 分别维护启动限制、协议来源和录制版本，尚未登记统一区间。Claude 沿用现有启动下限，Pi Session 扩展下限从 1.9.0 升到 1.10.0。Codex 与 Antigravity 按表中版本维护和复现问题。旧版数据继续遵循各自的读取与恢复合同。

[固定索引](../replay/data/index.json)列出 Claude 40、Codex 44、Pi 26、Antigravity 32 份新采集材料及采用摘要。[内置清单](../replay/data/builtin/manifest.json)记录来源提交和文件摘要。常规录制使用 `group/free-worker`，模型切换另用 `group/kimi` 或 `group/glm`。Antigravity 音频、PDF 和视频使用 Gemini 3 Flash Preview。Pi 的思考等级只验证 CLI 设置回执。独立真实入口验证使用 `group/worker` 和受控 MCP 服务。

## 升级记录

### Antigravity [1.6.1, 1.6.2]（2026-12-23）

- 区间保持最低版 1.6.1，将最新验证版从 1.6.1 推进到 1.6.2；不提升下限，无迁移要求。升级原因是隔离 HOME 的官方登录录制需要访问原 macOS 登录 Keychain，用户在 1.6.2 上完成真实录制后要求继续使用 1.6.2。
- 实际验证身份为 macOS arm64 `agy 1.6.2`（CLI 入口 SHA-256 `04619c2834a778b93e775558a5468b54d4e8af3b73a9c3d8ac183c12974f52fa`，解析后的可执行文件 SHA-256 `9c31842f91de3cdf2ea6569debb2d22784ba75cefe0d7fc010c1153be94e2acd`；1.6.1 可执行文件 SHA-256 `dac8e7543ff4327494157505beac2f0ceb9f4f36c8a2040a7508da451c3c202f`）。1.6.1 与 1.6.2 均通过 Antigravity 原生 MCP 受控回环模型矩阵（modern/dual × stdio/HTTP × Open/Resume，共 8 格），覆盖启动、完整轮次、会话恢复和退出。命令、逐格输出与证据边界见[升级验证记录](agent-validation/2026-12-23-antigravity-1.6.1-1.6.2.md)。
- 1.6.2 另以官方登录和 `gemini-helium` 完成 `SDK-CASE-044` 真实录制：main/probe、关闭、指定 effort 恢复、原生 model/effort 回读与续问通过，初始和确认认证状态均为 0 且未触发交互登录，Keychain 桥接校验通过，凭据扫描通过，退出与清理完整。
- 采用材料为 [d01442c22e6e44f7479de8c9](../replay/data/antigravity/SDK-US-001/SDK-CASE-044/d01442c22e6e44f7479de8c9/material.json)：material `05667b89c464522c02fe4297e3063df9`，materialSHA256 `72e0f1a5f0137d8b620e57e7e5762c2559ec6bb69bb4d486fc814a18b7af3603`，adoptionSHA256 `4a01a188d91b63bddc27765752bd9ac650f3df64414a15809d9e93a43ef4d205`。候选先通过 `official verify` 的严格协议、业务断言、完整消费与清理检查，再显式采用；删除且仅删除 Antigravity 044 的 `resume-effort` waiver，保留 065 的版本化 waiver，Required 48 项、132 条断言不变，旧 1.6.1 材料继续保留。
- Go SDK 固定录制仿真通过；内置快照为 145 materials / 260 coverage entries，归档大小 2305986 字节，SHA-256 `c205e595c9c969778b35c715d73a2bfa32546c16df4325324a451450aeabc444`。`mise run check` 与定向 race 通过，详见[升级验证记录](agent-validation/2026-12-23-antigravity-1.6.1-1.6.2.md)。

Codex 普通命令审批未提供 `decline`。旧 011 曾发送请求未列出的答案，现退出有效集合。历史来源见 [0.166.0 的采集计划](../replay/data/codex/SDK-US-003/SDK-CASE-011/90489a5ad8758b6e97ddb434/plan.json)。[历史准入清单 v1.1](../replay/data/behavior/admission-v1.1.json) 中的 062 单独验证取消命令并结束当前轮次。其他 Provider 仍分别验证拒绝命令。

## 如何解释区间

- **最低支持版本**（`minimumSupportedVersion`，下文记作 L）是该 SDK 承诺支持的最早 Agent 版本，也是整套有效录制首次建立或最近一次整体刷新的目标版本。
- **最新验证版本**（`latestVerifiedVersion`，记作 H）是该 SDK 完成升级验收的最高 Agent 版本。始终满足 L ≤ H。首次只验证一个版本时 L = H。
- **L 至 H，含两端**按区间承诺支持。重点验证两端。验收记录列出实际执行的版本，中间版本按相同标准受理缺陷。每个行为有测试结果，整行只有一个版本结论。
- **低于 L** 已退出当前支持范围。已有启动检查按原生合同执行。历史会话的迁移、读取和恢复按数据合同处理，提升运行下限不自动删除旧数据或取消读取保证。
- **高于 H** 尚未验证，允许在满足原生启动与协商条件时尝试使用。H 只管支持声明，禁止将 H 用作拒绝启动的上限。
- 以实际处理请求的 Agent 进程或远端服务为准。按该 Provider 有文档依据的版本顺序比较，禁止直接按字符串排序。预发布、无法识别或无法排序的构建仅记录实测身份，待合同明确后再纳入区间。连接时仍须检查权限、特性开关、协商能力和扩展就绪状态。

## 如何演进

优先适配上游新稳定版。保持一套实现。统一解析、可选字段、能力协商或同一状态机足以覆盖新旧行为时保留 L。若旧版需要长期并存两套协议流程、生命周期状态机或妨碍新合同实现，在变更中说明具体冲突及受影响用户，整体提升 L。主版本号变化本身只触发验证。

| 条件 | 区间处理 | 有效录制处理 |
|---|---|---|
| 首次建立支持 | 选定 L，完成验收后登记 H | 在 L 全量录制 |
| 新版通过，旧版仍满足合同 | 保持 L，推进 H | 沿用，按覆盖缺口增录或替换 |
| 修复后两端均通过 | 保持 L，推进 H | 保留旧回归证据，补充能捕获差异的样本 |
| 决定结束旧版支持 | 选定新 L，验证新两端 | 在新 L 全量重录，随下限一次交付 |
| 目标验证失败、缺项或跳过 | 保留已发布结论，候选版本待定 | 保留失败证据和原有效基线 |
| 已支持区间内发现破坏 | 披露受影响版本，修复并复验或整体调整区间 | 重现缺陷，按是否提升 L 处理 |

已知失效的版本不能被无条件包含在新声明中。区间内部出现断点时先暂停扩展，验证出错版本和两端。无法统一修复时，优先保留较新的连续区间，执行提升 L 的完整流程。无需为单个操作单列例外版本。

## 录制基线与来源

一次全量刷新覆盖该 Provider 的全部有效录制场景和变体，包含现行准入要求及准入外仍维护的材料。只要 L 提升，即使旧样本仍能回放，也须在新 L 重新采集整套基线。旧材料退出有效集合，可留作历史证据。禁止改写原始版本、摘要或身份来完成迁移。

L 保持不变时，后续可以在区间内补充真实样本。每份材料保留实际采集版本和依赖来源。新增样本不能掩盖最低版本的回归。运行版本区间只有 L 和 H，采集批次由验收记录追溯。

例如从 [V1, V1] 升到 V2。如果同一实现通过两端验收，得到 [V1, V2]，V1 的有效样本继续使用。如果决定整体结束 V1 支持，先在 V2 全量重录和验收，再一次切换到 [V2, V2]。下一次 V2.1 验收通过且 L 不变时，可以直接扩展到 [V2, V2.1]。
