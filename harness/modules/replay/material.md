---
type: Module Design
title: Replay 材料格式与所有权
description: 定义 material、证据域的布局与校验闭包、原生历史绑定、导出和格式兼容。
status: stable
---

# Replay 材料格式与所有权

每次成功录制产生一份可独立导出的 material。执行、录制业务和验证业务分别保存证据，通过身份与哈希引用同一 material。

## 数据布局与所有权

fixture 目录是持久控制面和唯一业务数据根：

```text
<fixture>/
  fixture.json
  current.json                     # 选择 material 与封存哈希；发布提交点
  official.json                    # 活动登记与结算 journal；空闲时不存在
  executions/index.json            # control/scheduling；不进入 final case
  source/
    plan.json                      # case 或 plan 的不可变来源副本
    history-seed/                  # 唯一完整冻结 seed；fixture source 生命周期
  packages/<materialId>/
    material/
      material.json                # package/material 身份与内容哈希
      source-plan.json             # 用户/case 原始 plan 字节，official 与 consumer 均保留
      plan.json                    # 唯一 material plan
      manifest.json                # 唯一完整 core 文件库存（不含自身与 material.json）
      report.json                  # capture report
      raw/
        raw.jsonl
        manifest.json
        transport.json
        stderr.raw
      history/
        seed/                      # material 内冻结 seed 的规范副本
        runtime/                   # 录制完成时的原生历史快照
      official-origin.json         # 唯一 canonical official origin
      origin/<connectionId>.json   # 逐连接 PID/supervisor 等启动证明
    executions/<executionId>/
      execution.json               # 领取时冻结的声明；状态/后出哈希在 result
      result.json                  # execution 结论、完整域 inventory、core 引用
      materialization.json          # 历史来源→派生目标及双向哈希
      history/derived/              # 仅必要变换后的封存字节，不复制完整历史树
      isolation.json
      prepared-plan.json           # 实际准备事实投影，不复制 material plan
      receipts/
        <connectionId>.json
        <connectionId>.process.json
        <connectionId>.result.json
    record/<runId>/
      result.json                  # 编排结论与精确 execution 引用
      report.json                  # record driver 业务报告
      driver-result.json           # record driver 业务结果
      peers/<connectionId>.json     # supervisor 进程事实与 running 通知
      stdout.log
      stderr.log
    verify/<verificationId>/
      verification.json            # 结论、身份、引用和完整域 inventory
      result.json
      replay-report.json
      driver-result.json
      peers/<connectionId>.json
      stdout.log
      stderr.log
  failures/official-record/<runId>/
    result.json                    # 归属条件见“多个 action execution”的编排输出规则
    stdout.log
    stderr.log
    driver-result.json             # driver 实际产生时才存在
    report.json                    # driver 实际产生时才存在
  prepare.json
  runtime/                         # overlay、私有配置；未结算 staging 不可删除
    routes/<action>.json           # 可重建的 SDK 宿主启动快照；不是持久 descriptor
```

`fixture.json` 只保存 schema、fixture 身份、工具身份、agent type、source 身份、
环境基线和连接合同，不在 action 执行期间改写。current recording、execution index
和 official 编排活动登记保存在受锁保护的可变文件中。

环境基线和每个 execution 的独立 workspace、HOME、config、tmp、历史 overlay
均位于 runtime。`packages/` 保存持久材料与证据；`source/` 只保存录制起点。
`executions/index.json` 是 fixture 控制面的调度索引，不是最终 case 文件。
目录释放时序见[fixture 目录所有权](fixture.md#fixture-目录所有权)。

`fixture.json`、`current.json`、execution index 和 `execution.json` 共同属于
schema 7 合同。归档 execution 只读，不作为当前 fixture 控制面。`material/` 是 material 核心，
record 在提交前组装并封存，半成品只在明确登记的 staging 中；
封存后不得追加、改写或重写其中任何文件，包括 plan、manifest、history 和历史哈希。
`executions/`、`record/` 和 `verify/` 是 package 内的独立证据域：

- `executions/` 由产生 execution 的 agent record 或 agent mock 写入；普通 mock 与
  official mock 使用完全相同的 descriptor、receipt、finalize 和校验合同。
  `materialization.json` 单独记录历史来源、派生目标及双向哈希；`isolation.json`
  记录有效环境、argv 和 cwd 关系，两类证据不能互相替代。
- `record/<runId>/` 由 official record 在 driver 结算后写入，引用精确 record
  execution；没有 parent 的直接 agent record 不伪造这一域。
- `failures/official-record/<runId>/` 由 official record 保存独立失败事实；归属条件
  只按[多个 action execution](fixture.md#多个-action-execution)中的编排输出规则判断。
- `verify/<verificationId>/` 由 official verify 写入，引用本次实际 mock
  execution 和连接；普通 mock 不产生 verify 域。

每个对象在每个 package 内只有一个 owner，目录名和文件位置由 ID 推导，不保存第二份
receipt 或指向 runtime staging 的持久引用。一次 record 或 verify 失败时，该域保留
失败结论和已有证据；其他域与 material 不变。同一 package 的多个成功或失败
verification 以独立 ID 并存；record run 与实际采集的关系遵循 execution 分配合同。

material 发布和 current 切换遵循[封存、发布与恢复](record.md#封存发布与恢复)。
旧 package 和旧 verification 保留，但不会被后续动作自动选择。

最终入仓 case 只保存独立 material，attempt 根就是 material 根：

```text
<发布的 material 根>/
  material.json
  manifest.json
  plan.json
  raw/...
  history/...
  ...
```

采用前校验完整 package；私有归档保存 review 选择的 material、execution、record、
verification 精确闭包及 `review.json`、`adoption.json`，维持 package 相对路径和原字节。
仓库只复制其中 material 的原字节，不发布旧 execution、record、verify 或证明文件。
固定索引绑定 `materialSHA256`，并记录外部 `adoptionSHA256`、官方 SDK 身份和资格摘要；
材料检查和内置生成只校验索引绑定的本地 core，不依赖归档路径。完整证据只在采用前
作资格判断；摘要不使缺少原录制业务证据的 standalone core 获得再次采用资格。

## 文件 owner 与校验闭包

以下是新格式的唯一所有权表；库存引用同一文件不形成第二个 owner。未列出的 provider
专用原生文件按所属 raw/history 库存保存；不能以减少目录为由丢弃来源或变换证据。

| 文件/域 | 唯一写入者与创建/封存点 | 读取方与保留理由 |
| --- | --- | --- |
| fixture.json、source/plan.json、source/history-seed/ | prepare；发布 fixture 前冻结 | record 的稳定来源；source 完整闭包库存由 fixture source 绑定，不再把整包藏进 baseline/template |
| prepare.json | prepare；成功结果或失败诊断落盘后保留 | prepare 结果与失败原因；不重复 source/core 完整库存 |
| `runtime/routes/<action>.json` | lifecycle；prepare/route 刷新时原子替换，随 runtime 删除 | CLI 脚本读取的当前宿主启动快照；非证据、不参与材料库存，不复制私有认证值 |
| current.json、executions/index.json、official.json | lifecycle；受同一 fixture 锁协调，可变 | 选择 current、调度当前 fixture 的 execution、恢复明确事务；不作为最终 case 内容 |
| material/plan.json、source-plan.json、manifest.json、report.json | agent record；成功 core 发布时封存 | replay 与来源检查；plan 是唯一派生材料合同，source-plan 是原字节来源，report 只陈述 captured |
| material/raw/ | capture 写入一次；成功时移交 core；失败时留 execution 的 capture/ | 严格回放与采集诊断；raw manifest/transport/stderr 原字节保留，不在 record/verify 复制 |
| material/history/seed/、history/runtime/ | agent record 组装并封存 | source 复验与 native history discovery；具体副本规则见[材料计划与运行配置](#材料计划与运行配置) |
| `material/official-origin.json、origin/<connectionId>.json` | 已授权的普通 agent record；core 发布前封存 | official provenance 与启动链，后续业务通过不能反向制造它们；consumer 不生成 |
| `executions/<id>/execution.json` | lifecycle 在领取时创建并冻结 | 声明 action、fixture/source、material ID、连接、limits、native 与工具身份；后出的 core 哈希和状态只进入 result，不回写声明 |
| `executions/<id>/prepared-plan.json、isolation.json` | 正常 native preparation；执行收尾前完成、随 execution 封存 | 实际准备事实与隔离策略，不用 verify overlay 证明原录制；prepared-plan 只保存实际协议项目、native argv/hash、limits、模型、case/binding、来源闭包哈希和隔离策略等非秘密准备事实；封存时与 canonical/source plan 哈希绑定，不复制整份 plan，不保存待重开的临时输入引用 |
| `executions/<id>/materialization.json、history/derived/` | 正常 history materialization；随 execution 封存 | 源/派生的包内引用、原生目标身份、变换类型、双向哈希及必要派生字节；不能并入 isolation 丢失变换信息 |
| `executions/<id>/receipts/*` | 对应 agent connection；本连接 finalize 后冻结 | 每连接协议/进程/通知结果；进程内连接不生成 process receipt |
| `executions/<id>/result.json` | lifecycle；全部连接终态并关闭写入后封存 | 唯一 execution 汇总结论、域 inventory、完整连接集合和 core/descriptor 哈希关联 |
| `record/<runId>/{report,driver-result,peers/*,stdout,stderr} 及实际 case 证据文件` | 本次 official driver-run；关闭所有 writer 后结算并封存 | 原业务、SDK/launcher 进程事实和零输出证明；汇总不再内嵌复制这些对象 |
| `record/<runId>/result.json` | official record；结算最后封存 | 独立编排结论、域 inventory、实际 record execution/core 引用、稳定 invocation 事实 |
| `verify/<verificationId>/{replay-report,driver-result,peers/*,stdout,stderr} 及实际 case 证据文件` | 本次 official driver-run；关闭 writer 后结算并封存 | 本次验证业务和 launcher 事实；内容即使与 record 相同仍是另一执行的事实，不能共享文件 |
| `verify/<verificationId>/result.json、verification.json` | official verify；依次封存 driver 进程事实和验证结论 | result 仅持有进程执行事实；verification 是唯一验证结论与域 inventory，引用本次 execution，不 snapshot material/record/fixture |
| `failures/official-record/<runId>/` | official record；归属按[编排输出规则](fixture.md#多个-action-execution)，封存按同一结算合同 | 独立失败事实；不以未知关联伪造无 material/execution |
| review.json、adoption.json | qualification/adoption；显式采用时 | review 选择已封存对象，adoption 绑定 review 哈希与采用身份；不重新保存闭包库存 |

`material.json` 保存 material ID、format、provenance、连接集合及 plan/manifest/raw 哈希，
不再内嵌 `officialOrigin`、完整 `files` 或任意运行位置。official-origin 是唯一完整
origin 对象，逐连接 proof 只引用其哈希与 run/execution/connection 身份，不复制 origin。
跨对象重复 ID/hash 只用于校验边的精确关联，不是对象副本。新 package 不另设 package.json。

prepare 的 source 完整文件库存只在 fixture source 控制合同保存一次；新 core 的库存
与它属于不同生命周期，必须包含可独立复验的完整来源字节。每个封存域只有一份完整文件库存：core 用 `manifest.json.files`，execution 用根
`result.json.files`，record 用其 `result.json.files`，verify 用 `verification.json.files`。
库存覆盖本域所有普通文件（含空文件），排除自己；core 还排除绑定 manifest 的
`material.json`，以免自哈希。manifest 通过 material.json 的 SHA-256 被外层绑定；
其余域结论的 SHA-256 由引用方绑定（例如 review）；没有引用方的独立失败结果仍
保留自己的完整库存与身份，不伪造上游成功引用。core 库存是 material 根相对，其余库存是 package
根相对并限制为本域前缀。库存必须与实际文件集合精确相等，不能只验证所列子集。
原生 raw manifest 的原格式库存继续存在，因为它是采集原件；框架不再生成并列
savedFiles/sourceFiles/driverFiles 的同义全量表或内嵌 report/business/完整 material。

跨域只保存根结论文件的路径、版本、ID、SHA-256 与所选 connection 集合。读取方沿
这些边验证每个域自己的库存，不把被引用域所有 files 再展开一遍。record/verify 引用
execution 的根 result 和最终 descriptor 哈希；verification 引用 core 的 material.json
及 manifest 哈希；review 选择 material ID、record run、verification 和必要 execution
的根结论哈希。adoption 只绑定 review 与目的 case/attempt 身份，不维护第二份选择清单。
不存在覆盖所有 package 追加域的可变“总库存”；旧 review 因而不会因新 verify 失效。

采集中的 raw 只有一个位置：execution 的 `capture/`。成功时停止写入，原子移动到
待封存 core，execution 结果改为引用 core；主连接保留 raw/，probe 保留其原生
remote-probe/raw/ 结构与原字节。移动前 execution index 登记 source、staging、目标
与 material/execution ID；core 发布失败则证据留在唯一位置，由该事务记录标明归属，
直接 agent record 也不依赖 official.json 恢复。失败采集保留 capture/ 与现有 stderr、帧和诊断，不生成假 material。
多连接属于同一 execution，core 按原生连接布局存各自 raw，一次采集只封存一份
execution，不为 main/probe 复制整棵树。

`peers/<connectionId>.json` 只保存监督器自己观察到的 started/reaped/PID/exit/cleanup
事实及 running 通知；最终通知的权威文件是 execution receipt 的 result，peers 只存
其路径与 hash。runtime 的通知传输缓存结算后删除，不再保留内嵌完整 final result 或
第二份 JSONL transcript。running 与最终 result 绑定同一不可变 descriptor 哈希；
后出的 material 哈希由最终 result 与 execution 汇总绑定，不能回写 descriptor。通知字段版本和
根基准与相应落盘对象相同。

## 框架路径与录制身份

框架持久化身份、哈希和根目录内的相对引用；执行时从调用方提供的 fixture 根目录
计算实际绝对路径。材料的身份不包含它在某台机器上的存放位置。
原始协议、原生历史、日志、用户提供的 plan 和参数保持原样，不执行路径字符串替换。

文件引用按 owner 域使用固定基准：fixture 控制文件相对 fixture 根目录，package
内的 execution、record 和 verification 证据相对 package 根目录，material 内部
引用相对 material 根目录。fixture 和私有归档维持相同 package 布局；最终 case 直接
发布 material 根，其内部引用和字节不变，不携带 package 证据域。
固定布局由 ID 推导，不重复保存路径；其余文件引用使用规范的 `/` 分隔相对路径。
读取前拒绝空引用、绝对引用、反斜杠、`.`/`..`、重复分隔符、非规范路径，
并逐级拒绝符号链接或非普通文件，防止逃逸声明根目录；不能先 clean 再接受。
引用中的 material/execution/run/verification/connection ID 必须与 owner 及被引用
对象一致；文件存在不能抵扣错 ID、缺失库存或未知版本。不引入通用
locator、路径占位符或对任意 JSON 字符串的替换机制。

| 字段或内容 | 持久化规则 | 运行时规则 |
| --- | --- | --- |
| material 的 `path`，connection/result 中的 material 路径 | 新材料不保存；控制面只保存 material ID 和内容哈希 | 从 fixture 的 `packages/<materialId>/material` 或最终 case 的 attempt 根定位 |
| fixture 的 `resourceRoot/workspace/home/config/tmp`，route 的 workspace | 固定布局不重复保存 | 根据当前 fixture 和 action 计算 |
| execution 的 `workspace/home/config/tmp/artifactRoot` | 固定布局不重复保存 | 根据当前 fixture、material ID、execution ID 和 action 计算 |
| fixture source seed 和非固定控制文件 | 保存 fixture 根相对引用及来源哈希 | 只访问 prepare 已复制并验证的 source 副本 |
| material 内的 history 和来源文件 | 保存 material 根相对引用及固定绑定映射 | 从所选 material 根读取，不查找原 seed 或旧 fixture |
| package 内的 record、verify、receipt 和 descriptor 引用 | 保存 package 根相对路径；文件哈希表使用同一基准 | 根据本次 fixture 或外部归档的 package 根读取 |
| launcher、框架命令中的 fixture 参数和目录环境变量 | 不保存可推导的本机位置 | 在启动前构造；工具身份仍须匹配 |
| `project/historyProject/_fixtureProject`、`native.cwd` 和原始参数 | 保留解释录制所需的身份与事实 | 不作为旧目录的文件读取入口，不替换为当前 workspace |

`protocolCwd` 是协议身份，不统一按 workspace 推导。record 和各 provider 的 mock
仍遵循各自合同；尤其 Codex mock 使用材料中的原始协议项目身份。`_fixtureProject`
所代表的录制工作目录继续用于解释已有历史和工具路径，不因它由框架生成而删除。
这些事实即使是绝对路径，也不要求对应目录存在。

新材料元数据不保存本机 `path`。已有材料中的该字段保留原字节，只作为旧格式事实，
不用于查找文件；加载器显式接收当前 package 的 material 根目录。导入不为更新位置
而重写旧 `material.json`、plan、manifest、历史或证据。fixture 的 current 指针与
材料文件分开保存；没有元数据的受支持旧材料，其导入身份保存在 fixture 控制面中，
不向旧 material 补写文件。

## 材料计划与运行配置

官方材料 plan 保存场景输入、实际使用的协议身份、原生参数、CLI 版本与哈希、
历史 seed 的 session 身份、文件绑定及来源哈希。它不缩减为原始 source plan 的副本：
录制准备阶段产生且回放或资格检查需要的事实必须进入材料闭包。
用户提供的 source plan 保持原字节并以哈希绑定。

新 official 与 consumer 都保存 `source-plan.json` 原字节，并从其生成唯一 material
`plan.json`。manifest.planSHA256、material.planSHA256、result 中的 planSHA256 均绑定
这个派生 plan；`sourcePlanSHA256` 绑定 source-plan 原件。official-origin 的 sourceSHA256
也绑定该原件，recordSourceSHA256 则绑定 prepare 冻结的 source 身份；不能混作同一个
hash。派生 plan 保留 source 未知字段和协议参数，只添加已定义的材料事实及 historyBindings，
去掉明确属于 runtime 的框架字段；用户 source 原件从不因此改写。consumer 的 plan 输入
version 1 不升版，material format 3 读者按上述新 plan/hash 关系解释，旧 consumer
material 的 planSHA256 仍按原格式绑定原始 plan，不追溯改写。

`root/home/config/raw`、`_seedRoot`、当前 driver workspace、结果文件位置和连接命令
属于本次运行配置，不进入新材料 plan。driver 分别接收材料 plan 和运行配置：
读取原始协议身份使用前者，访问本次文件和启动进程使用后者。材料中的
`_fixtureProject` 不再被当前 workspace 覆盖；`_recordedWorkspace` 不作为另一份
持久身份重复保存。已有材料中的旧运行字段只按旧格式读取，不能用于定位当前资源。

prepare 完整复制并校验所需 seed 来源闭包和项目快照；后续录制的来源一致性检查
对这份冻结副本执行。新 seed 不保存外部 `sourceRoot`，使用 fixture 内的明确引用。
来源 plan/manifest、历史文件及项目快照的哈希检查不能因去掉旧目录而省略，
也不能只保存哈希而漏掉需要复验的文件。已封存 seed 中的原项目身份保持不变。

history 在 fixture source 与 material 中各有一份不同生命周期的完整冻结来源闭包。
fixture 的 `source/history-seed/` 保存来源 plan/manifest、所需历史与项目快照的完整原树，
不只保存 selected files 或其 hash；material 的 `history/seed/` 保存本次使用的同一完整
来源闭包，供 export 后独立复验。不能要求 material 在原 fixture 删除后回读 source。

format 3 的唯一派生 `plan.json` 持有 `historyBindings` 表；不放在用户 source plan，
不再在 manifest.savedFiles/historySeed.sourceFiles 等处并列维护逻辑绑定。每条绑定明确
角色（seed/runtime）、原生 session/parent/child 身份、原始项目身份、native 目标相对路径、
material 根相对 source 路径与 SHA-256；SHA 必须与 manifest.files 的同一文件相等。
来源闭包的完整库存仅由 manifest.files 覆盖，绑定表只描述实际 materialization 的目标，
不得以绑定表仅选少量文件为由截断来源闭包。

035 的 `existing-children` 流程在一次 official record 内自行建立前置历史。
main 连接通过官方 SDK 执行 setup，结束真实父子任务并关闭后，agent record 保存
本次原生历史到 `history/seed/`；这份 seed 来自同一 execution，不引用其他 case
或外部资格包。`existing-children/setup.json` 与 material plan 的
`existingChildrenSetup` 绑定父子身份、setup raw/transport 哈希、历史绑定及完成时间。
probe 连接仅在本 execution 的 main 成功结算后启动，保存绑定 setup 哈希和开始时间的
`existing-children/observation.json`，在同一父身份上建立新的零输入观察入口。
Claude probe 的原生 argv 严格等于 setup argv 加 `--resume <parent UUID>`；
Codex probe 使用相同 argv，以原生 thread/resume 建立新观察。两连接各自的原始
协议与普通 receipt 均由公开 agent 命令拥有；probe 使用既有多连接的
`remote-probe/raw/` 布局，不新增官方专用 execution 路径。
官方 driver 分别校验 setup 创建、子完成、历史身份与正式观察发现；setup 失败不能
成为观察成功。后续 verify/mock 重放两个连接，并只读取 035 自己封存的材料。

`history/runtime/` 只保存录制完成时新增或已变化的原生历史。若某个声明的 runtime
目标与已保存 seed 文件身份相符且字节完全相同，绑定可以显式复用 seed 中那个文件；
不再存第二份物理文件。保留 native filename 与 session 身份，通过绑定让多个明确
目标读取同一文件；禁止跨无关历史按 hash 扫描去重、重命名为 hash、CAS 或通用 locator。
seed 与 runtime 各自有意义的不同字节必须同时保留，不能因为 sessionId 相同就覆盖。
material 内不保留并列 config/ 与 history-seed/ 历史树。

record/mock 把绑定内容复制到各自完整可写宿主 config/history 目标，不共享可写 hardlink。
Claude 必要的 cwd/project 派生只改允许的顶层身份，保留原 session ID、unknown fields、
数字字面量和原字节来源；不修改 raw/native 协议 init.cwd。materialization version 2
独立记录包内 source、必要 derived 字节、native 目标、sourceCWD/executionCWD、变换
类型与 sourceSHA256/derivedSHA256。必要派生字节只保存到本 execution 的
history/derived/，不复制整棵源树；运行时目标是可写副本，不是第三份持久来源。
materialization 完成、SDK 启动前校验 source 与实际派生目标的哈希；mock 返回前再
校验这些绑定文件未被修改。record 允许原生 Agent 更新其运行历史，按 history/runtime
保存变化后的新事实，不能把合法更新当成 source 被改写；冻结 source 仍必须重验。
归档读取方校验封存的启动时派生字节与变换关系，不重开旧 workspace。无派生时表明确为空，不伪造变换。

record 尚未有 core 时，用到的来源闭包随 capture 暂存；成功时移动进 core，再封存
materialization 的包根引用；失败时保留在 execution/capture/history-source/ 并按失败
域绑定。receipt 在封存前完成引用，封存后不能改写。mock 的来源只取 current core，
不得回退到 fixture source 或 route template。

执行流程如下：

1. prepare 导入并验证来源，保存唯一 fixture source seed、身份和相对引用。
2. record/mock 创建 execution overlay，按绑定把所需历史 materialize 到本次完整
   可写宿主环境，生成本次绝对 workspace、环境和启动命令。
3. record 原样采集协议和历史，分别保存唯一 material plan、规范 history 与执行证据；
   材料核心封闭并通过哈希校验后发布 current。
4. mock/official verify 从 current package 的 material 获取内容，从本次 execution
   获取运行位置；
   原始协议帧及严格匹配规则不变。
5. export 按 material 原字节复制为独立导出包；新目录中的 prepare 建立新的 fixture
   control 和 package 布局，不改写导入材料。

## 路径相关证据

录制隔离和当前验证隔离是两份不同执行的事实。录制时在真实执行环境中检查目录归属、
有效环境、启动参数和进程身份；新证据以 execution 身份、相对引用及哈希绑定结果。
归档后的资格检查验证这组封存证据及其关联，不用当前 verify 的 overlay 证明过去
录制正确。当前 verify 的隔离由它实际调用的 mock execution 独立证明。
已观察到的绝对 cwd、argv 可以保留为采集事实，但不能作为重开旧目录的依据。

旧录制证据按其原版本校验身份、哈希和路径关系，不访问旧目录，也不因含绝对路径而
自动拒绝。缺失证据、未知版本、关系冲突或哈希错误仍然失败；不能通过替换为当前
目录、只比较规范化哈希或忽略字段来接受材料。

CLI 结果通知与落盘 result 使用同一对象、同一 package 相对引用和同一证据版本，
不在通知端与落盘端做两套路径转换。running 通知同时给出 material ID，
因此 execution 创建后即可定位 `<fixture>/packages/<materialId>/`；消费者把
package 相对引用解析到该包根。fixture control 的包选择仍由 fixture 根和
material ID 推导，material 内部引用仍相对 material 根。私有归档使用相同 package
相对引用；最终入仓 material 不包含旧 execution 或编排结果引用。
公开 Go 运行时对象中的路径字段继续返回当前解析后的绝对值，字段含义不变；
这些对象不作为原始持久证据重新序列化或参与原字节哈希比较。

可移植性通过 export 后在新目录重新 prepare 验收。直接移动整个已准备 fixture
并继续运行不属于此合同；route 符号链接、launcher 和活动执行不因此获得搬迁保证。
原始回放 `init.cwd` 不变，SDK 对旧 cwd 与当前物理目录的身份校验不在此设计中改写。

## schema 版本与兼容

`fixture.json`、`execution.json`、execution index 和 `current.json`
是同一个 fixture 控制面合同，共用一个 `schemaVersion`。这些文件在 prepare、
record、mock 和切换 current 时一起写入并相互引用，分别版本会产生无法判定的混合
状态。material/manifest 保留自身格式版本；进程 receipt、官方编排和 verification
中的 `schemaVersion` 属于各自证据合同，不与 fixture 控制面版本比较。

| 合同 | 当前版本 | 兼容边界 |
| --- | --- | --- |
| fixture control 与新 execution descriptor（`fixture.json`、`current.json`、execution index、`official.json`、`execution.json`） | `schemaVersion: 7` | schema 6 及更旧 fixture 拒绝并重新 prepare；无迁移和混合读取 |
| material（`material.json` 及其核心布局） | `formatVersion: 3` | 无该字段的旧格式和 format 2 保持完整只读兼容 |
| official record/verify、native preparation/isolation | `schemaVersion: 3` | 域 inventory、引用基准及 plan 关联变化；1/2 按已定义旧合同只读 |
| official-origin.json | 保留既有 origin 字段合同（无独立 schemaVersion） | material format 3 只引用这个唯一对象，不再内嵌副本 |
| 逐连接 origin proof | `schemaVersion: 2` | schema 1 的内嵌 origin 改为 originSHA256；原采集 PID、身份语义不变 |
| history materialization | `version: 2` | version 1 的运行树引用改为包内源/派生字节引用，并增加 native 目标绑定；旧版按原格式只读 |
| mock 协议 receipt | `schemaVersion: 2`；`version: 1` 回放结果语义不变 | schema 1 的 recording 是 fixture 根相对引用；schema 2 改为包根的 material/，旧 receipt 按原合同只读 |
| native recording/raw manifest、process receipt | 保留各自已有版本 | 原始帧和采集文件不改字节；process receipt 的 tool/cwd 是观察事实，无新文件定位语义 |
| execution 根汇总 | `schemaVersion: 1` | 新增对象，定义状态、inventory 和发布事实；不借用 control schema 7 或 agent result schema 3 |
| agent result 与 CLI 通知 | `schemaVersion: 3` | schema 2 为 fixture 根相对引用；新版本增加必填 materialId 并改为包根相对引用，旧对象只读，不能混用 |
| 私有归档的 `review.json`、`adoption.json` | `schemaVersion: 2` | version 1 只读兼容，不重写旧证明文件 |
| official driver 运行配置 | `schemaVersion: 1` | 与 material plan 分开；不识别该版本的 driver 在启动前失败 |
| CLI 宿主 route 快照（仅 runtime） | `schemaVersion: 1` | 新的短生命周期读接口，不与 driver runtime 1 或控制面版本混判；删除 runtime 后不可使用 |

控制面使用 schema 7。新 `material.json` 使用 `formatVersion: 3`，不含 `path`，
并绑定 package 内唯一 material plan 与 canonical history。material core 在成功
record 发布后不再改变；同一 package 的后续 record 报告与 verification 只能在
独立证据域新增文件，不能更新 material manifest 来登记新证据。

结果通知与持久 result 使用 schema 3，不能把 schema 2 的 fixture 相对路径静默解释为
package 相对路径。新的 official record/verify、native preparation/isolation 使用 schema 3。
mock receipt 的 recording 引用基准变化，故 schema 1 升为 2，内部回放结果 version 1 不变。
material 根 manifest 的完整库存语义由 format 3 定义；`raw/manifest.json` 的原生格式不变。
origin 的唯一性由 material format 3 的引用结构表达；逐连接 proof 删除内嵌对象，故单独
从 schema 1 升为 2。materialization 的 source/derived 改为包内封存文件引用，native
target 单列为逻辑运行目标，故从 version 1 升为 2，不套用 isolation 的版本。各域版本独立判断，不从目录名或“最新”文件猜测 version。

持久化语义发生不兼容变化时才升版。以下任一变化必须升版：

- 删除或重命名字段，改变类型、单位、编码、必填性或缺失时的默认语义。
- 改变现有字段、身份、哈希、路径、状态或文件间关联的含义。
- 新增字段后旧版 reader 不能忽略该字段，或新版 reader 无法继续读取旧数据。
- 改变严格回放、failure class、证据归属等会影响既有持久化结论解释的规则。

仅修改注释、错误文案或内部实现，或者新增旧版 reader 可以忽略、缺失时有明确默认值
的可选字段，不升版。版本号单调递增，每次不兼容变更只加一，不复用已发布的值。
一次连贯的破坏性变更只升一次；不能为尚未发布的多个字段分批升版，也不能保留中间
格式。版本号、兼容判断、相关规格和拒绝旧版的测试必须在同一个变更中提交。

兼容交付先提供 reader/validator，再启用 writer，最后接入采用与快照生成：

1. 读者同时按明确格式识别旧 core/legacy 证据与新 package；旧 data 的检查仍走旧合同，
   不重新序列化或升级原文件。新格式的未知/混合字段和版本在执行前失败。
2. 新 prepare/agent/official 统一写 control 7、material 3 及表中对应域版本，不能写
   新目录却沿用 schema 2 通知。未升级的 executable/driver 通过身份和版本检查拒绝，
   不在同一 fixture 混跑新旧 writer；driver runtime 1 的请求结构保持不变。
3. qualification/adoption/builtin 只按 review 选择的域读取库存；新采用使用新布局，
   旧采用仍可读但不自动改树。新旧读取和拒绝路径均达到离线接缝验收后才能启用发布。

读取持久化合同前先校验版本。fixture 控制面只接受当前 `schemaVersion`；更旧和更新
的版本都在执行前失败，不按当前字段猜测、不迁移、不双读，也不接受混合版本目录。
fixture 由调用方拥有且可重新 prepare，因此控制面的兼容窗口为零：升级后重新
prepare；需要保留的材料先用旧工具 export，再用 `prepare --recording` 导入新
fixture。material/manifest 的旧格式按自身合同只读处理，不因控制面升版而改写。
归档 execution descriptor 可以按其旧版本读取证据；它不参与新 fixture 的 Open、
调度或 join，因此不构成新控制面的混合版本。
已采用材料中的 review、adoption、official replay 和 raw 对象保持原字节与 Git
object 身份；新 reader 读取旧布局不等于迁移或重写。新入仓 case 才使用当前
package 和 review/adoption 合同。
`schemaVersion` 不是工具版本、协议版本或 SDK 版本，不能互相替代。

## export

export 把 current recording 中封闭的 material 核心原字节复制到 fixture 外：

- 包含 material identity、plan、manifest、raw、绑定历史和来源哈希。
- 不包含整个 fixture、control、其他 package、execution、record、verification 或 runtime。
- 不产生 verified、admission eligibility 或 admitted 结论。
- 不修改 current recording、package、execution index 或 fixture 状态。

目标目录必须位于 fixture 外且尚不存在。工具先写入同父目录下的临时目录，校验副本
哈希，再原子 rename 为目标目录。导出根就是 material 根，不额外套一层 package
目录。export 可以重复执行；不同目标互不覆盖。导出包可以作为下一次
`prepare --recording` 的输入。

只要 fixture 中的材料仍存在且哈希有效，就可以重复 export。legacy 的“core”就是
按原合同导入的完整旧树；其中原有内嵌 official-replay/review/adoption 不被剥离或
重排。export 不添加新 package 的旁挂证据，也不以删除旧证据来伪造更小的新 core。
完整证据包的私有归档与 material 发布、core export 是不同边界：归档依 review 选择
完整已封存域，发布和导出只复制 core。只导入 standalone core 缺少原 record 业务证据时可以
mock/export，不能仅凭新的 verify 重建原采集通过或取得采用资格。
