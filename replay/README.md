# agent-replay

Replay 录制原生 Agent 协议，并用录制回放协议，供 SDK 测试使用。仓库支持 Codex、Claude、Pi 和 Antigravity 的录制与回放。各用例的内置材料状态见[固定索引](data/index.json)。消费者用自己的 SDK 执行业务操作和断言。

## 按任务查文档

| 任务 | 文档 |
| --- | --- |
| 按目标、行为、材料 ID 或 provider 查用例 | [SDK 行为目录](docs/behavior-catalog.md) |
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

如果通过 `Fixture.MockAgent` 回放 executable fixture，Linux 和 macOS 上的匿名输入、输出管道须由调用方设置并保持 `O_NONBLOCK`。[管道设置与兼容性](docs/using-mock.md#mockagent-的匿名管道)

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

## 查找行为与材料

从[生成的 SDK 行为目录](docs/behavior-catalog.md)选择用户目标、执行项或旅程。每项链接到共同断言及对应变体的断言。发布要求见目录中的[准入清单](docs/behavior-catalog.md#准入清单)。

用 `agent-replay catalog` 生成同一份 Markdown。按行为名、语义键、具名变体或材料 ID 查找时传入 `--query`。要查某个 provider 的路径和官方材料，传入 `--agent`。

```sh
agent-replay catalog --query '追加系统指令'
agent-replay catalog --query SDK-CASE-045 --agent codex
agent-replay catalog --query 'tools.call-external-mcp[streamable-http]' --agent pi
```

`SDK-CASE-045` 的查询同时列出打开和恢复两项行为。覆盖视图会在缺少匹配的运行证据时显示 SDK 结果为未验证。如需查看指定提交的结果，传入该提交的完整 SHA 和同一构建的 `coverage.json`。官方材料路径相对于 `replay/data`。运行产物路径相对于报告所在目录。

```sh
agent-replay catalog --query 046 --agent codex --sdk-revision "$SDK_SHA" \
  --coverage /absolute/gate/coverage.json
```

用 `replay.BehaviorCatalog()` 在 Go 中读取同一目录。机器可读来源见[行为合同](data/behavior/catalog.json)、[发布准入清单](data/behavior/admission-v2.json)与[清单结构](data/behavior/admission-v2.schema.json)。`Admission.Waivers` 是独立于 `Admission.Items` 的版本化已知问题列表；解析器核对清单原字节摘要、Required 归属、精确断言及限定范围。整项豁免只用于无候选材料的单断言 `planned` 执行；部分断言豁免只用于具有已验并已采用旧材料的 `live-selected-path` 执行，且当前回放必须先证明其余断言并排除执行异常。`waiverMaterials` 固定部分断言豁免所针对的精确材料身份；带材料索引读取时，当前材料与固定点不符、缺失或资格变化都会拒绝豁免。豁免不并入 Required 去重或执行选择。

四家 provider 各有 12 项 Required。用 `agent-replay catalog --query 065` 查看 `session.execution-failure` 的绑定和材料状态，用 `--query 044` 查看 `session.resume-with-context`。065 要求独立主轮的原生错误与失败终态。030 的进度和中断证据仅用于 `session.interrupt-after-progress`。绑定为 `planned` 或缺少已采用材料时阻止发布；清单明确登记的版本化已知问题只在完整当前报告逐字段证明豁免范围与原始事实时显示“已豁免”，从不显示为“通过”。044 的旧材料继续真实执行以证明其余 8 条断言，只有精确的 `resume-effort` 可进入当前豁免，缺少执行或出现材料、回放、协议、bridge 或清理异常仍然阻断。

用 `replay.ResolveBehavior(provider, caseKey, variant)` 获取一个执行项的有效绑定、准入要求及材料摘要。`agent-replay resolve --agent codex --case 'tools.call-external-mcp[stdio]'` 返回同一执行项的 JSON。选择具名变体时，在 `--case` 中使用 `case[variant]`，或单独传入 `--variant`。

```sh
agent-replay prepare --agent codex --case 'tools.call-external-mcp[stdio]' \
  --fixture-dir /absolute/new-fixture
```

`official record` 和 `official verify` 使用 fixture 保存的选择。用 `catalog --query` 按材料 ID 查找对应行为，再向 `prepare --case` 传入行为键和适用的变体。通过 `prepare --recording PATH` 可以按原路径回放冻结材料。

[驱动模板](data/behavior/drivers.json)与 [provider 绑定](data/behavior/bindings)生成计划。用 `replay.BuiltinBehaviorEvidence(provider, ref)` 查询具体变体的来源、采用状态和哈希。原材料的验证和采用状态见[固定索引](data/index.json)。同一历史材料可以是多个后继项的候选来源。查阅当前 SDK 的运行报告可判定相关断言是否通过。[SDK 仿真运行手册](../tests/simulation/README.md#reading-reports)

## 参考文档

| 查阅内容 | 文档 |
| --- | --- |
| CLI 职责、fixture、execution 和材料 | [工具设计](../harness/modules/replay/design.md#命令与数据边界) |
| Go 进程内回放与执行报告 | [Go 库回放合同](../harness/modules/replay/mock.md#进程内流) |
| SDK case 与验收标准 | [SDK 行为目录](docs/behavior-catalog.md)、[共同验收](../harness/acceptance/validation-cases.md) |
| 录制材料的身份、来源和可用状态 | [固定索引](data/index.json)、[内置快照](data/builtin/manifest.json) |
| 模块、测试层级和编码规则 | [开发规范](docs/development.md) |
| 文档术语 | [术语表](../GLOSSARY.md) |
