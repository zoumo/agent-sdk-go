---
type: Validation Record
title: Antigravity 1.6.1 与 1.6.2 升级验证
description: macOS arm64 上 Antigravity 1.6.1 与 1.6.2 的真实 CLI 矩阵、SDK-CASE-044 录制采用与门禁证据。
status: stable
tags: [compatibility, antigravity, replay, validation]
---

# Antigravity 1.6.1 与 1.6.2 升级验证

2026-12-23，macOS arm64。双版本 MCP 矩阵在干净的最终 SDK 提交 `704a6660813c95eaacf094cdc54cb086f4978936`（Go 1.27.4）上执行。支持区间和升级决定见[支持列表](../agent-support.md)。

## 验证身份

| Agent | 版本 | CLI 入口 SHA-256 | 解析后的可执行文件 SHA-256 | 说明 |
|---|---|---|---|---|
| Antigravity | 1.6.1 | `dac8e7543ff4327494157505beac2f0ceb9f4f36c8a2040a7508da451c3c202f` | 与 CLI 入口相同 | 直接执行解压出的 CLI 可执行文件 |
| Antigravity | 1.6.2 | `04619c2834a778b93e775558a5468b54d4e8af3b73a9c3d8ac183c12974f52fa` | `9c31842f91de3cdf2ea6569debb2d22784ba75cefe0d7fc010c1153be94e2acd` | 入口为 Homebrew 命令包装器，与 `SDK-CASE-044` 材料绑定的 `cliSHA256` 一致；包装器禁用自动更新后执行实际二进制 |

矩阵日志的 `CLI version` 行记录入口摘要。用 `ls -l /opt/homebrew/bin/agy` 核对链接指向 `/opt/homebrew/Caskroom/antigravity-cli/1.6.2,5702762789470208/.homebrew-command-wrappers/agy`，再用 `cat /opt/homebrew/bin/agy` 核对包装器执行行。以下三项输出依次对应上表的 1.6.1 入口、1.6.2 包装器和底层二进制。

```text
AGY_CLI_DISABLE_AUTO_UPDATE="true" exec "/opt/homebrew/Caskroom/antigravity-cli/1.6.2,5702762789470208/antigravity"  "$@"
```

```sh
AGY_CLI=/private/tmp/agy-keychain-evidence-1797998395/agy-1.6.1/antigravity
shasum -a 256 "$AGY_CLI" /opt/homebrew/bin/agy /opt/homebrew/Caskroom/antigravity-cli/1.6.2,5702762789470208/antigravity
```

## 真实 CLI 矩阵

在未设置 `CI` 的环境中，分别以两个 CLI 入口执行：

```sh
GIT_CONFIG_GLOBAL=/dev/null ANTIGRAVITY_E2E=1 SDK_REAL_AGENT_E2E=1 \
ANTIGRAVITY_E2E_CLI="$AGY_CLI" ANTIGRAVITY_MCP_E2E_VERSION=1.6.1 \
  mise run sdk:test:system-integration -- antigravity mcp
```

验证 1.6.2 时将 `ANTIGRAVITY_E2E_CLI` 指向表中的 1.6.2 CLI 入口，并将 `ANTIGRAVITY_MCP_E2E_VERSION` 设为 `1.6.2`。该场景使用受控回环 Gemini 模型和 MCP fixture，不调用真实模型服务；覆盖 pure-modern 与 dual 协议 fixture、stdio 与 Streamable HTTP、Open 与 Resume 共八格，检查 fixture 首个方法、协议版本 `2026-07-28`、`tools/call`、返回标记，以及启动、完整轮次、会话恢复和退出。

### 最终 SDK 提交 `704a6660`

| 矩阵格 | 1.6.1 | 1.6.2 |
|---|---|---|
| `dual/stdio/open` | PASS (0.50s) | PASS (0.40s) |
| `dual/stdio/resume` | PASS (0.80s) | PASS (0.67s) |
| `dual/http/open` | PASS (0.45s) | PASS (0.40s) |
| `dual/http/resume` | PASS (0.71s) | PASS (0.68s) |
| `modern/stdio/open` | PASS (0.42s) | PASS (0.36s) |
| `modern/stdio/resume` | PASS (0.70s) | PASS (0.70s) |
| `modern/http/open` | PASS (0.47s) | PASS (0.39s) |
| `modern/http/resume` | PASS (0.70s) | PASS (0.73s) |
| 场景合计 | PASS (5.11s) | PASS (4.55s) |
| 包运行 | `ok ... 5.566s` | `ok ... 4.794s` |
| 场景状态 | `status=passed` | `status=passed` |

### 历史矩阵 `d981f80196ea5751918e6583499fb6d3aa8524b7`

| 矩阵格 | 1.6.1 | 1.6.2 |
|---|---|---|
| `dual/stdio/open` | PASS (0.36s) | PASS (0.45s) |
| `dual/stdio/resume` | PASS (0.62s) | PASS (0.61s) |
| `dual/http/open` | PASS (0.33s) | PASS (0.36s) |
| `dual/http/resume` | PASS (0.52s) | PASS (0.53s) |
| `modern/stdio/open` | PASS (0.31s) | PASS (0.34s) |
| `modern/stdio/resume` | PASS (0.60s) | PASS (0.62s) |
| `modern/http/open` | PASS (0.36s) | PASS (0.38s) |
| `modern/http/resume` | PASS (0.60s) | PASS (0.68s) |
| 场景合计 | PASS (3.99s) | PASS (4.33s) |
| 包运行 | `ok ... 4.192s` | `ok ... 4.528s` |
| 场景状态 | `status=passed` | `status=passed` |

## SDK-CASE-044 真实录制与采用

2026-12-23 在 SDK 提交 `376c2001` 上使用 macOS arm64 的 Agy 1.6.2（上表 CLI 入口）完成 `SDK-CASE-044` / `session.resume-with-context` 的真实官方登录录制。录制采用原账户 macOS 登录 Keychain 的单文件符号链接隔离桥接，模型为 `gemini-helium`，推理强度为 `medium`，官方 SDK 为 `agent-client-protocol` 1.35.0。

- main 17 帧、probe 21 帧；两者均为 `captureStatus=complete`、`reason=EOF`、`clientEOF=true`、`reaped=true`、`cleanupComplete=true`、`nativeExitCode=0`。
- 认证记录为 `authMode=official-login`、`initialStatus=0`、`loginInvoked=false`、`confirmedStatus=0`；录制隔离回执记录 `credentialBridge.validated=true`（`macos-login-keychain`，`darwin`），材料清单记录 `credentialScan=pass`。桥接仅创建指向原 Keychain 文件的符号链接，不读取、导出或复制 Keychain 内容。
- 候选先通过离线 `official verify` 的严格协议、业务断言、完整消费与清理检查，再显式采用。采用材料为 [`d01442c22e6e44f7479de8c9`](../../replay/data/antigravity/SDK-US-001/SDK-CASE-044/d01442c22e6e44f7479de8c9/material.json)：material `05667b89c464522c02fe4297e3063df9`、materialSHA256 `72e0f1a5f0137d8b620e57e7e5762c2559ec6bb69bb4d486fc814a18b7af3603`、adoptionSHA256 `4a01a188d91b63bddc27765752bd9ac650f3df64414a15809d9e93a43ef4d205`。
- 九条业务断言全部通过：`same-session`、`continuation-result`、`headless-start`、`absolute-cwd`、`resume-model`、`resume-effort`、`execution-start`、`agent-message`、`execution-end`。其中 `resume-effort` 不再豁免；删除且仅删除 `SDK-CASE-044` 的 `resume-effort` waiver，保留 Antigravity 065 的版本化 `execution-failure` waiver；准入版本为 `2.0.4`，Required 48 项、132 条断言不变。
- 内置快照保持 145 materials / 260 coverage entries；归档 2305986 字节，SHA-256 `c205e595c9c969778b35c715d73a2bfa32546c16df4325324a451450aeabc444`。

macOS 桥接依赖同一用户在运行期间保持账户目录及 Keychain 路径稳定。启动前复验结束后，CLI 仍按路径访问文件，同一用户并发替换父目录可能改变链接目标。

## 本轮离线验证

在提交 `704a6660` 对应的源码上构建 `agent-replay`，通过 `AGENT_REPLAY_BIN` 指定该二进制。使用合成代理凭据运行 `TestAgentRecordProtectsProxyCredentials` 两轮，每轮 7 项全部通过，包括 `frame-limit` 和 `protocol-limit`。另通过 `fmt:check` 和 `lint`（0 issues）。

`f5f1f3a3` 三包 race 复现命令及 `../verify3/.artifacts/race-serial.log` 实际结果：

```sh
GIT_CONFIG_GLOBAL=/dev/null mise exec -- go test -race -p=1 -count=1 \
  ./replay/internal/lifecycle ./replay/internal/official ./replay/internal/record
```

```text
ok  	github.com/zoumo/agent-sdk-go/replay/internal/lifecycle	57.713s
ok  	github.com/zoumo/agent-sdk-go/replay/internal/official	4.947s
ok  	github.com/zoumo/agent-sdk-go/replay/internal/record	8.232s
```

- `f5f1f3a3`（Go 1.27.4）：macOS arm64 和断网 Docker Linux amd64 的三个包定向测试均通过，覆盖 CI 失败用例和恢复的两项测试。合成 Keychain 桥接的四种启动前异常场景通过。
- `d981f801`：`mise run lint` 报告 0 issues，`mise exec -- go test ./replay/internal/official` 通过。该提交的完整门禁尚未确认。

## 历史离线门禁

- 在 `71e96cd57007c70a627ca3cd50867adf3edf0187` 上执行 `mise run check`，退出码 0：`fmt:check`、`lint`（0 issues）、`validate-harness`、`quality`（内置快照 145 materials / 260 coverage entries，归档 2305986 字节且 `check=true`，所有模块校验通过）、全量离线测试（含 Go SDK 固定录制门禁 `TestSimulationGate` 37.71s 通过）和构建均通过；Replay system 250.226s、Replay aggregate 370.058s。
- 在同等代码上执行 `go test -count=1 ./replay/internal/lifecycle ./replay/internal/record` 通过；其中 macOS Keychain 桥接回归覆盖父目录与最终文件的符号链接拒绝、单文件链接与校验、以及启动前复验。

## 证据边界

- 八格矩阵是使用受控回环模型和 MCP fixture 的真实 CLI 集成验证，不调用真实 Gemini 或 Helium 服务，不替代真实模型服务证据。
- 用户指定 Agy 1.6.2 为 `SDK-CASE-044` 录制版本。移除 `resume-effort` 豁免的直接证据来自该版本的官方登录 Helium 录制。1.6.1 的既有录制和八格矩阵均未在恢复时指定推理强度，因此 1.6.1 端点的 `resume-effort` 尚未直接验证。
- 记录不包含 Keychain 内容、登录凭据、代理值或用户私有配置；验证命令中的 `$AGY_CLI` 由执行环境提供。
