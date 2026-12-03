---
type: Module Design
title: Replay 官方验证与采用
description: 定义官方 driver 的业务事实、精确材料与 execution 的关联、审核与发布条件。
status: stable
---

# Replay 官方验证与采用

## official record

official record 选择当前 fixture 的精确官方 case/binding 和 driver，准备 SDK
宿主环境并启动 driver；driver 通过官方 SDK 启动公开 agent record，后者才负责
真实 Agent 和录制 execution。official record 只持有编排状态、driver 进程及业务
事实，不创建自己的协议 execution 或第二套 overlay。消费者 plan 无适用官方
录制 driver 时，在启动 driver 前失败；消费者仍可直接使用 agent record。

official record 向 driver 提供 agent record 的命令、真实 Agent 目标和参数；driver
必须使用该命令，不得直接绕过录制代理启动真实 Agent。official record 保存实际
SDK/driver 身份、业务报告、退出状态及实际 record execution/material 的精确引用。
SDK 宿主应用 agent record 的正常环境合同。启动失败、未触发、业务失败和采集失败
分别保留事实，不把 driver 成功退出等同于录制完整。

driver 的结果通过普通 launcher result fd 返回 material、execution 和
connection ID，official record 不从目录时间或“最新 package”推断归属。driver 的
临时输出先位于 runtime；结算时只把本次 `record/<runId>/` 发布到已由 agent record
创建的 package，并引用其中的精确 execution。材料发布后父 driver 才失败时，
current 与 material 不回滚，`record/<runId>/result.json` 记录失败结论且不能入仓。
在 driver 尚未触发 agent record 时，不伪造 package、material 或 record 域。

编排成功要求官方业务断言通过、所需录制完整且进程退出和清理成功。官方录制事实
与 material 来源身份必须可核验；仅给外部采集填写官方 case 名称不能取得官方资格。
编排事实缺失或失败时不能据此采用材料，仍须遵循既有官方验证与资格合同。

### 录制模型选择

官方 case 真实录制遵循以下模型选择顺序（按目标 Agent 的原生或路由模型名传入 `--model` 与 `--initial-model`）：

1. 默认使用 DeepSeek 模型（例如 Codex 的 `auto/deepseek-v4.1-flash-1017`、Claude 的 `auto/deepseek-v4.1-flash-1017[1m]`、Pi 的 `magpie/auto/deepseek-v4.1-flash-1017`）。
2. 需要切换模型的 case（同时配置 `--initial-model` 与 `--model` 的双模型场景）使用 `glm-5.3` 作为切换模型（例如 `auto/glm-5.3`、`magpie/auto/glm-5.3`）。
3. 当 DeepSeek 与 `glm-5.3` 均不可用时，回退使用 `gpt-6.1-terra` 或 `gemini-4-neon`。

实际使用的模型字面值由录制计划与原生协议帧如实记录，不用于改写既有已采用材料的历史模型记录。

Antigravity 在材料计划中记录原生请求的模型字面值，并用 `modelBackend` 标识 Google、回环或其他配置的模型后端。受控回环录制验证真实 CLI 的 ACP 行为。模型服务的兼容性需要单独验证。

## official verify

verify 只评价 current recording，并绑定其精确 material 哈希。它不修改、
不消费、不替换 current material，也不读取旧的 action 参数。

verify 只对具有适用官方 verifier 的材料执行。当前材料必须具有精确的官方 case
身份、agent binding 和 provenance；外部 plan 录制、consumer material 或仅自称
official 的材料没有适用 verifier。没有 current recording 或没有适用 verifier
时，verify 在启动 driver 前失败，不产生空验证成功。

official verify 只负责驱动和记录事实：

1. 校验并固定 current material 的身份和哈希，登记本次 verification。
2. 选择官方 driver，提供正常的公开 mock 命令和 SDK 宿主环境。
3. 启动 driver，由 driver 使用官方 SDK 调用公开 `agent mock --fixture-dir ...`；需要
   多连接时使用材料声明的连接参数。mock 自己创建和结束 execution、管理 overlay、
   连接、receipt 和清理，并把 execution 直接写入 current package；verify 不预分配
   这些对象，也不覆盖 mock 的材料选择。
4. 保存 driver 的业务报告、实际 SDK 身份、退出状态和诊断，核对本次实际调用的
   mock execution、连接 receipt 和进程退出事实，在同一个 package 新建唯一的
   `verify/<verificationId>/`。

driver 必须明确报告实际调用对应的 execution ID 和连接 ID；verify 核对这些引用
属于当前 fixture、绑定本次固定 material，且覆盖所需的全部连接。不能通过扫描
目录、选择最新 execution 或复用其他成功回执来猜测归属。普通 mock 也使用相同的
execution 身份与结果接口，不增加内部回放命令或跳过 execution 的 verify 模式。
SDK 宿主应用 mock 的正常环境合同；verify 不创建第二套协议 overlay。

verify 管理自己启动的 driver 的超时、取消、等待退出和诊断。driver 负责关闭 SDK
及其启动的 mock 并记录退出事实；mock 负责自身资源清理。driver 提前退出、mock
未启动、未退出或缺少证据都必须记录为失败；verify 不能替 mock 生成成功 receipt。

一次 verification 的通过要求：

- material、plan、manifest、raw 和绑定历史哈希有效。
- 官方 driver 对被验证 case 的业务断言通过。
- 所有声明连接严格匹配并完整消费。
- 客户端 EOF、进程退出和工具自有资源清理成功。

验证证据记录 material 哈希、case/binding 身份、工具、driver、实际安装的官方 SDK
身份、driver 进程结果及本次 mock execution/连接的精确引用。协议 receipt 保存在
mock execution 中，verification 引用并核验其内容哈希，不复制第二份 receipt。
`verification.json` 每个域只保留一个权威结论和一个完整可校验 inventory；
`result.json` 与 `replay-report.json` 保存 driver 执行事实，不把内嵌报告展开复制。
同一 package 可以追加多个独立 verification；每个验证绑定本次 execution 和连接，
不扫描 latest。current recording 被新的 record 替换后，旧 verification 仍属于旧
package/material，但不能证明新 current；verify 结论不能转移或继承。

verify 默认只产出证据。只有显式要求写回仓库时，才在同一精确验证结论上执行资格
检查、私有归档和原子采用；采用失败保留验证证据、旧索引和旧材料。

### 行为与证据

[行为目录与发布清单](../../acceptance/validation-cases.md#行为目录与发布准入)定义业务通过条件。验证结论指明合同版本、行为键、具名变体及 provider。每个断言关联本次执行的 ID 与具体观察。多个行为可以引用同一材料，前提是各行为可独立执行并完整消费材料，或在同次完整执行中分别取得可追溯的断言证据。旧录制与旧验证继续使用冻结的原始身份。仅匹配历史选择器、仅观察组合流程的某个阶段或仅有材料采用记录，都不足以声明当前合同通过。

## 信任与入仓

工具区分四层结论：

| 层级 | 含义 | 产生方式 |
| --- | --- | --- |
| Action success | 某次 agent 协议执行或 official 编排按自身合同完成 | agent execution 或官方编排结果 |
| Verification passed | 精确 material 通过官方 verify | verification 引用的 driver 事实与 mock execution 证据 |
| Admission eligibility | 材料具备进入默认 case 库的资格 | 显式资格检查 |
| Admitted | 材料已归档并写入默认 case 库 | 显式采用 |

- record 的采集/发布事实与结果交付分别记录，不表示官方业务验证通过。
- official record 成功要求采集与官方业务事实均完整，不表示已通过 official verify 或采用。
- verify 通过只对绑定的 material 哈希有效，不代表已入仓或允许公开发布。
- mock 成功只表示协议回放、退出和清理完成；消费者业务结果由消费者报告。
- export 成功只表示字节复制和哈希校验完成，不提升任何可信等级。

只有同时满足以下条件的 material 才具备默认 case 库的入仓资格：

- 身份是精确的官方 case 和 agent binding。
- provenance 为 official。
- 官方录制业务事实完整、通过并与精确 material 关联；已有材料内的原生业务证据
  保留原字节，新增编排记录通过身份和哈希绑定，不以缺少事实推断成功。
- 对该精确 material 的官方 verify 通过。
- 资格检查确认来源、录制与验证隔离、业务结果、material 闭包和哈希均有效。
- review 明确选择 material ID 对应的 package、record run、verification 及其引用的
  execution；证据闭包包含全部声明连接和所需 receipt，而不是扫描最新目录或复制
  整个 record 树。

资格判断和采用都不能由 record、mock 或 export 隐式触发。采用是显式、
原子、可重试的仓库写入；写入前保留旧索引，写入失败不删除已验证材料。
采用先把 review 选择的完整封存闭包及证明文件保存到私有归档，再把 material 原字节
原子发布到最终 attempt 根并写回索引。最终 attempt 不包含旧 execution、record、
verify、review、adoption、control 或 runtime。索引保存材料描述文件哈希、归档采用
证明哈希、官方 SDK 身份和资格方法/时间；内置生成检查材料完整性与身份，不重新打开
外部证据。归档失败、证据缺失或资格检查失败不能发布。原始 plan/raw、material 内
来源与历史绑定保持不变。用于后续真实录制的已合格历史种子仍须来自完整证据包，
不能仅凭已发布 core 或索引摘要推断录制业务通过。

consumer material 和外部用户自行保存的录制可以进入自己的 fixture、由用户自己的
验证流程评价并通过 export 保存，但不能冒充官方 case 验证，也不进入默认 case
库或内置快照。
