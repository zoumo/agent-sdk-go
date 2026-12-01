---
type: Module Design
title: Replay 录制与发布
description: 定义原生双向采集、目标与连接、材料封存、current 提交点和失败恢复。
status: stable
---

# Replay 录制与发布

## agent record

agent record 是 SDK 启动的录制代理。它使用 prepare 提供的录制来源和隔离环境，
创建 execution，启动或连接真实 Agent，转发双向协议并保存原始帧、stderr、plan、
manifest、历史快照、采集和清理结果。它不启动官方 driver，也不编排 SDK 业务。
官方 driver 与消费者 SDK 宿主都使用这一公开进程接口。

record 成功要求本次采集、材料闭包和清理达到自身合同。成功后生成不可变 material，
并原子替换 current recording。package 只以该 material id 命名，
execution id 独立；
失败或不完整的采集保留部分 package、execution、stderr 和已有帧，不封存成功 material；
提交前失败不改变 current，提交后交付失败按封存合同明确报告。record 不执行官方验证、资格判断或采用，新材料不继承旧验证证据。

record 不等待父 driver 的最终业务报告，也不以业务断言结果决定采集是否成功。
material 在采集完成时封闭；driver 随后生成的业务报告保存在官方编排记录中，通过
execution ID、material ID 和哈希关联，不回写已发布 material。采集通过与官方
业务通过分别记录；后续业务失败不撤销已经完成的采集，也不能把编排结果标成成功。

record source 与 current recording 分离：每次 record 使用 prepare 固化的同一
plan、协议 cwd 和来源身份。缺少 plan、协议 cwd、目标或必要参数时，在领取
execution 前失败。

## 原始协议帧

每条连接的采集文件使用 stdio JSONL v1。每行保存一帧，回放时按录制方向交付或匹配该帧。[严格回放](mock.md#严格回放)

| 字段 | 写入规则 |
| --- | --- |
| `ordinal` | 本条连接的正整数顺序号，回放依此顺序读帧。 |
| `direction` | `c2s` 表示从 SDK 发往 Agent，`s2c` 表示反方向。 |
| `channel`、`epoch` | 实际采集的协议帧写入 `protocol`、`1`。多条声明连接各自保存帧序列。 |
| `elapsedMs` | 从采集起点经过的毫秒数，为非负整数。 |
| `wire` | 当时传输的单行 JSON 对象，保留字段、键顺序、嵌套和数字字面量。 |

stderr 与协议流分别保存，包括零字节输出。执行限制约束帧数、单帧和总字节数。超限、非法消息或对端异常退出时，保留已捕获的帧、stderr 和具体失败原因。合成场景可以声明延时或断开连接，实际采集帧不写入这些故障指令。

## Consumer plan

`prepare --plan` 读取 version 1 的 JSON 文件。v1 消费者录制声明一条 `main` 连接。

| 字段 | 要求 | 用途 |
| --- | --- | --- |
| `version` | `1` | plan 格式版本 |
| `agentType` | `antigravity`、`codex`、`claude` 或 `pi` | 与显式 `--agent` 或推断值一致 |
| `caseId` | 非空字符串 | 消费者定义的身份 |
| `driverProfile` | `consumer` | 消费者录制 |
| `project` | 绝对路径 | SDK 发给 Agent 的原始协议项目路径 |
| `model` | 可选字符串 | 隔离环境中的模型名 |
| `cliVersion` | 可选字符串 | 原生 CLI 版本证据 |
| `scenario.files` | 可选对象 | 相对路径与文本内容的映射 |
| `scenario.parameters` | 可选对象 | 消费者解释的参数 |

工具保存 source plan 原字节，在 material plan 中保留未知字段。
历史种子通过 `--history-seed` 导入。`scenario.files` 仅接受文本文件内容。
认证和配置来自原生允许项。
[材料计划与运行配置](material.md#材料计划与运行配置)、[环境与隔离](fixture.md#环境与隔离)

消费者保管并发布自己的材料。消费者材料保留 `consumer` 来源，导入与导出沿用该来源。
`official verify` 在查不到适用 verifier 时失败。官方采用需要从官方 case 重新录制。
[信任与入仓](verification.md#信任与入仓)

## 原生启动参数

消费者使用本地 CLI 录制时，`--cmd` 接收可执行文件的绝对路径。Replay 将 `--` 后的
参数原样交给该可执行文件。Go 库的 `RecordAgentOptions.NativeArgs` 使用相同规则。
消费者负责选择 Agent 的 stdio 启动参数。Replay 生成的执行描述、清单和回执省略
消费者启动参数，协议流与 Agent 的 stderr 仍按原字节采集。

Mock 的 `connection.args` 和 launcher 在 Replay 选项后放置 `--`。分隔符后的 SDK
参数可以包含新增选项，且不会写入执行证据。Mock 拒绝 Agent 帮助、版本探测及显式
声明与 stdio 不兼容的传输或格式。回放仍按当前材料匹配协议帧。

官方录制、旧版 mock CLI 参数和 Go 库的可选 `MockAgentOptions.NativeArgs` 声明
继续使用已审查的 stdio 参数。Codex 支持 `app-server` 和 `--listen stdio://`。
Claude 支持 `--output-format stream-json`、`--input-format stream-json`、
`--permission-prompt-tool stdio`、`--verbose`、`--include-partial-messages`、
`--model=...`、`--resume=...` 和 `--await-claim`。Pi 使用 `--mode rpc`。

## 远程录制与命令边界

agent record 内部提供 stdio 与认证 WebSocket 的双向桥接，不提供独立 connect
命令。目标由调用方显式声明为本地 executable/argv 或已有远程 endpoint，两者
互斥；远程认证通过私有运行文件传入，不进入 fixture 的持久证据。official record
可按官方 case 需要准备远程服务并将目标交给 driver，driver 仍启动 agent record。

本地与远程目标复用相同的采集、execution、原始字节和 receipt 合同。远程模式
不启动本地 Agent CLI；record 只关闭自己建立的 WebSocket 连接，不把断开连接
等同于终止远端服务，不发送隐式服务关闭 RPC。官方编排启动的服务由编排负责等待
和清理；调用方已有服务不属于 record 的清理对象。保留认证校验、帧边界、字节限制、
双向转发、客户端 EOF、超时、取消和连接关闭的失败证据。

## 封存、发布与恢复

material、execution、record、verify 分别封存。封存意味着关闭该域全部 writer、等待
本域拥有的进程与子进程退出、完成 EOF/cleanup 检查、校验身份与完整库存，然后发布
最后的结论文件；封存后不再补字段、重算库存或覆盖结论。失败域也按实际存在的文件
封存，缺报告与零字节日志分别表达，不能把文件不存在当作零输出。

record core 不依赖父 driver：最后一个声明连接完成后，先完成采集与自身资源清理，
停止 raw/history writer，组装 core，校验闭包，原子发布 material/，再以原子替换
`current.json` 作为录制发布提交点。current 包含 material ID 和 core 封存哈希，不能
指向半成品。fixture execution index 在提交前保存明确的 publishing 事务（新旧 current、
execution/material IDs 和已校验 hash），所以恢复不依赖扫描目录或 mtime。连接 passed
不等于整个 execution passed，更不等于已提交 current。

提交点之前失败，旧 current 不变；已封存但未选中的 core 可以留作失败诊断，不冒充
成功 record。提交之后通知写失败、索引收尾失败或父 driver 失败，不能回滚已经可被
读取的 current：返回明确的 delivery/cleanup 失败及 `publicationCommitted: true`、
精确 material ID。提交前该值为 false。通知先原子落盘同一对象再发送；发出的每条完整 JSONL 与其落盘
快照一致。若最终通知只写了部分字节就失败，不能把半行当通知；在 execution 域封存前
持久化 delivery 失败（保留提交事实），通过退出码/stderr 报告，调用方读回权威结果。
成功发出的最终通知不再被事后重写为另一结论。agent result schema 3 同时区分 connection/
execution 状态、采集/发布事实和交付错误，不能用一条 failed 擦掉已提交事实，也不能
在未通知成功时对调用方报告全成功。重复调用 record 是新采集，不是发布重试。

编排结算采用一次同文件系统 rename。official.json 在启动 writer 前登记 mode、
runId/verificationId、fixture、staging 的 fixture 根相对位置和已知 material/execution
身份；在 rename 前写入精确目标及 settling 阶段，关闭 writer、剔除运行输入，并以
目标基准构造结论和库存。移动本次证据目录到 record/verify/失败域后校验封存结论，
最后清除活动登记。只有临时目录移动，不同时保留 staging 与目标副本；持久结果中的
引用从一开始就按目标包根构造；无 material 的失败域引用以 fixture 根为基准，
其 inventory 只能覆盖 failures/official-record/<runId>/ 前缀。verify 的 material 在开始时已固定；无 mock 时仍可在
该 package 下封存失败 verification，不能伪造 execution。

Open 只读检查明确登记的未完成事务并报告可用/中断状态，不隐式恢复或写盘；
下一次 action 在锁下执行恢复。仍有 writer 或不能证明进程
全部退出时返回 busy/cleanup 诊断，保留 journal 与唯一 staging，不能抢占或清理；
单个 PID 不存在不能证明整个进程组结束。可以证明全部 writer 关闭时，按 journal 的
ID/目标/哈希恢复：未提交 current 保持原选择，已提交 current 校验后完成索引收尾；
未完成 execution 标为 interrupted/failed，不重放 Agent、不补成功业务；staging 与
目标只允许一处存在，rename 后中断按目标库存完成结算。两处均存在、关联丢失或哈希
冲突时 fail closed 并保留证据，绝不按 latest 修复。已封存域只读，不因恢复重写。

runtime 的私有配置与可写宿主环境可在全部进程退出后删除；未结算的 staging 是唯一
失败证据，必须先完成上述结算，不能按“runtime 可丢弃”提前删除。删除整个 fixture
仍是调用方主动放弃其全部证据；工具不把这个动作伪装成结算成功。prepare/export 用
同父目录 staging 与原子 rename 发布，失败不留下可用半包；采用先校验所选闭包再
发布 attempt，最后原子替换固定索引。索引发布失败保留旧索引和已验证 attempt，按
相同 review/hash 幂等重试，不能覆盖不同内容或重复造 attempt。

## CLI 结果与通知

`agent record` 和 `agent mock` 通过 `--result-fd` 向调用方提供 JSONL 通知。调用方传入
独立的可写文件或管道描述符，编号至少为 `3`。协议 stdout 仍承载 Agent 协议。
launcher 转发原生参数。需要通知时，调用方用 route 的 `command` 与 `args` 直接启动进程，
并在原生参数分隔符前加入 `--result-fd`。

领取 execution 后，命令先写 `running`，结算时写 `passed` 或 `failed`。
领取前失败通过退出码和 stderr 报告。持久结果与通知使用同一 schema 3 数据对象。
持久路径为 `packages/<materialId>/executions/<executionId>/receipts/<connectionId>.result.json`。
无通知描述符时，Replay 仍写入持久结果。

结果用 `fixtureId`、`materialId`、`executionId`、`connectionId` 和 `command` 标识执行。
`executionSHA256` 绑定不可变 descriptor。`execution`、`receipt`、`result` 及 mock 的
`processReceipt` 是 package 相对引用。调用方用 fixture 根和 `materialId` 算出 package 根，
再解析这些引用。成功 record 的最终通知及 mock 通知还包含 material 身份和 plan、manifest、
raw 哈希。调用方使用本次通知明确标识的 execution。多连接各自使用独立通知描述符，
整体成功由 execution 汇总状态确认。

每条通知最多等待 1 秒，包括取消后尝试发送的最终通知。若管道关闭或无人读取，
命令报告交付失败，持久结果仍可读取。record 的 `publicationCommitted` 记录 current
是否已更新。[结算与发布](#封存发布与恢复)

`agent mock --progress-fd` 使用另一个编号至少为 `3` 的描述符。到达完整消费点时，
Replay 写入字节 `1`。SDK 此时可关闭写往 mock 的一端，继续读取回放输出。
最终回执还校验客户端 EOF、额外字节和清理。[严格回放](mock.md#严格回放)

## 失败与证据

record 和 mock 的失败分为领取 execution 前后两类：

- **领取前失败**：fixture 不存在或忙碌；record 没有可执行的 record source；
  mock 没有 current recording
  或兼容的连接声明。工具不创建 execution，直接返回诊断。
- **领取后失败**：真实 Agent、采集传输或回放连接在执行中失败。工具必须保留
  execution descriptor、已产生的原始帧、stderr、连接 receipt、进程状态和清理结果，
  并按统一 finalize 路径结束 execution。

领取后失败还必须记录机器可读的失败类别，至少区分 canceled、aborted、transport、
strict-replay、timeout、cleanup 和 internal。`FullConsumption` 已触发、`ClientEOF`
为 true 或连接 receipt 看起来正常都不能覆盖这些失败；abort 不得伪造客户端 EOF。
库 `Wait` 与持久 execution index 的结论一致，并在返回前完成 replay/finalize
goroutine 收尾。

verify 前置检查失败直接返回诊断；开始验证后，无论 driver 启动失败、业务失败、
超时、取消或缺少 mock 证据，都在 verification 中保留已知事实和失败原因。
未产生 mock execution 时明确记录未启动，不补造 execution。已产生的 mock
execution 按 mock 自己的 finalize 合同保留；verification 写入失败不能改变其结论。

official record 同样保留 driver 启动、业务、退出和取消事实，引用已经产生的
record execution/material；确认未启动与关联未知分别记录。失败证据的归属只按
[多个 action execution](fixture.md#多个-action-execution)中的编排输出规则结算或保留未结算事实。
driver 在采集发布后失败，
record run 为失败，但已发布材料及其 current 指针不因业务失败回滚。等待子进程退出
后才能结算 staging 并结束编排登记；未清理完成不能报告成功。

record 提交前失败时，current recording 不变；提交后失败保留提交事实；verify 失败时 current recording 不变；
mock 失败时 current recording 不变。失败 attempt 的部分 package、execution 和
record/verify 域保留供诊断；只有完整、成功且被 review 选择的证据闭包可以资格归档，
对应 material 才可入仓。
任何失败都不能删掉旧材料或旧验证证据。

工具按[封存、发布与恢复](#封存发布与恢复)区分采集、current 提交、通知交付与编排结算；
不能把多文件更新描述成一个原子事务。official driver 的临时输出先
位于 runtime，结算后只发布为 package 相对路径；持久证据不能指向已删除的 runtime。
verification 在 driver 和 mock 的事实落盘后写入自身结论，之后才可显式采用。
索引更新失败时，未索引的 execution 或 package 保持可诊断状态，不能伪装成成功。

凭证、认证变量和原生私有配置只写入 fixture/runtime 中的私有运行文件，不进入
fixture.json、material、execution、官方编排记录、verification 或 export 包。
远程 token 文件可以位于 runtime 或 fixture 外，不能位于 fixture 的持久证据区。
