---
type: Validation Record
title: Antigravity 1.6.1 与 1.6.2 升级验证
description: macOS arm64 上 Antigravity 1.6.1 与 1.6.2 的真实 CLI 矩阵、SDK-CASE-044 录制采用与门禁证据。
status: stable
tags: [compatibility, antigravity, replay, validation]
---

# Antigravity 1.6.1 与 1.6.2 升级验证

2026-12-23，macOS arm64。验证代码提交为 `71e96cd57007c70a627ca3cd50867adf3edf0187`（`fix(replay): reject symlinked macOS keychain sources`）。本记录随后以仅文档变更单独提交，不改变代码、材料、快照或其他构建输入。支持区间和升级决定见[支持列表](../agent-support.md)。

## 验证身份

| Agent | 版本 | CLI 入口 SHA-256 | 解析后的可执行文件 SHA-256 | 说明 |
|---|---|---|---|---|
| Antigravity | 1.6.1 | `dac8e7543ff4327494157505beac2f0ceb9f4f36c8a2040a7508da451c3c202f` | 与 CLI 入口相同 | 直接执行解压出的 CLI 可执行文件 |
| Antigravity | 1.6.2 | `04619c2834a778b93e775558a5468b54d4e8af3b73a9c3d8ac183c12974f52fa` | `9c31842f91de3cdf2ea6569debb2d22784ba75cefe0d7fc010c1153be94e2acd` | 入口为 Homebrew 命令包装器，与 `SDK-CASE-044` 材料绑定的 `cliSHA256` 一致；包装器禁用自动更新后执行实际二进制 |

## 真实 CLI 矩阵

在未设置 `CI` 的环境中，分别以两个 CLI 入口执行：

```sh
ANTIGRAVITY_E2E=1 SDK_REAL_AGENT_E2E=1 \
ANTIGRAVITY_E2E_CLI="$AGY_CLI" ANTIGRAVITY_MCP_E2E_VERSION=1.6.1 \
  mise run sdk:test:system-integration -- antigravity mcp
```

验证 1.6.2 时将 `ANTIGRAVITY_E2E_CLI` 指向表中的 1.6.2 CLI 入口，并将 `ANTIGRAVITY_MCP_E2E_VERSION` 设为 `1.6.2`。该场景使用受控回环 Gemini 模型和 MCP fixture，不调用真实模型服务；覆盖 pure-modern 与 dual 协议 fixture、stdio 与 Streamable HTTP、Open 与 Resume 共八格，检查 fixture 首个方法、协议版本 `2026-07-28`、`tools/call`、返回标记，以及启动、完整轮次、会话恢复和退出。

两端均八格通过，实际输出中的逐格结果和耗时如下（省略测试名与个人路径）：

| 矩阵格 | 1.6.1 | 1.6.2 |
|---|---|---|
| `dual/stdio/open` | PASS (0.28s) | PASS (0.27s) |
| `dual/stdio/resume` | PASS (0.40s) | PASS (0.43s) |
| `dual/http/open` | PASS (0.27s) | PASS (0.27s) |
| `dual/http/resume` | PASS (0.44s) | PASS (0.43s) |
| `modern/stdio/open` | PASS (0.24s) | PASS (0.25s) |
| `modern/stdio/resume` | PASS (0.43s) | PASS (0.39s) |
| `modern/http/open` | PASS (0.25s) | PASS (0.25s) |
| `modern/http/resume` | PASS (0.49s) | PASS (0.43s) |
| 场景合计 | PASS (3.03s) | PASS (2.79s) |
| 包运行 | `ok ... 3.437s` | `ok ... 2.988s` |
| 场景状态 | `status=passed` | `status=passed` |

```text
# Agy 1.6.1
CLI version=1.6.1 sha256=dac8e7543ff4327494157505beac2f0ceb9f4f36c8a2040a7508da451c3c202f
--- PASS: dual/stdio/open (0.28s)
--- PASS: dual/stdio/resume (0.40s)
--- PASS: dual/http/open (0.27s)
--- PASS: dual/http/resume (0.44s)
--- PASS: modern/stdio/open (0.24s)
--- PASS: modern/stdio/resume (0.43s)
--- PASS: modern/http/open (0.25s)
--- PASS: modern/http/resume (0.49s)
PASS
ok  github.com/zoumo/agent-sdk-go/agent/antigravity/tests/e2e 3.437s
SDK system integration: status=passed

# Agy 1.6.2
CLI version=1.6.2 sha256=04619c2834a778b93e775558a5468b54d4e8af3b73a9c3d8ac183c12974f52fa
--- PASS: dual/stdio/open (0.27s)
--- PASS: dual/stdio/resume (0.43s)
--- PASS: dual/http/open (0.27s)
--- PASS: dual/http/resume (0.43s)
--- PASS: modern/stdio/open (0.25s)
--- PASS: modern/stdio/resume (0.39s)
--- PASS: modern/http/open (0.25s)
--- PASS: modern/http/resume (0.43s)
PASS
ok  github.com/zoumo/agent-sdk-go/agent/antigravity/tests/e2e 2.988s
SDK system integration: status=passed
```

## SDK-CASE-044 真实录制与采用

2026-12-23 在 macOS arm64 上使用 Agy 1.6.2（上表 CLI 入口）完成 `SDK-CASE-044` / `session.resume-with-context` 的真实官方登录录制。录制采用原账户 macOS 登录 Keychain 的单文件符号链接隔离桥接，模型为 `gemini-helium`，推理强度为 `medium`，官方 SDK 为 `agent-client-protocol` 1.35.0。

- main 17 帧、probe 21 帧；两者均为 `captureStatus=complete`、`reason=EOF`、`clientEOF=true`、`reaped=true`、`cleanupComplete=true`、`nativeExitCode=0`。
- 认证记录为 `authMode=official-login`、`initialStatus=0`、`loginInvoked=false`、`confirmedStatus=0`；录制隔离回执记录 `credentialBridge.validated=true`（`macos-login-keychain`，`darwin`），材料清单记录 `credentialScan=pass`。桥接仅创建指向原 Keychain 文件的符号链接，不读取、导出或复制 Keychain 内容。
- 候选先通过离线 `official verify` 的严格协议、业务断言、完整消费与清理检查，再显式采用。采用材料为 [`d01442c22e6e44f7479de8c9`](../../replay/data/antigravity/SDK-US-001/SDK-CASE-044/d01442c22e6e44f7479de8c9/material.json)：material `05667b89c464522c02fe4297e3063df9`、materialSHA256 `72e0f1a5f0137d8b620e57e7e5762c2559ec6bb69bb4d486fc814a18b7af3603`、adoptionSHA256 `4a01a188d91b63bddc27765752bd9ac650f3df64414a15809d9e93a43ef4d205`。
- 九条业务断言全部通过：`same-session`、`continuation-result`、`headless-start`、`absolute-cwd`、`resume-model`、`resume-effort`、`execution-start`、`agent-message`、`execution-end`。其中 `resume-effort` 不再豁免；删除且仅删除 `SDK-CASE-044` 的 `resume-effort` waiver，保留 Antigravity 065 的版本化 `execution-failure` waiver；准入版本为 `2.0.4`，Required 48 项、132 条断言不变。
- 内置快照保持 145 materials / 260 coverage entries；归档 2305986 字节，SHA-256 `c205e595c9c969778b35c715d73a2bfa32546c16df4325324a451450aeabc444`。

## 离线门禁

- 在验证代码提交上执行 `mise run check`，退出码 0：`fmt:check`、`lint`（0 issues）、`validate-harness`、`quality`（内置快照 145 materials / 260 coverage entries，归档 2305986 字节且 `check=true`，所有模块校验通过）、全量离线测试（含 Go SDK 固定录制门禁 `TestSimulationGate` 37.71s 通过）和构建均通过；Replay system 250.226s、Replay aggregate 370.058s。
- 在同等代码上执行 `go test -count=1 ./replay/internal/lifecycle ./replay/internal/record` 通过；其中 macOS Keychain 桥接回归覆盖父目录与最终文件的符号链接拒绝、单文件链接与校验、以及启动前复验。
- 上述门禁在代码提交 `71e96cd5` 上执行；本记录和[支持列表](../agent-support.md)的文档提交不改变任何构建输入。

## 证据边界

- 八格矩阵是使用受控回环模型和 MCP fixture 的真实 CLI 集成验证，不调用真实 Gemini 或 Helium 服务，不替代真实模型服务证据。
- `SDK-CASE-044` 是使用真实 Helium 模型路由和官方登录的真实录制证据，只覆盖该场景在 Agy 1.6.2 上的采集与采用；1.6.1 端点由八格矩阵和既有回放材料覆盖。
- 记录不包含 Keychain 内容、登录凭据、代理值或用户私有配置；验证命令中的 `$AGY_CLI` 由执行环境提供。
