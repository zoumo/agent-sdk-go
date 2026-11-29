---
type: Development Standard
title: 开发规范
description: "规定 Replay 的模块依赖、代码布局、录制材料与测试边界，以及构建和发布要求。"
tags: [development, testing, release]
sources:
  - id: istqb-test-levels
    resource: "https://istqb.org/wp-content/uploads/2024/11/ISTQB_CTFL_Syllabus_v4.0.1.pdf#page=29"
    title: "ISTQB CTFL v4.0.1 §2.2.1"
---

# 开发规范

## Module 与依赖

回放库与 CLI 共用 SDK 根 module `github.com/zoumo/agent-sdk-go` 和单一工具二进制，
使用 Go 1.26.10 和 golangci-lint 2.12.2；不添加嵌套 module、replace 或 go.work。
Replay 独立于 SDK 客户端、统一适配器和仿真 driver。
官方 SDK 仅作为 official record/verify 的显式环境依赖，不在运行时自动安装。

CLI 消费者通过 `prepare --plan` 和 record 采集、mock 进程、fixture/运行描述与独立
回执接入。Replay 根包是可导入库包，入口职责以[工具设计](design.md#入口与职责)为准，
公开 API 见[根包源码](../library.go)。进程内回放的调用顺序见[Go 库回放合同](library-entry-spec.md)。
公开 CLI 结构和职责以[工具设计](design.md)为准。agent record/mock 不依赖官方
SDK；official record/verify 通过官方 driver 调用同一套公开 agent 命令。
材料资格、归档、采用和远程传输为内部能力，不提供独立 internal-protocol 入口。

## 代码布局

公开库位于 `replay`。根命令通过 `replay/cli` 调用私有命令树。回放实现位于
`replay/internal`。共享文件与进程工具位于根 `internal/replay/tool`。
材料与场景保存在 `replay/data`，官方 driver 保存在 `replay/drivers`。
公开库与已安装命令的跨包验收位于 `tests/replay`。

布局变更时同步 imports、embeds、脚本、测试及文档。不要添加无需求的 pkg、
框架、转发层、动态插件或通用流程 DSL。

协议包不依赖 case 编号、driver 或 SDK。capture 拥有自己的 I/O、选项和类型化错误，
命令成功退出 0，失败统一退出 1，并在 stderr 输出具体原因；业务包直接返回 error，
不维护退出码分类。agent type 的配置、启动参数和历史解释留在对应 agent 文件。
端到端测试使用与消费者相同的进程接口，不导入被测 SDK 来间接证明工具正确性。

协议代码统一位于 `replay/internal/protocol/`，保留 capture、recording、replay、rawjson 的
职责边界，作为仓库内部实现供 `application`、`record`、`mock`、`official` 和
`lifecycle` 使用，不公开协议帧、严格匹配器或材料 wire 类型。`replay/internal/command` 只解析
CLI 参数并调用 `application` 或 CLI 专属的 `official`，不增加重复的选项转发层。
official 编排、driver 和公开 agent 命令的职责以
[工具设计](design.md#记录验证与回放)为准。

### 内部职责与依赖

- `application` 是 prepare、record、mock、export 的唯一应用用例层，统一拥有参数校验、
  fixture 操作编排和结果交付。`replay/internal/command` 只解析 argv、注入 stdio/descriptor，
  并把返回错误映射为退出码和 stderr；根库入口只转换公开类型和调用方流。两个适配层
  都不得绕过 `application` 直接编排 `lifecycle`、`record`、`mock` 或 `corpus`。
- `record`、`mock` 是公开 agent 命令的策略适配器：`record` 只提供录制准备、采集和
  材料打包，`mock` 只提供回放。`lifecycle` 拥有一次 action execution 从开始或加入
  到结果交付和释放锁的完整事务，包括连接 claim、overlay、index 转换、收尾串行化、
  route 恢复、材料发布和 current 切换。`official` 集中官方录制与官方验证编排，
  不保留独立 `verify` 包或普通录制包中的官方编排入口。
- `native` 集中原生配置过滤、认证环境、启动准备、历史种子准备及工具拥有的原生
  服务管理。它不依赖 fixture、execution 或官方编排；fixture 的环境基线、overlay
  路由、资源归属、锁和清理时序仍由 `lifecycle` 管理。driver 发现、请求、launcher、
  subprocess 与证据 plumbing 归 `official`，由同一 driver-run 统一拥有。
- `lifecycle` 不依赖 `official`。官方编排通过 `lifecycle` 管理活动登记和精确
  execution 引用，通过 `native` 准备原生环境，driver 继续调用公开的 `agent record`
  和 `agent mock` 命令。
- 生产回放使用 `mock` 到 `replay` 的执行路径；协议根包保留原生启动参数校验，
  不维护只供测试使用的第二套录制加载、超时或 receipt 流程。
- 材料自身的格式、哈希闭包及来源规则归 `corpus`，case/binding 与 plan 合同归
  `catalog`，内置快照校验归 `builtin`。`lifecycle` 保留材料与当前 fixture、source、
  execution 的关系校验、current 选择和原子发布；官方 verifier 的选择归 `official`。
  材料相关包不得反向依赖 `lifecycle`，也不新增通用校验框架。
- 以上内部调整保留公开 CLI、持久数据合同、严格回放、来源原字节和失败证据。
  测试迁移必须保留原有行为覆盖；协议专项可以使用受控内核进程，纵向验收通过公开库
  或 installed CLI 的对应消费者接口，不为测试保留第二套产品实现。

## 材料与测试输入

原件及失败尝试保存在 Git 外私有归档。已跟踪材料按 agentType/story/case/attempt 归属；
固定索引保留所有要求、失败和缺口。移动不改变原始 plan/raw、attempt 身份或来源哈希。
新采用的 attempt 根只包含原字节 material；完整 execution、record、verify 和采用
证明留在私有归档。内置快照从固定索引的材料哈希和资格摘要生成，不读取外部归档。
派生运行副本须保留原/派生路径及双向哈希关联，不改写原件或放宽协议字段。
consumer material 保持在消费者私有目录，不登记固定索引、不进入内置快照。
材料发布须遵守[工具设计](design.md#信任与入仓)。

合成输入可用于离线代码测试和完整 CLI 流程。真实录制和用户故事成功证据须来自实际执行。

完成 verify、资格审核和采用后，用材料所在的完整 40 位源码 revision 重新生成内置
快照。快照只记录材料来源 revision、索引、场景和材料哈希，不记录工具版本。
生成不要求 Git tag，普通工具发版不需要重新生成。工具版本由 Git tag 提供。

```sh
mise exec -- go run -tags builtin_generate ./cmd/agent-replay --revision FULL_40_CHARACTER_SOURCE_COMMIT
mise exec -- go run -tags builtin_generate ./cmd/agent-replay --check
```

生成器从固定索引选择 `admitted` 且 `verification=passed` 的材料，校验完整闭包并
复制原始字节。缺文件、哈希漂移、空选择或生成物过期必须失败；SDK 离线 quality 门禁执行该校验。

## 编码约定

使用清楚的名称和语言惯用写法；注释解释原因，避免重复代码。
复用解决实际重复，性能优化需要实际需求。第三方依赖须有明确用途、版本与来源。
限制 lint 例外并说明原因；lint 不替代编译、测试和 race。
协议 stdout 与诊断分离，不记录认证秘密；可复用模块不修改全局日志或遥测配置。

## 测试层级

Replay 的被测范围包括公开 Go 库、`agent-replay` CLI、录制材料和录放工具链。
按被测对象和主要断言划分层级。完整流程可以使用受控 Agent。E2E 描述流程范围。
[ISTQB CTFL v4.0.1 §2.2.1](https://istqb.org/wp-content/uploads/2024/11/ISTQB_CTFL_Syllabus_v4.0.1.pdf#page=29)

| 层级 | 被测范围与依赖 | 时机与通过证据 |
|---|---|---|
| 组件测试（Component Testing） | 隔离验证严格帧匹配、哈希、材料字段、配置和历史派生规则。使用本地数据或局部替身。 | 开发和常规 CI。预期字段、边界值和错误分类通过。 |
| 组件集成测试（Component Integration Testing） | 验证材料加载、capture、回放、进程监督和结算之间的接口。可用临时文件、本地管道、回环连接和受控子进程。公开 Go 库中的局部交接用例也归此层。 | 开发和常规 CI。核对材料、状态、EOF、退出、取消、清理和执行回执。 |
| 系统测试（System Testing） | 从公开 Go 库或源码构建的 CLI 运行完整用户流程，例如 prepare、record、mock、export，再导入。CLI conformance 可使用受控 Agent 和合成官方 driver。 | 开发和常规 CI。通过 argv、stdio、退出码、descriptor、文件、哈希和清理结果核对流程，并确认失败时的 current recording 状态。 |
| 系统集成测试（System Integration Testing） | 使用实际安装的官方 SDK 和 driver 执行 `official verify`，让官方客户端对接 Replay mock。显式授权后可用 `official record` 验证实际录制接点。 | 按需验证外部接点。核对实际 driver、SDK、录制和执行身份、业务报告、协议结果和清理。报告实际 Agent、模型及是否产生新录制。 |
| 验收测试（Acceptance Testing） | 在目标平台验证候选分发包，并用独立消费者验证候选 tag。包检查解包、校验文件、启动 CLI、执行生命周期和随包 driver。消费者验证公开库 import 和 `go install`。 | PR 包门禁和 tag 发布。结果绑定候选源码、包哈希、平台或 tag。包验收带来的实际官方 driver 证据可同时支撑系统集成。 |

前三层默认离线。受控对端可模拟协议和故障。实际官方验证、当前 Go SDK 仿真和真实
Agent 联调各有自己的结论。合成材料保留 synthetic 身份。缺前置条件、跳过或未触发
目标时报告未执行或未验证。业务条件和录制资格见[共同验收](../../docs/sdk/validation-cases.md)
与[审核采用规则](design.md#信任与入仓)。

公开库测试使用 `replay_test` 包和公开 import。验证 EOF、退出、取消或清理时，
启动必要的受控子进程。让受控进程使用实际 capture 或回放实现。只替换测试目标
范围之外的依赖。`tests/replay/build/` 对比库与已构建 CLI 的 fixture
布局、descriptor、材料字节和哈希。`tests/replay/system/build/` 检查安装后的
CLI 模式、版本和外部目录 smoke。

### 速度与覆盖

- 组件测试枚举边界组合。组件集成测试核对各模块是否实际执行校验。系统测试只保留
  关键流程和代表性失败。例如，系统层检查 CLI 是否拒绝代表性损坏材料并保留 current。
- 为每个用例提供独立的可写 fixture 和 execution overlay。相同构建模式下复用 CLI。
  等待可观察事件，为等待和清理设置上限。
- 保留 record、mock、合成 official 流程、远程与多连接、export 后重新导入、调用方
  删除 fixture、取消和失败证据。将分片、大消息、关联 ID、超时、背压和历史派生放在
  实际验证相应合同的层级。
- race 模式检查同一批离线用例。CLI 兼容性对比使用普通 CLI。系统套件使用 race CLI，
  launcher 传递 race 配置。即使用例预期业务失败，子进程报告数据竞争也必须使测试失败。
- 保留全部录制字节、材料哈希、资格政策和必需覆盖。SDK 仿真失败不改变原录制的资格。
  新样本须完成实际官方验证和既有审核。正式消费者使用可获取的固定发布版本。

### 测试编写

- 使用 `testify/assert` 与 `require`；后续步骤依赖检查时用 `require`。共享生命周期
  用 `testify/suite`，单函数检查用命名表驱动 case，不叠加第二套生命周期或断言框架。
- suite 内不调用 `t.Parallel`；并发、synctest 和时序敏感覆盖保留原生 `testing`。
  worker goroutine 不得调用 `require`/`FailNow`，结果交回拥有检查的测试 goroutine。
- 保留全部 case、预期值、错误分类、未知字段、背压、取消和竞态断言；不得降低覆盖、
  放宽 deadline，或用 mock 替换录制协议回放来让变更通过。
- Go `Example`、`TestMain`/子进程、测试入口、helper、清理和显式 live skip 在需要
  原生 API 时保持原生。修改生成器后重新生成并验证，不只手改输出。
- capability、源码检查、离线/合成测试和真实录制证据分别保留，skip 不是 live pass。

### 环境与结果

测试使用自有临时资源，保留个人及其他任务的数据；失败时也释放己方资源并核对结果。
认证来自外部配置，日志和证据移除秘密。前置条件缺失或场景为空时报告未执行。
结果绑定实际源码、产物、环境和执行范围，保留失败证据；执行期间源码变化须说明。
通过、失败、未验证分别报告，筛选或局部通过不能代表全部通过，命令启动不代表完成。

## 从源码构建与验证

在[测试指南](../../docs/testing.md#run-the-offline-checks)中选择 Replay 层级或源码检查。
需要嵌入材料和验证 VCS 身份的任务使用干净的源码提交。linked worktree 会为这些任务创建
精确 checkout，并核对 HEAD 和 tree。[构建身份与产物位置](../../docs/testing.md#build-identity)

- [验证实际官方 driver 或录制接点](../../docs/testing.md#check-replays-official-driver)
- [构建与验收候选分发包](../../docs/testing.md#build-and-validate-the-replay-release)
- [读取各层墙钟耗时](../../docs/testing.md#read-test-timings)
