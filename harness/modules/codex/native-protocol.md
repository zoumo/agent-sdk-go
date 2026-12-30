---
type: Module Design
title: Codex 原生协议
description: 定义 app-server schema 的来源、生成与兼容范围，以及 stdio、Unix 和 WebSocket 连接的初始化、断线与资源归属。
status: stable
sources:
  - id: agent
    resource: /modules/agent/design.md
    title: 统一 Agent 的 Core 与 Session
generated: { by: "codex/gpt-6", at: "2026-12-30T04:36:56Z" }
---

# Codex 原生协议

## 协议来源与生成

输入基线为官方 Codex app-server **0.177.3**，提交 `58a34cdec07973026e933ce8ee6d436df11d22b9`。客户端请求、服务端反向请求与通知分别取自官方注册表。每项方法记录稳定与实验 schema 的覆盖、所需实验开关及 SDK 支持方式。

1. 校验官方预计算实验导出包的 Git blob 和聚合 schema 摘要。选择 SDK 支持的根定义，递归收齐引用并冻结完整输入。稳定导出用于比较方法覆盖范围。
2. 从同一份输入生成原生值类型和合成编解码往返用例。离线重复生成应得到相同结果。变更根定义或类型映射时，同时更新两类产物。
3. 原生客户端单独维护传输、封包、请求关联与 Session 控制。解码保留缺省、显式空值、未知变体、扩展字段和数字字面量。adapter 将有明确语义的原生事实映射到[统一事件](../agent/events.md)。

## 兼容性

Codex CLI 与实际处理请求的 app-server 最低支持版本为 **0.179.0**。本地启动和远端附着均按原生握手协商，保留服务端返回的 `userAgent`。版本标识缺失或无法识别时仍可协商，支持区间只覆盖已确认版本。0.177.3 标识生成输入。真实运行结果以对应执行报告为准，固定录制保留各自的采集版本。注册表也包含导出包省略的方法。判断某项操作能否使用，需要分别确认 SDK 是否提供类型或工作流、连接是否启用所需实验能力，以及目标服务器是否接受请求。

`ThreadTurnsListResponse.Data` 使用 `[]ThreadTurnsListTurn`。分页条目和普通 `Turn` 都以原生 `ID` 关联，均可带 `ClientTurnID`。分页条目以扁平字段保留 turn 内容，另以 `Metadata` 表达可选的记录页和独立游标。0.177.3 仅在实验导出中包含分页 `metadata` 及启动与恢复的 `useSearchMcp`。

启动与恢复参数提供 `UseSearchMCP`。独立和命名空间内的动态函数以 `OutputSchema` 接受任意 JSON。消息审核结果提供 `PromptWellbeingResults`。以上具名字段均区分缺省、显式 null 和有效值。图像生成条目的 `ImageMetadata` 可缺省，存在时必须为对象。`UnknownFields` 只保留当前对象未识别的成员。编码时其中任何键与已知成员重名均报错，即使具名字段缺省。未知联合变体仍由 `Unknown` 保留。

## 原生连接入口

调用方按资源归属选择入口。三个构造函数均接收 `context.Context` 和对应的选项，返回 `(*Client, error)`。每个成功返回的 Client 只代表一次完成初始化的连接。多个原生 Session 可以共享它，也共同承受该连接的断开。

| 入口 | 调用方提供 | SDK 拥有的资源 |
| --- | --- | --- |
| `NewStdio(ctx, StdioOptions)` | 必填的 `Executable`、启动参数 `Args`、工作目录 `Dir` 和[进程环境](../client/design.md#process-environment-declarations) `Env` | 直接启动的 app-server 子进程及其标准流。SDK 不通过 shell 启动，不替调用方查找账号或凭据。 |
| `NewUnix(ctx, UnixOptions)` | 已有监听器的文件系统绝对路径 `Path` | 这次拨号获得的 Unix 连接。监听器、socket 文件和服务进程归对端。 |
| `NewWebSocket(ctx, WebSocketOptions)` | `URL` 和可选的 `BearerToken`、`TLSConfig`、`AllowInsecureWS` | 这次建立的 TCP 连接及其 TLS 和 WebSocket 状态。服务进程归对端。 |

三组选项都包含 `Initialize` 和 `Limits`。限制按连接生效，零值选用 `DefaultLimits`，负值在启动或拨号前拒绝。[统一 Core](../agent/design.md#codex-连接配置)按启动和连接声明选择原生入口。生产包不导出 `NewStreams`、`StreamOptions` 或 `StreamTransport`。[仿真和测试的流注入](../replay/mock.md#codex-流注入)复用原生协议处理。

### Unix 路径与网络认证

`NewUnix` 直接拨号到 `Path` 指定的 Unix socket。空路径、相对路径、含 NUL 的路径和抽象 socket 名称在拨号前拒绝。路径中的空格、`?` 和 `#` 都是文件名字符。SDK 不从环境推导路径，不创建目录或监听器，不删除失效的 socket 文件。目标缺失、拒绝连接或无权访问时返回拨号失败，不回退到 TCP 或新进程。

Unix 连接上的 HTTP Upgrade 请求目标为 `/`，主机为 `localhost`。该主机只用于 HTTP 握手，连接始终指向指定的 Unix 路径。SDK 不发送 `Authorization`，调用方负责选择可信的 socket，访问权限由本地系统和对端控制。

`NewWebSocket` 要求有主机的 `ws` 或 `wss` URL，保留请求路径，拒绝用户信息、查询串和片段。未提供 token 时不发送 Authorization。调用方显式提供有效的 bearer token 时，SDK 仅通过升级请求的 `Authorization: Bearer <token>` 发送。URL 原文和解码后的路径均不得包含该 token。SDK 不自动获取或刷新 token。

明文 `ws` 默认只接受 `localhost` 或回环 IP，并在发送凭据前检查实际连接的对端 IP。显式设置 `AllowInsecureWS` 才能将明文凭据和协议内容发往非回环地址。`wss` 至少使用 TLS 1.2，校验证书链与服务器身份。SDK 克隆调用方提供的 TLS 配置及根证书池，允许私有根证书，拒绝 `InsecureSkipVerify`。

### 升级和消息边界

两种 WebSocket 连接都不使用环境代理，不跟随重定向，即使目标同源也不发第二次升级请求。只有合法的 HTTP 101 响应完成升级。握手拒绝可报告 HTTP 状态码。拨号、TLS 或升级失败可用 `errors.Is(err, ErrRemoteTransport)` 识别，传输诊断不回显凭据、原始 URL、socket 路径或对端响应正文。初始化后收到的原生 RPC 错误保留对端业务数据，调用方应按敏感数据处理。

stdio 以换行分隔 JSON 信封。两种 WebSocket 传输均关闭压缩，每条完整文本消息携带一个 JSON 信封，不追加换行，不做批处理。分片重组后按整条消息检查 `MaxFrameBytes`，只计算有效载荷字节。控制帧由传输层处理，不产生业务事件。二进制消息、带掩码的服务端帧和非规范长度编码导致 `ErrProtocol`。接收超限时连接终止，错误同时匹配 `ErrFrameTooLarge` 和 `ErrProtocol`。

## 初始化实验 API

1. 传输建立后，SDK 发送一次 `initialize`，使用调用方的 `Initialize`。省略 `capabilities.experimentalApi` 时补为 `true`，显式 `false` 和其他握手字段保持原值。该值适用于连接上的全部 thread 和实验 API。[会话级工具](../agent/session-options.md#会话级-dynamictools)仍在打开或恢复时指定。
2. SDK 收到并解码对应的成功响应，保存本次 `ServerInfo()` 的快照，再写出无请求 ID 的 `initialized` 通知。写出完成且没有已知终止原因时才返回 Client。升级成功本身不足以接受业务调用。
3. 构造失败返回空 Client 和错误。已取得的资源按所属传输清理，调用方无需关闭半初始化对象。初始化 RPC 被拒绝时保留 RPC 错误，不能把拒绝解释成连接已就绪。

构造要求非空且未取消的 context。对 Unix 和网络 WebSocket，调用方期限和 `Limits.CallTimeout` 中先到者约束从拨号到写完 `initialized` 的整个过程，升级和初始化不分别重置期限。握手阻塞或响应畸形时仍须响应取消和超时，错误保留 `context.Canceled` 或 `context.DeadlineExceeded`。成功返回后，取消构造 context 不关闭 Client。后续 RPC 使用各自的 context。

## 用户消息与历史注入

同一运行中 app-server、同一根 thread 且未屏蔽 `item/completed` 时，按原生完成项观察普通输入及同线程其他写者的消息。无需本地提交。仅共用目录或开启实验 API 不能证明共享订阅。屏蔽通知属于观测缺口，不能据此补录。结构化提交在支持的路径把 `AttemptID` 传给 `clientUserMessageId`。实时与历史有据时保留来源、Turn、Item、`userMessage` 类型及可选 `clientId`。后者只是关联线索。[用户消息归并](../agent/design.md#用户消息归并)

`InjectHistory` 对当前根 thread 只发一次 `thread/inject_items`。按原顺序将 user 编为 `message` 的 `input_text`，assistant 编为 `message` 的 `output_text`。原 `Inject` 仍只追加一条 user。两条路径均不发 `turn/start` 或 `turn/steer`，与输入及未结写入互斥。[^agent]

- 无权威能力查询时，`InjectReadiness` 对批量通道报告 `unknown`。真实业务调用收到匹配的成功响应，只证实相应通道本次接纳，不能据此置 `MixedRolesVerified`。`-32601` 表示该方法不支持，`-32602`、其他拒绝或断线不能据此改判。共享连接恢复中报告 `not_ready`，更换附着后丢弃旧判据。
- 两种注入按实际编码的 params 计量负载。请求 ID 尚未分配时，信封计入可用 ID 的最大编码长度，标记 `Conservative`。原生 `Session.MaxFrameBytes()` 返回当前连接的出站帧限制，未知时返回 0。写出前用真实请求 ID 再检查最终帧。

[^agent]: [注入就绪与批量历史](../agent/design.md#注入就绪与批量历史)。

## 后台 Terminal

`thread/backgroundTerminals/list` 和 `thread/backgroundTerminals/terminate` 需要启用实验 API。原生 Session 将请求绑定到自己的 `threadId`。列表沿同一附着的 `nextCursor` 拉取完整页链。查询失败、重复游标、空身份、重复进程身份和超限均使整次观察无效。停止请求使用原生 `processId`，响应中的 `terminated` 表示原生停止结果。原生进程身份与 OS PID 分开。SDK 不调用批量清理。

统一适配器在 app-server 标识含可识别的 0.177.3 或更新版本且启用实验 API 时探测。旧版、缺少可识别版本和未启用实验 API 的附着不主动探测。原生方法不存在或实验能力被拒绝时，停止该方法的自动使用。

命令开始或结束、Turn 结束、附着恢复都会触发刷新。每个附着顺序查询，同一时间最多一次分页扫描。已报告的 Terminal 或未结算的本线程命令触发轮询。只有原生列表命中才发布后台 Terminal；明确命令终态或后续完整列表可以移除。晚于查询开始的相关原生事件会使在途结果过期。附着结束使在途观察失效。

Codex 0.177.3 会在工作退出后重新分配 `processId`，而停止请求无法同时校验 `itemId` 或工作代次。即使停止前刷新列表，工作也可能在刷新和请求执行之间结束并被替换。统一快照省略 Codex Terminal 的取消对象，统一 Session 不实现 `BackgroundCanceler`。原生方法保留 `terminated` 的返回值，供直接操作原生协议的调用方使用。子 Thread 需要原生后台声明和独立停止的证据才能发布对应能力。[进程身份分配](https://github.com/openai/codex/blob/58a34cdec07973026e933ce8ee6d436df11d22b9/codex-rs/core/src/unified_exec/process_manager.rs#L442-L466) · [释放身份](https://github.com/openai/codex/blob/58a34cdec07973026e933ce8ee6d436df11d22b9/codex-rs/core/src/unified_exec/mod.rs#L153-L158) · [停止 RPC](https://github.com/openai/codex/blob/58a34cdec07973026e933ce8ee6d436df11d22b9/codex-rs/app-server/src/request_processors/thread_processor.rs#L2757-L2771)

## 统一层重新附着

[统一 Session 自动恢复](../agent/design.md#codex-session-独立恢复)在新 Client 上创建原生 Session。`thread/resume` 使用原 `threadId`、`cwd`、权限及已解析的线程配置。恢复不重新读取宿主的 MCP 文件，不再次注入开发者消息，不发送 `turn/start`。原生 Session 在响应到达前已登记请求与通知，保存的 turns 和实时 `Receive` 分开交付。

请求通过 `excludeTurns` 省略完整 thread 历史，并用 `initialTurnsPage` 请求按降序排列、包含完整 Item 的近期页面。前台以 `thread.status` 为准。页面或 `thread.turns` 中唯一的 `inProgress` Turn 可确认中断目标。没有目标时仍可确认活动状态，不能据此构造中断目标。自动恢复遇到不可用状态或空闲与进行中 Turn 冲突时按原期限重试。原生 `Client`、`Session` 和回答句柄保持单连接归属。

### 恢复历史边界

从 `thread/resume.initialTurnsPage.data` 的最新 Turn 向前找[断点](../agent/events.md#codex-历史补偿和实时合并)。只把 `nextCursor` 原样传给同一 Client、同一 thread 的 `thread/turns/list`，保持 `sortDirection: desc` 和 `itemsView: full`。不翻转游标、不从查询时的新页首重新定位，不设固定页数。找到断点即停止。未找到时，显式 `nextCursor: null` 表示已耗尽。缺字段、空串、循环游标、重复或空 Turn ID、明确不完整的 Item 视图均不能证明断点不存在，按该 Session 的协议错误结算。暂时忙或连接中断按原期限重试，重新取得边界。

没有 `initialTurnsPage` 时只使用响应中按时间正序给出的 `thread.turns`，不扩大读取范围。旧格式可省略 `itemsView`。没有可用历史时只能继续实时观察。该边界覆盖主 thread 返回的 Item，不保证持久化、跨页原子快照、子 thread 历史或被截断的输出。

## 断线与关停

[统一 Core 的共享连接恢复](../agent/design.md#codex-共享连接恢复)在原生 Client 之外执行。每次尝试都使用独立的传输、初始化和请求登记。握手拒绝保留 HTTP 状态码和 `ErrRemoteTransport` 分类，供上层区分认证、权限与暂时不可用。旧 Client 的查询、通知和关闭只作用于自身。

`Done()` 关闭表示原生连接已终止，`Err()` 给出终止原因。主动 `Close()` 先于故障被接纳时，终止原因为 `ErrClosed`。故障已发生时，之后的关闭保留原原因。`Close()` 可重复调用，等待连接清理并返回清理结果。即使清理成功，也要通过 `Err()` 判断此前是否发生过故障。

终止时结算该连接的在途 RPC 和反向请求。尚未开始发送的调用以 `CallError.Dispatch == NotSent` 结束。已开始发送但尚无响应的调用按 `OutcomeUnknown` 处理，断线不能证明服务端未执行或已停止。旧回答句柄只属于原连接。原生 Client 不重新拨号、不重新附着 thread、不重发请求或回答。需要继续时，上层必须构造新 Client、重新初始化，并在重试可能产生副作用的操作前核对原结果。

关闭单个原生 Session 不关闭其他 Session 共享的 Client。关闭 Unix 或网络 Client 只释放本次连接，不向服务发送停机请求，也不访问 `/daemon/shutdown`。关闭 stdio Client 时先关闭子进程输入，在 `ShutdownTimeout` 内等待退出，宽限期结束仍在运行时终止所拥有的子进程。期限内未能确认回收时报告 `ErrShutdownTimeout`。

## 本地 app-server 的退出与释放

原生层只有 `NewStdio` 提供 `LocalProcess`。统一 Core 自行管理 `Launch.Listen` 的进程证据。原生 Client 和使用该 Client 的统一 Codex Core 提供同一进程的证据，即使 Core 从未打开 Session。Core 成功启动后可取得证据，停止后仍可读取结果。

`WaitExit` 返回进程所有者唯一一次 `Wait` 的结果。进程所有者先接纳主动关闭、后记录退出时，`Expected` 为 `true`。零退出码不代表主动关闭。关闭单条 Session 不登记关闭共享进程的意图。打开或清理中的 Session 仍会阻止 `Core.Stop`。输出 EOF 与事件流终止不证明进程已退出。

`WaitRelease` 返回共享连接的清理结果。成功表示 SDK 已回收共享连接的句柄，并已把连接接纳的输出交给各 Session 的事件路径。各 Session 仍通过自己的流完成观察和交付。此结果不替代 `Session.Close` 或 `Core.Stop`。[本地子进程生命周期](../agent/design.md#本地子进程生命周期)定义重复读取及取消语义。

## 原生连接验收

使用公开入口和受控对端分别验证以下场景。对端须观察到 `initialize`、对应响应、`initialized` 和至少一次成功的后续 RPC。离线合成对端的结果与真实 app-server 互通证据分开记录。

| 场景 | 可观察结果 |
| --- | --- |
| stdio 子进程 | 核对启动声明和换行封包。分别观察主动关闭与意外退出，独立读取退出与释放结果。 |
| Unix 监听器 | 在 macOS 和 Linux 上使用真实 Unix listener。含空格和 `#` 的路径能完成升级，无 bearer 头。关闭后对端观察到断开，原文件仍在，同一监听器可接纳下一次独立构造。 |
| 非法地址与认证 | 区分无效路径与缺失 socket。检查 URL、token、明文回环限制、私有根证书、证书校验失败和 TLS 配置隔离。拒绝时不得向其他目标转发凭据。 |
| 构造中止 | 分别注入升级拒绝、重定向、阻塞、畸形升级、初始化失败和取消。检查错误分类、期限与资源释放。成功后取消构造 context，已有连接仍能完成 RPC。 |
| 消息与终止 | 对比边界大小与超限消息，检查非法帧前的合法消息仍可交付。打断排队和已开始写出的调用，核对派发证据、原生终止原因、重复关闭和对端实际收到的请求次数。 |

## 升级验收

登记新提交、材料摘要及许可。比较稳定与实验导出中的增删和变更，核对方法覆盖与生成差异，对缺省、空值和未知分支执行往返检查。用固定录制核对请求、反向回答及通知的顺序。声明服务器行为时，须给出相应 CLI 或远端目标与传输场景。[测试分层](../../principles/testing.md)

## 按原生锚点补读

[ResumeWithCoverage](../agent/design.md#按原生锚点补读) 在同一来源核对 `nativeHome`、根 thread、目录和历史模式。目标主线程须已结算，活动线程不能作为补读源。通过 `thread/resume` 的 `excludeTurns` 与 `initialTurnsPage` 固定上界，沿同一连接、同一 thread 的 `thread/turns/list` 以降序、`itemsView=full` 读到重叠 Turn。无锚点时需要明确的穷尽证据。复核来源后按正序交付。缺页、循环游标、重复 Turn、分页 Item 视图缺失或未显式标为完整、锚点历史模式缺失或改变、未结算或状态冲突的 Turn、以及元数据漂移均不能证明连续。

只有 `TurnID` 的旧锚点按整轮重叠。另存 `ItemID` 时必须在该轮内找到同一项，缺失报告 `anchor_item_lost`，保留 `Anchor`，不返回 `NextAnchor`。其他轮的同名项和同文异号项均无效。明确的 legacy 源缺少分页入口时，核对两次完整 `thread/read` 的来源及有序内容，仍须核实锚点。legacy 可能重编 Item ID，历史与实时的发生键隔离。[^agent]

## 附着历史读取

`ResumeWithReplay` 使用已启动 Core 的同一连接。恢复前读 metadata，验证指定 ID、cwd、持久主 thread、来源和初始化 home 范围。冷恢复允许 notLoaded 转为 idle 及其已知的加载字段变化。仅在此转换期间，允许此前缺省或为 null 的 `daybreakProgramPropagationEnrolled` 变为原生布尔值。恢复响应与之后的 metadata 读取须一致。恢复后确认原生响应和 metadata 对应同一来源。返回的来源对象保留 nativeHome 和恢复后的 thread，供宿主保存恢复材料。

- 分页源提供 `itemsBackwardsCursor` 时，从该游标降序读一条以定位包含的上界，再按原生升序读取。正向读取遇到相同 turn ID 和 item ID 时，先核对完整原生条目，含扩展字段。一致时交付该条目并结束。内容变化时立即失败，消费者只保留此前已交付的前缀。游标无法解析、分页失败或在到达上界前耗尽均失败。显式 null 表示分页源无保留条目。
- 缺少游标，或源未声明分页模式且游标为 null 时，以 full 视图升序分页枚举已结算的 turns 及其 items。每级分页以显式 null 证明结束，重复、空或缺失游标失败。第二次读取核对有序页面及扩展字段。明确的 legacy 源通过两次包含 turns 的完整 thread/read 核实有序内容。
- 读取完成前再核对 thread metadata。接纳记录的范围限于保留的 userMessage、agentMessage、reasoning、commandExecution、mcpToolCall 和 dynamicToolCall。contextCompaction 作为原生控制证据，其余缺少转换的内容导致读取失败。
- 单条记录的原生 JSON 为 ThreadItemEntry，legacy 读取用原生 turn ID 和原生 item 组成同一结构。记录附带分页、原生 home 及时间来源。存在时优先使用 completedAtMs，其次使用 startedAtMs。保留内容与摘要两种 reasoning 表达的原文。工具调用与结果共享 item ID，按保存的状态和输出生成。
