# agent-replay

Replay 录制原生 Agent 协议，并用录制回放协议，供 SDK 测试使用。仓库支持 Codex、Claude、Pi 和 Antigravity 的录制与回放。各用例的内置材料状态见[固定索引](data/index.json)。消费者用自己的 SDK 执行业务操作和断言。

## 按任务查文档

| 任务 | 文档 |
| --- | --- |
| 安装 `agent-replay` | [安装 CLI](#安装-cli) |
| 从内置 case 回放 | [准备内置材料](docs/using-mock.md#准备材料与-fixture) |
| 回放已有 recording | [导入 recording](docs/using-mock.md#准备材料与-fixture) |
| 录制自己的 SDK 交互 | [使用 consumer plan 录制并回放](docs/consumer-recording.md) |
| 在 Go 测试中回放 | [Go 库入口](#go-库入口) |
| 用官方 SDK 录制、验证或采用材料 | [官方 driver 操作指南](drivers/README.md#按-case-录制) |
| 构建工具、运行离线测试或发布 | [从源码构建与验证](docs/development.md#从源码构建与验证) |

## Go 库入口

导入 `github.com/zoumo/agent-sdk-go/replay`，用 `Fixture.StartMockAgent` 在 Go 测试中回放。
准备 fixture、启动、半关闭与收尾顺序见[Go 库回放合同](../harness/modules/replay/mock.md#启动-handle)。
从仓库根目录运行 `go run ./replay/examples/execution-report FIXTURE_DIR EXECUTION_ID`，可查看已有执行及各连接的状态。[示例源码](examples/execution-report/main.go)

## 安装 CLI

将 `SDK_TAG` 设为项目使用的 SDK 发布 tag。将 Go 的安装目录加入 `PATH`。

```sh
go install "github.com/zoumo/agent-sdk-go/cmd/agent-replay@$SDK_TAG"
agent-replay version
```

也可以从同一 SDK Release 下载目标平台归档，取出 `agent-replay`。使用 `official verify` 时安装对应的 driver。[官方 driver 安装](drivers/README.md#官方-sdk-环境)

## 从源码构建

准备仓库工具链和依赖后，在 SDK 仓库根目录构建 CLI。[构建与验证](../docs/testing.md#build-and-validate-the-replay-release)

```sh
mise run replay:build
```

## 用官方 SDK 录制与验证

使用 `official record` 采集官方 case，用 `official verify` 回放并检查官方 SDK 的业务断言。官方 driver 环境、命令及采用条件见操作指南。[官方 driver 操作指南](drivers/README.md#按-case-录制)

## 查找 case 分类

在[场景目录索引](data/scenarios/index.json)中找到对应的 story 文件，再按 case ID 查找。
`tier` 表示层级，`admission` 是准入 case，`capability` 是能力 case。
`category` 表示类型，取值见[场景 schema](data/scenarios/scenario.schema.json)。
准入合同包含 18 项，见[SDK 共同验收](../harness/acceptance/validation-cases.md#准入清单)。

043～047 共 20 个 provider 绑定。19 个绑定为 `live-selected-path`，已有公开 SDK 路径。Antigravity 043 为 `planned`，`prepare --case` 返回其 binding 原因。20 项均缺少已验证并采用的录制。
048～061 是能力 case，已定义 56 个 provider 绑定。已有公开路径的绑定为 `live-selected-path`，缺少证据的组合仍待验证。所有新增 case 的 `implementation` 均为 `planned`。
004 现在验收文本与图片，文档组合归 050。042 现在验收独立表单，URL elicitation 归 049。048 单独验收发送回执、接纳和调度。可以复核已有材料中的对应证据，按 case 和检查项记录结果。

case 的 `implementation` 记录官方录制 driver 的实现状态。录制准备要求见目录的 `recording.preparation`。绑定的 `recordingConnections` 声明原生连接。`main` 执行初始会话，`probe` 用于需要独立连接的读取或恢复。MCP 服务独立于这些 Agent 连接。

`prepare --case` 使用当前验收范围，`expect.checks` 定义需独立取证的断言。验证已有材料时，精确匹配的冻结计划可按 `expect.legacyRecording` 中的旧范围和参数验证。provider 绑定的 `legacyRecording` 可保留冻结录制使用的输入、答案或原生参数。验证报告记录匹配的绑定，旧报告只覆盖录制时的断言。
当前固定录制门禁仍按 SDK 仿真矩阵运行。[SDK 仿真运行手册](../tests/simulation/README.md#reading-reports)

## 参考文档

| 查阅内容 | 文档 |
| --- | --- |
| CLI 职责、fixture、execution 和材料 | [工具设计](../harness/modules/replay/design.md#命令与数据边界) |
| Go 进程内回放与执行报告 | [Go 库回放合同](../harness/modules/replay/mock.md#进程内流) |
| SDK case 与验收标准 | [场景目录](data/scenarios)、[共同验收](../harness/acceptance/validation-cases.md) |
| 录制材料的身份、来源和可用状态 | [固定索引](data/index.json)、[内置快照](data/builtin/manifest.json) |
| 模块、测试层级和编码规则 | [开发规范](docs/development.md) |
| 文档术语 | [术语表](../GLOSSARY.md) |
