---
type: Module Design
title: Replay 严格 mock
description: 定义协议匹配、提供方关联规则、进程内流的归属、完整消费信号和多连接通过条件。
status: stable
---

# Replay 严格 mock

## agent mock

mock 只把 current recording 作为原生协议对端。它不检查 current 是否 verified，
也不要求 mock 之前执行过 verify。没有 current recording、材料格式不兼容或连接
声明不可用时，mock 在领取 execution 前失败，不能产生空成功。

普通 mock 和 official mock 都把 execution 直接写入 current package 的
`executions/<executionId>/`，使用相同的 descriptor、isolation、prepared plan、
receipt、finalize、索引和 fail-closed 校验。普通 mock 不创建 `verify/` 域，也不
需要 official verifier；official verify 只引用 mock 已经产生的 execution，不在
自己的目录生成第二套连接或 receipt。mock 失败仍保留该 package 内的执行证据，
current 指针和 material 不变。

mock 不执行录制中的 shell、文件编辑、hooks 或模型调用，也不重建其业务副作用。
它不模拟 Agent CLI 的版本、帮助或其他元命令。消费者负责启动 SDK 宿主、应用
prepare 返回的环境和 workspace，并自行执行与报告业务断言。

每次 mock 创建新 execution。普通流程只有 `main` 连接；只有 case 确实声明多个独立
原生客户端生命周期时才允许多连接。同一 execution 的连接可以并发，但每个声明连接
最多启动一次，并分别完成严格匹配、完整消费、EOF、退出和清理。

mock 结果分别给出本次连接状态和整个 execution 状态；连接 `passed` 不代表其他声明
连接已经完成。mock 进程 receipt 不记录 `cwd` 或 `workspace`；执行位置和协议项目
身份以 execution 身份解析出的 workspace 和明确的 `protocolCwd` 为准。为兼容 v1，
校验器忽略旧 receipt 中可能存在的这两个字段，回放和历史文件始终从 fixture/execution
根定位。

库 mock 的 `ExecutionReport` 覆盖 execution 声明的全部连接，并从 descriptor、
index、receipt 和 result 重新校验生成。进程内连接记录 `transport=in-process`、
`nativeLaunched=false` 和空 `exitCode`，不得伪造 PID、executable 或进程退出。
报告依赖的事实缺失或哈希不一致时 fail closed。流归属、半关闭和收尾顺序见
[进程内流](#进程内流)。

官方 driver 和 CLI 消费者使用公开 agent mock 进程接口，库消费者使用
`StartMockAgent`；两者共用同一 execution、回放和 receipt 合同。official verify
仍通过公开 agent mock 进程入口工作，不直接调用协议回放函数替代它。

## 严格回放

每条连接只消费自己的[原始协议帧](record.md#原始协议帧)。

回放按保存顺序发送服务端帧，以客户端请求作为对应输出的屏障。工具比较完整客户端
消息，只按协议 Adapter 的明确规则重绑定关联 ID。以下情况必须失败：

- 请求内容、顺序、连接或协议版本不匹配。
- 等待超时、客户端提前 EOF 或存在未消费的服务端帧。
- 来源、plan、manifest、raw 或绑定历史哈希无效。
- 原生进程异常退出或工具自有资源未清理。

完整消费事件只在这批服务端帧和已到达请求完成 pending request 检查、必要握手
barrier 之后，以及额外客户端字节/EOF 检查之前触发。它允许 SDK 半关闭输入，但不
表示 EOF、cleanup 或 execution 成功；提前 EOF、额外字节、超时、取消和清理失败分别
记录，不能互相覆盖。SDK 因主动半关闭产生的本地写错误不是 replay transport failure。

mock 不支持的分支或协议明确失败，不搜索其他 material、不猜测 agent type、不启动
真实 Agent。consumer material 使用同一回放引擎，不会因为来源是消费者而增加通配、
字段忽略或 UUID 自动生成规则。

## 请求与响应匹配

完整 JSON 对象按键和值比较，键的排列顺序和空白不影响匹配。数组按位置比较，数字保留字面量区别。未知业务字段也参加比较。只有表中指定的关联字段可以随本次请求变化。

| 提供方 | 匹配客户端请求及交付响应的规则 |
| --- | --- |
| [Codex](../codex/native-protocol.md) | 对客户端 JSON-RPC 请求绑定录制与本次的 `id`，返回响应时写入本次 ID。服务端反向请求沿用录制 ID，客户端须用该 ID 回答。匹配同一请求和 thread 的 `serverRequest/resolved` 通知也可结算待答请求。 |
| [Claude](../claude/native-protocol.md) | 绑定客户端 `control_request.request_id`，在 `control_response` 的嵌套 `response.request_id` 中返回本次 ID。服务端控制请求保留原 ID，须由匹配的回答或取消结算。普通消息 UUID 和内容参与完整比较。 |
| [Pi](../pi/native-protocol.md) | 有 ID 的命令按字符串 ID 绑定，并核对响应的命令名。未完成的 bash 命令的进度事件沿用该绑定。响应完成后可复用命令 ID。无 ID 的命令按命令类型核销响应。扩展 UI 回答沿用独立的对话 ID，有正超时的对话允许由 Pi 本地到期。 |

例如，Codex 录制中的客户端请求 ID 为 7，本次 SDK 使用 42。同一方法和参数匹配后，mock 在相应响应中返回 42。若改动参数中的 thread ID，或在预期请求中增加录制里没有的字段，mock 会在该帧报告不匹配。

## 进程内流

`Reader`、`Writer` 和 `Stderr` 都必须非 nil。`Reader` 和 `Writer` 必须是不同对象。
参数不符合这些条件时，`StartMockAgent` 在领取连接前返回错误，端点仍归调用方。

领取连接后，mock 接管并关闭 `Reader`（SDK 发往 mock）和 `Writer`（mock 发往 SDK）。
调用方只将另一侧的端点交给 SDK。两条流的 `Close` 必须解除对应方向的阻塞 I/O，
并支持并发和重复关闭。`Stderr` 由调用方保有，可以传 `io.Discard`。诊断写入须及时
返回，以免阻塞清理。

## Codex 流注入

只有仓内测试和仿真宿主通过 `internal/testsupport/codexstream` 构造 `NewClient` 或 `NewCore`。生产 SDK 不依赖测试支持包或 Replay。注入只替换连接的取得方式，不选择可执行文件、不拨号、不修改宿主环境，也不产生 `LocalProcess`。`NewCore` 用 stdio 声明携带仿真参数，初始化成功后才能把原生 Client 交给半关闭协调器。

`Reader` 接收对端输出，`Writer` 发送 SDK 输入，两端必填且独立。`Stderr` 只接收诊断。SDK 校验启动声明和限制，通过原生分帧、`initialize` 请求、`initialized` 通知、请求关联和事件解码完成交互。启动前失败由宿主收回尚未移交的端点。已接管的端点由 Client 关闭。提供 `Wait` 时以对端结算结果判定失败，只有输出 EOF 本身具有终态权威时才可省略它。

验收使用严格对端核对初始化顺序、真实双向帧、Session 业务结果和完整消费后的半关闭。覆盖无效参数、缺少端点、异常 EOF、对端等待失败及最后一批输出排空。合成对端只证明协议路径，固定录制的准入仍按[共同验收](../../acceptance/validation-cases.md)执行。

## 启动 handle

用 Go `Prepare` 创建 `embedded` fixture。重用已有的 `embedded` fixture 时，调用
`Open`。对 CLI `prepare` 创建的 `executable` fixture，即使 `Open` 成功，
`StartMockAgent` 也会在领取连接前拒绝。要复用 CLI fixture 的 current recording，
先用 CLI `export` 导出材料，再把导出目录传给 `PrepareOptions.Recording`，用 Go
`Prepare` 创建新 fixture。[导出合同](material.md#export)

1. 调用 `StartMockAgent`。新 execution 留空 `ExecutionID`。同一 execution 的其他声明连接
   用首次启动返回的 `ExecutionID` 显式加入，并沿用同一 fixture、current material、超时和
   对应连接的原生参数。已有打开的 execution 时，留空会返回 busy。
2. 启动 SDK 前读取 `run.Start`。用其中的实际 execution overlay 初始化 SDK。把 `Env` 作为
   完整替换环境，保持宿主进程的 cwd 和全局环境。Codex [流注入](#codex-流注入)的 `Dir` 取
   `ProtocolCwd`，Claude `OpenStreams` 的 `WorkDir` 取 `Workspace`。把 `NativeArgs`
   映射为 SDK 的类型化选项，启动前拒绝未知、重复或不支持的参数。
3. 启动 SDK 并持续读取 mock 输出。在独立 goroutine 中同时等待 `FullConsumption()` 和
   `Done()`。收到完整消费信号后调用 SDK 的 `CloseInput()`，只关闭发往 mock 的写端，
   然后继续读取到 EOF。
   事件在服务端帧、待回复请求和握手检查完成后发出，先于额外客户端字节和 EOF 的检查。
   若提早失败，`FullConsumption()` 保持打开，`Done()` 在本连接收尾后关闭。SDK 的半关闭
   须能及时返回，半关闭后的本地写错误使用 `ErrInputClosed`。
4. 用 `Wait(ctx)` 判定本连接的终态。输出 EOF 或完整消费都只提供部分证据。终态前取消
   启动 context 或 `Wait` 的 context，或显式调用 `Abort()`，会请求停止并关闭 mock 端点。
   `Wait` 在 receipt 和收尾完成后才返回，可重复或并发调用。后到的取消保留已持久化的终态。
5. 关闭 SDK，在所有声明连接结算后用 `Fixture.ExecutionReport(executionID)` 读取多连接
   execution 的最终汇总。只有全部连接均严格匹配、完整消费、收到客户端 EOF 并完成清理时，
   execution 才通过。最后按 fixture 的所有权规则清理目录。
   [SDK 宿主的协调区间](fixture.md#sdk-宿主的运行时入口) · [fixture 所有权](fixture.md#fixture-目录所有权)

`StartMockAgent` 在领取前失败时返回 nil handle。若同时返回 handle 和错误，使用 `Wait`
读取已领取连接的失败证据。SDK 启动失败时调用 `Abort()`，再调用 `Wait` 收尾。

## ExecutionReport

`Wait` 的报告反映本连接结算时的 execution。此时其他连接可能仍在运行或尚未启动。
`Fixture.ExecutionReport` 从持久证据重新校验并汇总全部声明连接。`Complete` 表示整个
execution 已结算，通过还要求 `Status` 为 `ExecutionStatusPassed`。终态证据缺失、身份或
哈希不一致时按失败处理。调用方通过 Go 结果读取结论和证据路径。
[路径相关证据](material.md#路径相关证据)

## 内嵌工具身份与持久化合同

进程内 fixture 保存 embedded 工具身份，包括模块路径、版本或修订及 Go 版本。若宿主的构建信息缺少 Replay 依赖，调用方可提供固定依赖身份。已存在的构建信息与显式身份须一致。进程入口使用 executable 身份，跨入口复用材料时通过 export 和 prepare 传递。[格式兼容](material.md#schema-版本与兼容)

## Antigravity ACP

Antigravity 按记录顺序匹配 JSON-RPC 2.0 请求、通知和反向响应。客户端请求 ID
按连接重绑定。服务端反向请求使用录制 ID，客户端用同一 ID 回答。
`session/cancel` 是有序通知。会话恢复用新连接录制及回放，并核对原生 Session ID。
材料用 `/replay/workspace` 表示协议工作目录，并通过录制帧保留会话身份。
该路径仅用于协议匹配。真实工作区由隔离环境单独管理。
