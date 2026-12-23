# Agent SDK drivers

`drivers/` 包含 `official record`、`official verify` 使用的官方 SDK driver。
driver 通过官方 SDK 执行一个 case 并给出业务断言；Go 工具负责 case 选择、
隔离环境、协议对端、进程管理和回执。

`agent mock` 消费者只使用 `agent-replay` 二进制，不需要安装本目录的 driver、
官方 SDK、Python 或 Node.js。

## 布局

| 路径 | 内容 |
| --- | --- |
| `codex/rust/` | Codex 官方 Rust SDK driver、上游源码 pin 和安装器 |
| `claude/typescript/` | Claude 官方 TypeScript SDK driver |
| `pi/javascript/` | Pi 官方 TypeScript RpcClient 与原生 stdio 扩展 driver |
| `antigravity/javascript/` | Antigravity ACP v1 原生 stdio driver |

## 构建与测试

准备仓库的 mise 工具链、Rust 1.99.1、C/C++ 工具链（Linux 上含 `pkg-config`、OpenSSL 和 D-Bus 开发包）、`curl`、`tar`、`shasum`、`patch`、Node.js 22+ 和 npm。Python 3.11+ 运行仓库测试和打包脚本。首次联网准备时，在仓库根目录运行以下命令，并将固定源码归档留给离线构建。

```sh
mise install
mise exec -- go mod download
rustup toolchain install 1.99.1 --profile minimal
replay/drivers/codex/rust/install.sh /absolute/new-source-cache --fetch
export CODEX_SOURCE_ARCHIVE=/absolute/new-source-cache/codex.tar.gz
export CARGO_NET_OFFLINE=true
npm ci --prefix replay/drivers/claude/typescript --ignore-scripts --omit=optional --no-audit --no-fund
mise run replay:bundle
```

默认输出目录为 `.artifacts/replay/bundle`，包含 `agent-replay` 和四个 driver。
如果默认目录已存在，用 `mise run replay:bundle -- --output DIRECTORY` 指定新目录。
设置平台专用的 `CARGO_TARGET_DIR` 可复用 Rust 编译缓存。

如需在独立前缀单独编译并安装 Codex Rust driver（构建目录必须是新目录；首次联网下载源码和 Cargo 依赖，离线构建时同样设置 `CODEX_SOURCE_ARCHIVE` 与 `CARGO_NET_OFFLINE=true`）：

```sh
replay/drivers/codex/rust/install.sh /tmp/replay-rust-build /tmp/replay-rust-install
```

Pi driver 的 `prepack` 只补充许可证；扩展使用目录内冻结的录制来源，与 Go SDK
运行时扩展分开维护。用以下命令单独打包 Pi driver。

```sh
npm pack ./replay/drivers/pi/javascript --offline --pack-destination /absolute/output
```

## 官方 SDK 环境

录制时，Replay 将当前进程的 `HTTP_PROXY`、`HTTPS_PROXY`、`ALL_PROXY`、`NO_PROXY` 及其全小写形式分别原样传给录制 agent。代理值不写入夹具环境配置。Replay 不扫描、脱敏或拦截代理值及其中的密码。若 agent 主动输出这些内容，协议记录或日志会保留原文。

### 安装 Claude driver

使用 Node.js 22 或更新版本。从同一 SDK Release 取得 `agent-replay` 和 Claude tarball，
或使用同一源码构建的产物。tarball 已包含锁定的官方 SDK 和运行依赖。

```sh
npm install --offline --ignore-scripts --omit=optional \
  --prefix /absolute/claude-driver /absolute/agent-sdk-testify-claude-0.1.0.tgz
export PATH="/absolute/claude-driver/node_modules/.bin:$PATH"
command -v agent-sdk-testify-claude
```

确认输出为 `/absolute/claude-driver/node_modules/.bin/agent-sdk-testify-claude`。
如果 PATH 上还有同名旧脚本，将上述安装目录放在它前面。

`official record` 仍使用 `--cmd` 指定的 Claude Code CLI。
`official verify` 使用 Replay 的公开 mock。
业务报告记录当前安装的官方 SDK 版本。材料的原始录制来源由材料索引保存。

### 安装 Codex driver

从 SDK Release 下载当前系统和架构的 `agent-replay_<tag>_<os>_<arch>.tar.gz`，
按 `SHA256SUMS` 核对归档哈希。将其中两个可执行文件安装到同一前缀。
以下示例使用已下载的 macOS arm64 归档和新的私有目录。
将 `SDK_TAG` 设为下载归档的 SDK tag。

```sh
mkdir -p /absolute/agent-replay/bin
tar -xzf "agent-replay_${SDK_TAG}_darwin_arm64.tar.gz" -C /absolute/agent-replay/bin \
  agent-replay agent-sdk-testify-codex
export PATH="/absolute/agent-replay/bin:$PATH"
agent-replay version
command -v agent-sdk-testify-codex
```

确认 `agent-replay version` 输出该 tag，并确认 driver 路径为 `/absolute/agent-replay/bin/agent-sdk-testify-codex`。
本地 bundle 可直接复制这两个可执行文件，也可按[构建与测试](#构建与测试)用 `codex/rust/install.sh` 独立安装。
回滚时将上一版工具和配套 driver 所在的前缀恢复到 PATH 首位。

Codex Rust driver 支持 39 个 Codex case（输入、工具、审批、MCP elicitation、配置、上下文注入、子会话、历史和连接关闭），使用 Rust 1.99.1 与锁定的 `codex-app-server-remote-client` 0.0.0（由 `stdio.patch` 增加子进程管道接入）。严格回放使用与录制匹配的 client，内置 Codex 材料使用 Rust client。

`official record` 通过 `--cmd` 启动原生 Codex；`official verify` 启动公开 mock。
真实录制时，019 需要 `PATH` 上的 `python3` 运行 Replay 在单次录制 overlay 中安装的合成 MCP gate（Rust driver 在根 Turn 成功终态释放它，离线回放不启动），039、040 同样需要 `python3` 运行原生 MCP 夹具，042 需要 `PATH` 上的 `node` 运行受控 MCP 工具，核对表单的接受、拒绝和取消。旧版 042 的冻结材料仍按原顺序回放表单和 URL 决定。独立 URL 合同见 049。

从临时工作目录可用内置 `SDK-CASE-012`（延迟审批）快速冒烟验证已安装的 Rust driver（Replay 从 `PATH` 选择该入口并保留实际二进制和 SDK 身份）：

```sh
export PATH="/tmp/replay-rust-install/bin:$PATH"
agent-replay prepare --agent codex --case decision.hold-approval \
  --fixture-dir /tmp/replay-rust-012
agent-replay official verify --fixture-dir /tmp/replay-rust-012 --timeout 45s
```

### 安装 Pi driver

使用 Node.js 22 或更新版本。从 `agent-replay` 所在的 SDK Release 获取 Pi tarball。在同一前缀安装 Pi driver 和 Pi 1.10.0 SDK，将 `node_modules/.bin` 加入 `PATH`。

新录制使用 Pi 1.10.0。回放 Pi 1.6.0 历史材料时，另选安装前缀，将下例的 SDK 版本改为 `1.6.0`，并将该前缀的 `node_modules/.bin` 放在 `PATH` 首位。driver 按材料版本核对所用 SDK，扩展用例还会核对包内对应的冻结扩展、修订和 SHA-256。

```sh
npm install --prefix /absolute/pi-driver \
  /absolute/agent-sdk-testify-pi-0.1.0.tgz @earendil-works/pi-coding-agent@1.10.0
export PATH="/absolute/pi-driver/node_modules/.bin:$PATH"
command -v agent-sdk-testify-pi
```

录制时用 `--cmd` 指定 Pi 1.10.0 CLI，在 `--` 后传入 `--mode rpc`。
`prepare` 的 `--model` 接受 `provider/model`。模型切换用例需要另外指定不同的
`--initial-model`。离线验证通过同一个 RpcClient 连接 Replay mock。
独立历史用例使用 Pi 的 `SessionManager` 读取本次录制保存的原生会话文件。
[Pi 用例绑定](../data/behavior/bindings/pi.json)

扩展用例 `008–014`、`037` 和 `038` 使用原生 stdio 客户端。用目录中的 case
准备 fixture，再用 `official record` 和 `official verify` 录放。driver 使用原生
对话 ID 回答，使用命令 ID 匹配控制回执。录制时 Replay 加载固定的 Go SDK 扩展，
业务报告保留 Pi 版本、扩展修订和哈希。运行 `012` 时，在 `prepare` 中设置两个
支持思考等级的不同模型，分别传给 `--initial-model` 和 `--model`。
[扩展来源](pi/javascript/NOTICE)

### 安装 Antigravity driver

使用 Node.js 22 或更新版本。从同一 SDK Release 获取 Antigravity tarball，
或对 `replay/drivers/antigravity/javascript` 运行 `npm pack --offline`。
安装包仅依赖 Node.js 标准库。[协议来源与许可](antigravity/javascript/NOTICE)

```sh
npm install --offline --ignore-scripts --prefix /absolute/antigravity-driver \
  /absolute/agent-sdk-testify-antigravity-0.1.0.tgz
export PATH="/absolute/antigravity-driver/node_modules/.bin:$PATH"
agent-replay prepare --agent antigravity --case conversation.follow-up --fixture-dir /absolute/new-acp-fixture
agent-replay official verify --fixture-dir /absolute/new-acp-fixture
```

真实录制使用目标版本的 `agy`，传入 `-- acp --stdio --disable-telemetry`。核对
`agy --version` 和 ACP `agentInfo.version`，保留旧材料的原始录制版本。
在 `prepare` 时通过环境变量提供 `GEMINI_API_KEY`，并用 `--model` 选择原生模型。
CLI 通过隔离的 HOME 访问 ACP 状态。driver 通过 `authenticate` 选择
`gemini-api-key`，然后创建或恢复会话。内置材料来自真实 agy CLI。录制时，
回环转发器把 ACP 的 `gemini-4-neon` 路由到 Magpie DeepSeek V4.1 Flash 1017，
把 `gemini-4-carbon` 路由到 Magpie GLM-5.3。`plan.json` 保存 ACP 模型名
和 `modelBackend: "loopback"`。024 在首轮输出后切换到 GLM-5.3，已在运行的
请求由 DeepSeek 完成。
[Antigravity case 绑定](../data/behavior/bindings/antigravity.json)

## 按 case 录制

Antigravity 使用 `official-login` 时，macOS 上的官方 `agy` 录制会将账户登录 Keychain 单文件链接到隔离 HOME，启动前复验，结束时清理链接。Linux 直接执行 `agy login --status` 检查。离线测试使用假 CLI，桥接测试只使用临时合成文件。

前置条件是已安装工具、官方 driver 和所选官方 SDK。将官方环境的 `bin` 加入 `PATH`。
准备可运行的原生 CLI，以及父目录已存在的绝对 fixture 路径。`prepare` 创建 fixture。
[官方 SDK 环境](#官方-sdk-环境)

1. 选择 agent type 和 case，创建 fixture。`--model`、`--initial-model` 和 `--history-seed`
   属于准备步骤。Replay 从该 agent type 的原生配置位置发现允许的配置和认证。
   [场景目录](../data/behavior)、[环境与隔离](../../harness/modules/replay/fixture.md#环境与隔离)、[录制模型选择](../../harness/modules/replay/verification.md#录制模型选择)

	```sh
	agent-replay prepare --agent codex --case conversation.follow-up \
		--fixture-dir /private/fixture
	```

2. 指定原生 CLI 的绝对路径。在 `--` 后附上原生启动参数。若需设置 `--timeout`，
   将它放在 `--` 前。官方 driver 通过 SDK 启动录制代理。

	```sh
	agent-replay official record --fixture-dir /private/fixture \
		--cmd /absolute/codex -- app-server --listen stdio://
	```

3. 检查 driver 业务报告和录制回执。录制成功后，Replay 更新 current recording。
   官方录制结果引用实际的协议 execution。失败和未触发的尝试保留诊断。
   [官方录制合同](../../harness/modules/replay/verification.md#official-record)
4. 验证同一 fixture 中的 current recording。需要在另一个 fixture 使用时，先导出材料。
   [离线验证与采用](#官方离线验证与采用)、[导出与复用](../docs/using-mock.md#导出与复用)

上下文注入使用 `SDK-CASE-037` 检查空闲状态，使用 `SDK-CASE-038` 检查执行中状态。
Codex 和 Claude driver 都从原始录制核对注入与后续查询的边界。下面的命令录制 Claude 的空闲场景。
[上下文注入验收](../../harness/acceptance/validation-cases.md#中断关闭与独立查询)

```sh
agent-replay prepare --agent claude --case conversation.inject-context-while-idle \
	--fixture-dir /absolute/new-context-fixture
agent-replay official record --fixture-dir /absolute/new-context-fixture \
	--cmd /absolute/claude -- \
	--input-format stream-json --output-format stream-json --verbose \
	--include-partial-messages --permission-prompt-tool stdio
agent-replay official verify --fixture-dir /absolute/new-context-fixture
```

## 官方离线验证与采用

使用匹配材料身份的官方 driver 和 SDK。`official verify` 按材料选择 driver，
由 driver 启动 `agent mock`。验证过程使用录制回放。
[官方验证合同](../../harness/modules/replay/verification.md#official-verify)

1. 如果材料已在本次录制的 fixture 中，沿用该 fixture。如果材料来自另一目录，
   先导入到新的 fixture。

	```sh
	agent-replay prepare --recording /private/new-capture \
		--fixture-dir /private/imported-fixture
	```

2. 验证 current recording。示例使用导入的 fixture。

	```sh
	agent-replay official verify --fixture-dir /private/imported-fixture \
		--timeout 2m
	```

3. 读取 `packages/<materialId>/verify/<verificationId>/verification.json` 和业务报告。
   验证通过要求业务断言和所引用的全部 mock execution 均通过。查看连接回执，确认严格
   匹配、完整消费、EOF、退出和清理。

具备采用资格的材料可在验证时显式启用采用。`--index` 启用采用。省略 `--behavior` 时，
工具在索引文件同级的 `behavior/` 目录读取 `drivers.json` 和 provider 绑定。
[采用与发布合同](../../harness/modules/replay/verification.md#信任与入仓)

```sh
agent-replay official verify --fixture-dir /private/imported-fixture \
	--index /absolute/data/index.json \
	--behavior /absolute/data/behavior --archive /private/archives
```

读取 `admission-summary.json` 确认采用结果。采用失败时，工具保留验证证据和原索引。
发布材料仍需满足发布要求。

## 单请求协议

工具向 driver 提供一个请求文件（`request.json`），driver 完成后在输出目录写入 `result.json`。

| 请求字段 | 含义 |
| --- | --- |
| `case` | 本次执行的 case 身份 |
| `materials` | 本次 runtime 下的输入目录，driver 从其中 `case.json` 读取 canonical plan 的运行投影；不是 package/material 根 |
| `runtime` | 版本化运行配置（schema 1）的绝对路径，包含本次 workspace、HOME、config、raw、tmp、output、可选 seed root、peer/agentResults 和 replay 状态 |

`result.json` 至少包含 `status`（`passed`、`failed`、`untriggered` 或 `unsupported`）和可选 `message`。
driver 自行保存详细业务回执；stdout 不承载业务协议，原生 SDK 进程使用独立管道。
driver 须分别校验 material plan 与 runtime 配置（未知、缺失或混合版本在启动 SDK 前失败），只执行单个请求，不实现 registry、双向命令、步骤 DSL 或 SDK 覆盖门禁。

宿主串行责任、launcher 结果通知、package 证据域结算与崩溃恢复合同见
[SDK 宿主的运行时入口](../../harness/modules/replay/fixture.md#sdk-宿主的运行时入口)、
[数据布局与所有权](../../harness/modules/replay/material.md#数据布局与所有权)、
[封存、发布与恢复](../../harness/modules/replay/record.md#封存发布与恢复) 与
[官方验证合同](../../harness/modules/replay/verification.md#official-verify)。
case 输入、agent 参数和断言边界来自 [场景目录](../data/behavior) 与
[共同验收](../../harness/acceptance/validation-cases.md)。

## 录制与测试输入

原始尝试、完整证据闭包、私有归档、显式采用及最终入仓布局（`data/<agentType>/<story>/<case>/<attempt>/`）遵循
[数据布局与所有权](../../harness/modules/replay/material.md#数据布局与所有权) 与
[信任与入仓](../../harness/modules/replay/verification.md#信任与入仓)。
用于新真实录制的 `--history-seed` 须提供外部完整合格证据包，不能用精简后的 standalone core 代替原录制业务证明。

**`SDK-CASE-035` 录制说明**：035 自行创建前置父子历史，不需要 `--history-seed`，也不读取 034 材料或资格归档。`prepare` 保持离线；`official record` 内的 `main` 连接执行一次 setup 输入，确认真实子完成和原生历史保存后关闭；`probe` 在同一 execution 的同一父身份上建立新的零输入观察入口。材料保存 setup 与观察的原始协议、历史、身份和阶段哈希，`official verify` 离线重放两阶段并复核顺序。[035 详细合同](../../harness/modules/replay/material.md#材料计划与运行配置)

以下输入不得混用：

- 真实录制：实际 Agent 交互，可进入验证和采用流程。
- 官方验证证据：官方 SDK 对已有录制的离线执行结果。
- 合成材料：人工构造的协议或错误路径输入，只用于代码测试。

当前材料状态、缺口和采用身份以
[固定索引](../data/index.json)和
[内置清单](../data/builtin/manifest.json)为准。文档中的 case 列表描述目标流程，
不代表每个 agent type 已有通过材料。
