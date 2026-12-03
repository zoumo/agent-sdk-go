---
type: Module Design
title: Replay Fixture 与 execution
description: 定义准备与导入、连接领取、宿主串行范围、隔离环境及释放条件。
status: stable
---

# Replay Fixture 与 execution

调用方通过 prepare 建立隔离环境。Fixture 冻结录制起点，并用 current 选择供 mock、verify 和 export 使用的材料。[动作与数据边界](design.md#命令与数据边界)

## Fixture 生命周期

`--fixture-dir` 指向 fixture 的绝对路径。`prepare` 创建目录，后续命令读取同一目录。Replay 管理内部 descriptor `fixture.json`。调用方通过 CLI 或公开 Go API 使用 fixture。

### prepare

`prepare` 是唯一接受 source 选择的命令。它要求恰好给出一个初始来源：

- `--case CASE`：官方行为选择器。工具解析行为键与变体，复制精确的官方来源。
  存在匹配的内置材料时导入 current recording，缺少适用材料时 current 为空。
- `--plan FILE`：消费者 plan。工具建立录制环境并复制 plan；初始 current 为空。
- `--recording PATH`：已有录制材料。工具把完整 material 复制进新的 recording
  package，并把该 package 设为 current recording。

这三种来源可以理解为两种初始状态：

1. 为录制准备的干净环境，来源是 case 或 plan。
2. 已有录制材料，来源是 recording，可以调用 verify、mock 或 export；verify 是否
   可执行取决于材料是否有适用官方 verifier。

这只是对初始状态的分类，不是权限模型。prepare 完成后，agent record/mock、official record/verify
都可以被调用；它们各自检查真实前提，缺失前提时在启动执行前失败。source
类型不会在 CLI 或路由层禁止某个动作。

prepare 完成以下工作：

- 校验 source、agent type、材料格式和哈希。
- 创建 fixture 目录及其 runtime 子目录、环境基线和连接槽。
- 将 case、plan 或已有录制材料完整复制到 fixture，并校验副本哈希。
- 固化不可变的 record source：保存 plan、协议 cwd、agent binding 和来源身份。
  case 的官方 driver 由 official 命令选择，plan 的 SDK 宿主由消费者启动；agent
  record 不根据 source 类型启动 driver。recording 使用材料内的录制来源。
- 将导入材料安置到同一 recording package 布局，并选择为 current；没有材料时
  current 为空。
- 写入 schema 7 的只读 `fixture.json` 和可变状态索引，不启动客户端、SDK、driver
  或真实 Agent。工具身份使用 `executable`/`embedded` 判别式：executable 保存版本
  和二进制哈希，本次启动命令在运行时解析并核验身份；embedded 记录模块路径、
  版本/修订和 Go 版本，不伪造 command、launcher 或进程身份。

prepare 不修改外部材料。fixture 目录必须尚不存在；来源路径不能位于目标 fixture
内。prepare 失败不产生可用 fixture，失败诊断保存在 fixture 内或 prepare 的诊断
文件中。schema 6 及更旧 fixture 必须拒绝并重新 prepare，不能按 schema 7 猜测字段。

prepare 的 fixture source 只保存录制起点：source plan 和一份完整冻结的 history
seed。它不复制最终 package 的 material、record 或 verification 布局。每个
execution 从该 seed 按明确绑定 materialize 所需历史；不维护整包 seed 的模板副本，
也不使用可写 hardlink 共享 baseline 与 overlay。模板、route 或宿主目录可以保留
启动前需要的完整可写环境，但它们是本次运行位置，不是历史 delta 格式。

### 导入边界

`--recording` 与有内置材料的 `--case` 使用同一识别器，依次识别以下三类输入；
判别依据是已支持的布局与格式，不是目录名、mtime 或递归搜索到的第一个 plan。

| 输入 | 判别与落点 | 保存与执行边界 |
| --- | --- | --- |
| 完整新 case/package | 根有 `material/material.json`（format 3）；若出现 review/adoption，必须成对且校验其选择闭包 | 原路径、原字节导入 `packages/<materialId>/`，包含所选 record/verify 和 execution 域；没有这些域的合法 package 也不得推断 verified |
| standalone material core | 根有受支持的 `material.json`，或满足明确 legacy material 判别；format 3 的根必须有 plan、manifest 和完整 core 库存 | 原树导入 `packages/<materialId>/material/`；不合成 record、verify 或旧 execution |
| legacy adopted/capture 包 | 按既有无 formatVersion 或 format 2、review/adoption 1 的明确合同识别，可能在根内含旧 official-replay 等证据 | 完整旧树作为只读 legacy material 保存于 `packages/<materialId>/material/`，不把其内证据拆到新域、不改写文件或补 material.json |

多种判别冲突、未声明的新版本、缺失文件、库存之外文件、错误身份或哈希必须拒绝。
legacy 合同明确容许的无版本对象不等于任意缺版本均可接受。已有合法 material ID
必须保留；无 ID 的旧包由 prepare 分配一次 material ID，在 fixture source/control
记录该 ID 与完整导入库存的哈希，不向原树补身份。导入完整新包不复制其域库存到
控制面；无完整库存的 legacy 才在 fixture source 保存一份 importedFiles，并以
按规范相对路径排序的 UTF-8 `path + NUL + sha256 + LF` 序列计算库存 SHA-256。
新 core 的封存身份由 material.json 的原字节 SHA-256 绑定；legacy 缺该文件时，
current 与新 execution 引用上述导入库存 SHA-256 及明确的 legacy 格式判别，不能
把它冒充 material.json 的文件 hash。两个不同内容不能共享同一 ID；
同一 ID 在一次 prepare 内出现冲突直接失败，不覆盖或重新命名伪装成同一材料。

完整包里的旧 fixtureId、executionId、runId、verificationId、原通知和 domain inventory
保持只读。新 fixture 有自己的 fixtureId，调度索引初始为空，只登记自己分配的
execution；导入 execution 不可 join、恢复、复用为本次通过证据。新增 execution/verify
使用新身份，引用导入 core 的原身份与哈希，不改变导入库存或旧 review/adoption 的选择
闭包。完整包原有的 review/adoption 可以留在包根；它们证明原来明确选择的集合，不能
证明后来追加的域。prepare 不复制一份整包到 source，也不把旧 fixture 控制面导入。

record source 由导入 core 中可复原的 source plan、协议身份与完整 seed 闭包冻结到
`source/`；这是后续 record 的起点，不是 current 的动态镜像。缺失可录制前提的合法旧
material 仍能 mock/export；record 在领取 execution 前说明缺失前提。prepare 必须复制
所有后续需要的来源文件；删除原 case/material/plan/seed 路径不影响已准备 fixture。

### 多个 action execution

prepare 成功后 fixture 可反复使用。agent record/mock 创建 execution；official record/verify
保存独立的编排事实，不创建协议 execution：

1. 通过前置检查后才领取 execution id；agent record 同时领取新的 material id，并创建 `packages/<materialId>/`。
2. 从不可变环境基线派生本次可写 overlay。
3. agent record 启动或连接真实 Agent，agent mock 提供回放连接；材料来自 fixture。
4. 完成连接、进程、收尾和 receipt 持久化。
5. record 在材料核心封闭并校验后才提交 current；提交边界与崩溃恢复见
   [封存、发布与恢复](record.md#封存发布与恢复)。

package 目录只由 material id 标识，不新增 package id 或 recording id 别名；
execution id 独立。
失败 record 可以留下尚未封存 material 的 package、该 execution 和部分采集证据，
但 package 不能成为 current，也不能被 verify 或 export 当作材料。多次成功 record
产生多个独立 package；current 只选择一个成功 package，不按时间或最新目录推断。
旧 package 及其历史 verification 保留，但不随 current 切换获得新结论。

同一 fixture 的 record/mock execution 串行执行；同一 execution 内声明的不同
连接可以并发。official 编排期间，driver 按普通合同启动 agent record 或 agent mock；
不预分配协议 execution，不增加跳过 execution 的官方专用模式。

库 `StartMockAgent` 在领取新 execution 或按显式 execution id 加入、claim 本次
connection 并写入 running result 后才返回 `MockRun.Start`；协议 I/O 不早于该快照。
库的新 execution 后续连接通过显式 ExecutionID 加入。CLI 保留现有声明连接领取合同：
锁下只读取当前 fixture index 中唯一 pending execution，核对 action、source/official
origin、target/native、limits 和未 claim 的连接；不扫描目录、不搜索 latest，也不
为这次目录调整增加 CLI execution 预分配步骤。`MockRun.Wait` 只在 replay 与 finalize goroutine 结束后返回；多连接
execution 的最终事实由封存的 execution/result.json 与 `Fixture.ExecutionReport` 给出；
execution index 只负责当前 fixture 的调度与恢复。

fixture 同时只允许一个 official 编排，并登记其运行状态。official verify 固定 current
material，期间拒绝 agent record、official record 和另一次 official verify，允许
agent mock。official record 允许其 driver 调用 agent record；不允许另一次 official
编排交错。官方录制的 execution 归属通过正常结果接口明确关联，不能靠最新目录推测。

official record 在启动 driver 前分配 runId 并登记 `official.json`；official verify
分配 verificationId 并固定 current 的 material ID 与 core 哈希。agent record 通过
前置检查后自己分配 executionId 与 materialId，mock 只分配 executionId 并绑定 current。
ID 都是独立、不复用的本地生成身份；目录组件仅接受非空安全单段 ID，不引入同值
recordingId/packageId 别名。record 的 materialId 是预留包身份，running 时不表示已有
成功 core。收到 running 通知后，官方编排把这个精确身份记入 journal；不能等待最终
成功通知后才记身份，否则会丢失采集失败的归属。

official record 先启动 driver，stdout/stderr 等文件此时唯一 owner 是 runId 对应的
编排域，唯一物理位置暂为 `runtime/official/<runId>/staging/`。agent record 领取
execution 后，通过普通 launcher 的 `--result-fd` 通知给出 material/execution/connection
身份。driver 可以晚于采集完成才产生 report；material core 不等待或吸收这些报告。
所有 writer 关闭、子进程退出或被确认终止后，编排域才结算，结算时校验目标目录和证据库存。[封存、发布与恢复](record.md#封存发布与恢复)
编排输出的归属按以下单一规则确定：拿到经校验的 running 身份，即使 core 失败或
未封存，run 也归该 package 的 `record/<runId>/`；只有确认本次从未领取 execution，
才进入 `failures/official-record/<runId>/`。已领取 execution 或是否领取不明时，使用
本次结果接口和已有明确登记的关联复核；无法确认精确归属则保留未结算事实与 staging，
禁止猜测或清理。未收到 running 通知不证明没有 execution/package，不能据此结算
到 no-material 域，也不能扫描 latest。关联复核使用既有结果与活动登记。

无 execution/no-material 失败域与 package record 域互斥。它们保留启动失败、
untriggered、取消、业务失败和实际存在的输出；空 stdout/stderr 仍保留为零输出证据。
`request.json`、`runtime.json`、`materials/case.json` 和 launcher 配置只是运行输入，
不进入持久域。实际业务、失败诊断、case 专用事件或原生服务清理证据仍在本 run 域以其原相对路径
保留并进入该域 inventory，不能因不在通用目录示例里就删除。私有认证/config、可重建
输入和临时 tmp 不作为这些证据。result 保存稳定 invocation 事实：case/binding、源与 canonical plan 哈希、
tool/driver/SDK 身份、启动/退出/清理状态、已知 IDs 和 limits；不引用已删除输入路径。
父 driver 在材料提交后失败，record run 失败，不能入仓，但不回写 core 或回滚 current。

official 编排登记与 execution 创建按同一 fixture 状态协调；official 命令等待 driver 时
不持有 agent 命令需要的 execution 锁。编排结束前等待 driver 及其启动的 agent
进程退出，保存事实后解除活动登记。中断遗留的执行和活动登记保留为未完成事实，
不能被后续成功结果覆盖；调用方负责等待自己启动的全部进程退出。

agent 命令与 official 命令可以重复调用，不要求成对出现，也不要求上一次验证成功。
每次 official record 的新采集形成自己的 package 与 record run；失败/未触发也有
独立 runId。已触发的 run 必须绑定一个实际 record execution（全部连接共享它），不得把
另一次采集的结果挂到旧 package。package 可以保存其导入的历史 record run；后续
本地 official record 不会向旧 core 追加伪造的采集事实。verify 可以对同一 package
重复执行，每次有新 verificationId 和新的 mock execution；结论和库存独立。一次验证只引用本次 driver
实际启动的 mock execution 和连接，不选择 package 内最新执行。

### fixture 目录所有权

调用方拥有整个 fixture 目录。prepare 把运行环境放在 `<fixture>/runtime`，
运行时的 `resourceRoot` 指向该目录；工具不创建 fixture 外的长期运行根。

各 action 在返回前完成自身的协议、材料和资源释放检查，保存成功或失败结果。
mock 在结束时校验本次 execution 绑定的源历史和派生历史；运行中新建的非绑定文件
不成为回放输入。工具不在 fixture 结束时重新审计全部历史 execution。

调用方先关闭 SDK 宿主、等待相关进程全部退出并完成结算，再按需删除 runtime 或整个 fixture。
需要在删除整个 fixture 后保留 current material 时，先 export 到 fixture 外。
整个 fixture 的删除同时移除运行环境、材料和执行证据。fixture 没有 open/closed
状态、关闭命令或 fixture 级最终报告；各次执行和官方编排的结果分别保留。

### SDK 宿主的运行时入口

公开 Go `Prepare`/`Open` 返回解析后的运行时 Fixture/Routes；进程内 mock 的精确启动
环境仍来自 `ExecutionStart`。CLI prepare 保留既有 stdout/退出码合同，不新增 open
命令，也不要求消费者从 fixture.json 重建路径。CLI 脚本在启动自己的 SDK 宿主前读取
私有 `runtime/routes/record.json` 或 `runtime/routes/mock.json`：这是 schemaVersion 1
的可重建 route 快照，包含 fixtureId、action、当前 materialId（record/空 current 可为空）、
workspace、protocolCwd、env、runtimeEnv 变量名、historyFiles 与 connection 命令/launcher。
`env` 仅包含工具生成的非秘密隔离值；认证来自宿主已经持有的 runtimeEnv 白名单或
私有配置，不能把当前进程整个环境写入快照。snapshot 中的绝对路径允许存在，因为它
只适用于当前 fixture 的活跃 runtime，不是持久定位证据。

同一 fixture 的调用方负责串行协调每次完整的 SDK 使用过程。协调区间从取得任何
route/快照或调用 `StartMockAgent` 之前开始，覆盖 SDK 宿主创建、启动前 history/config
发现、agent 领取 execution、业务执行，以及本次所有 SDK 宿主、peer 和相关子进程
停止、输出结算与 route 恢复；这些步骤完成后才允许下一次独立使用。agent action
返回或单连接完成都不代表宿主已停止。该责任同时适用于普通 Go/CLI 消费者与调用
官方编排的外层调用方；official 命令负责自己启动的 driver/SDK/peer 收尾，不能替
外层调用方协调另一个消费者。可用调用顺序或调用方自己的进程协调保证该区间；
无法共同协调或需要独立并行时使用不同 fixture。

同一 execution 声明的 main/probe 等连接属于同一次已协调使用，可以有多个 SDK
宿主/peer 并发，共享上述协调区间；不得把另一独立使用加入其中。协调期间不持有
会妨碍其 agent 子进程领取/join execution 的框架锁，不新增 token、lease 或命令。
`StartMockAgent` 即使先领取 execution 再启动 SDK，也不免除整个宿主生命周期的
调用方协调责任。

prepare、current 提交后的 route 刷新和 execution 路由恢复负责原子刷新快照。读者
仍须核对 fixtureId/action、current ID 和 runtime 是否存在，已知过期或缺失时失败；
这些检查与读取快照本身没有互斥或锁语义，字段一致不证明没有活动 execution，也
不能消除检查后到 agent claim 之间的竞争。框架只在正常 agent claim/official 活动
登记时按既有锁检测冲突并返回 busy；这不保护 claim 前 SDK 对可写 template/history
的访问，不承诺拦截未经协调的宿主启动或防止这种误用的污染。不得增加非原子 busy
字段来声称补足保证，也不能自行改写快照或凭旧值绕过调用方协调。
提交后快照刷新失败属于已提交后的 cleanup 失败，恢复必须按 current 重建快照。
Go 运行时对象与快照使用同一 route 解析器，避免独立路径算法；StartMockAgent 仍
返回实际 execution 的绝对路径，不把启动前 template 快照冒充 execution 环境。
route template 必须在 SDK 启动前提供发现历史所需的完整环境；本文不保证旧 cwd
与 SDK 已冻结身份在后续 overlay 切换时自动等同，不声称解决 session_cwd_mismatch。

## 环境与隔离

prepare 为 fixture 创建独立环境基线，包括 workspace、HOME、config、tmp、历史种子
和连接槽。每个 record/mock execution 从基线派生可写 overlay，一个 execution 的副作用不能进入
另一个 execution。Codex 使用 `CODEX_HOME`，Claude 使用 `CLAUDE_CONFIG_DIR`，Pi 使用 `PI_CODING_AGENT_DIR`。
模板或 route 宿主目录是启动前完整可写环境，可以包含必要 baseline 文件，但不能
保存整包 seed 的第二份副本；历史文件按冻结 seed 的明确绑定 materialize。

库 mock 的启动环境必须来自本次 execution 的 `ExecutionStart`，不能使用 prepare 的
route template。Codex transport 的 `Dir` 使用 `ProtocolCwd`，它只是逻辑协议项目身份，
宿主保留自己的工作目录。Claude transport 的 `WorkDir` 使用 `Workspace`，作为原生 cwd 和历史发现位置。两者都以本次 execution 的完整 `Env` 启动，宿主的全局环境保持原值。

认证只来自工具允许的原生配置和当前进程中的白名单变量。工具不复制个人 skills、
插件、记忆、项目指令或无关 session；不把完整 Agent home 当作 fixture 数据。

plan source 的消费者在启动 SDK 宿主前应用当前 route 的 `env`、`workspace`、历史和连接命令。父 SDK 宿主和协议子进程各自使用隔离环境。进程内 mock 使用 `StartMockAgent` 返回的 `ExecutionStart`。隔离路径与原生环境由 Replay 管理。

record 完成时把回放所需的原生 session/history 写入 material 的
`history/runtime/`，把本次使用的冻结 seed 闭包写入 `history/seed/`，并由唯一
material plan 记录来源、逻辑目标、物理路径和哈希。官方验证和消费者在 mock
execution overlay 中产生的宿主状态不会自动提升为新的 material。删除 runtime
不影响材料导出；删除整个 fixture 前需要先导出待保留材料。

## Case 与 agent type 配置

[SDK 共同验收](../../acceptance/validation-cases.md#行为目录与发布准入)定义行为、变体和发布清单。带具名变体的 case 需要精确选择其中一项。历史数字 ID 只有一个后继项时可解析。有多个后继项时，返回可选的完整选择器。按冻结材料路径重放继续使用 `--recording`。

provider 绑定声明公开路径、原生差异、连接、支持状态与原因。支持状态为 `live-selected-path`、`planned` 或 `unsupported`。旅程和主归属仅用于查询。移动主归属不改变 case 键、变体、材料身份或哈希。历史 `tier` 用于旧门禁，`required` 用于旧材料索引。
`--agent antigravity|codex|claude|pi` 在 source 能唯一确定时可省略：plan 从自身声明推断，
recording 从 manifest 推断，case 只有在只有一个可用 binding 时才自动选择；存在
多个 binding 时必须显式给出 `--agent`。显式值与推断值不一致时 prepare 失败。

外部 plan 的 caseId 是消费者自定义身份，不是官方 catalog case。它参与自身 fixture
的 plan 和 manifest 绑定，但不参与官方 case、资格或内置材料选择。
