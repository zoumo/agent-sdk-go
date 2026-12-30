---
type: Module Design
title: 统一 Agent 的 Core 与 Session
description: 定义 Core 与 Session 的生命周期、权限预设、输入回执、回答权及与宿主的边界。
status: stable
sources:
  - id: core
    resource: /modules/agent/core.tsp
    title: Core 与 Session 接口和回执
generated: { by: "codex/gpt-6", at: "2026-12-30T04:36:56Z" }
---

# 统一 Agent 的 Core 与 Session

调用方选择 Codex、Claude、Pi 或 Antigravity 适配器，构造并启动一个 Core，再用它新建或恢复主 Session。Session 交付实时事件，接收输入并回答原生请求。每次操作只报告当时能够确认的结果。[Core 与 Session 接口和回执](core.tsp) · [Provider 能力矩阵](provider-matrix.md) · [实时事件](events.md)

## 分层与依赖

Core 持有 Agent 级配置、基础能力和共享资源。Session 持有固定的主会话身份、唯一事件流和当前原生附着。附着持有对应连接代次的原生资源、观察任务和回答权。适配器负责将统一操作映射到相应的原生协议，将原生观察转换为统一事件。宿主负责自己的资源命名、跨 Session 的分发和持久化。

## SDK 构造与 Core

Core 在构造时固定调用方提供的配置和基础能力。后续修改传入的配置或返回的能力集合不影响已经建立的 Core。调用方决定外部 MCP 服务列表、文件读取范围和进程环境。宿主负责追踪的采样与导出。adapter 提供标准提交追踪，也接受可选的兼容 tracer。[单次输入的 trace](session-options.md#单次输入的-trace)

### 本机安装发现

Codex、Claude Code、Antigravity、Pi、OpenCode 各适配器提供独立的 [Discover](core.tsp) 入口，在 macOS 与 Linux 上分别查找 `codex`、`claude`、`agy`、`pi`、`opencode`。发现不构造或启动 Core，不创建 Session，不连接远端查模型或登录。成功返回绝对可执行入口，保留 PATH 中的符号链接名；`PathOnly` 不创建进程，Go 中版本为空字符串。

按 PATH 顺序选择首个可执行入口。忽略不存在和普通不可执行项；遇到匹配的相对入口、断链、不可信入口或不可确认的权限，不继续查找后项。拒绝位于当前项目或工作目录下的入口或链接路径；从根目录或用户 HOME 调用不视整个目录为项目。核对链接、目标、父目录及 shebang 解释器的归属、模式和文件身份。信任当前有效用户及 root；允许 macOS 系统管理员组的 POSIX 写入（如 Homebrew），并允许正常的 sticky 临时目录祖先。macOS 同时核对扩展 ACL：只读授权和限制性条目可用，无法确认或可变更对象的额外授权拒绝。两种模式均检查绝对解释器及简单的 `env` 命令，不解释复杂 `env` 参数。执行前后复查不能消除修改或替换竞争；该检查不是沙箱，不验证程序实际执行的每个命令、动态依赖或调用方以后使用的环境。

默认在两秒预算内、且不超过调用方期限，只直调候选入口一次 `--version`。使用空的私有 HOME 和工作目录、系统 PATH，以及可选的单一可信 PATH Node 入口以兼容 npm shim。不继承调用方配置、凭据环境或标准输入，丢弃 stderr；stdout 超过 4 KiB 即失败。探测结束或取消时终止其进程组并等待直接进程回收。主动脱离进程组的程序不在此保证内。临时目录清理不跟随其中的符号链接或变更权限，不能安全回收则返回脱敏失败；保留上下文错误优先。探测不保存结果；依赖真实 HOME 或其他未保留环境的 shim 可能无法探测。

各适配器只接受能按其 CLI 格式解析的稳定版本；有已登记支持下限的适配器拒绝低于下限的结果，不以最新验证版设上限。Antigravity 的版本探测限 macOS arm64；OpenCode 未登记下限，不据候选版本推断支持区间。发现结果不证明登录、协议兼容或之后启动同一文件。

缺失可匹配 `fs.ErrNotExist`，取消和到期保留上下文错误。其他失败使用 Go `agent.Error` 的稳定分类与原因；不返回部分安装、原始子进程输出、环境值或文件系统错误详情。验收用隔离 PATH 与假程序检查五种输出、仅路径模式、首项和信任规则、版本与输出限制、取消、退出与清理。

### 启动声明

四个适配器的 `Config.Launch` 均可省略。[启动声明](core.tsp) 的 `Executable` 缺省时按适配器使用 `codex`、`claude`、`pi` 或 `agy`。零值与空声明均使用 stdio。`New` 固定启动参数、工作目录和进程环境声明，`Start` 在启动或拨号前返回来源配置错误。Claude、Pi 和 Antigravity 只支持托管 stdio，每个 Session 独占进程。`Args` 在其协议参数前传入，`Dir` 缺省使用 Session 工作目录，`ProcessEnv` 覆盖 `Env`。验收须分别观察默认及显式程序、参数、目录和环境。

Claude、Pi 和 Antigravity 在 `Start` 静态校验环境声明，引用文件的内容由实际操作读取。Claude 用实际启动目录解析相对 `CLAUDE_CONFIG_DIR` 并核对恢复项目。Pi 的启动、恢复、历史查询和回放来源使用同一个有效目录。

### Codex 连接配置

[CodexCoreConfig](core.tsp) 的 `Launch` 和 `Connect` 互斥。`New` 固定来源、初始化声明和限制，复制初始化扩展，克隆 TLS 配置和根证书池。`Initialize`、`Limits`、`Tracer`、`TracerProvider` 和 `MeterProvider` 独立于来源。基础工具能力与[原生入口](../codex/native-protocol.md#原生连接入口)实际初始化的 `experimentalApi` 一致。仿真使用[仓内流注入](../replay/mock.md#codex-流注入)。

`Launch` 的进程归 Core。缺省参数为 `app-server`。空 `Listen` 使用 stdio。非空时接受绝对路径 Unix URI 或带显式端口的回环 `ws://IP:PORT`，SDK 生成一次 `--listen`，拒绝调用方传入 `--listen`、`--stdio` 和 WS 认证参数。首次连接在调用期限内等待就绪，握手前核实监听者属于自有进程组。启动失败、取消、终止及停止时回收自有资源。连接恢复仅限进程存活期间，退出后终止 Core，不重启或接管替代服务。`LocalProcess` 保留进程退出和资源释放结果。

`Launch.Listen` 在启动前执行原生远端帧限制校验。仅首次连接可轮询等待就绪，重连失败交由共享连接退避。Unix 监听先使用私有路径，初始化成功后在声明地址发布 socket 或符号链接，不覆盖已有条目。验收包括绑定后立即退出、发布时地址被占用、停止前路径被替换，以及停止后同址再次启动。

`Connect` 只接受 `URL` 和 `TLSConfig`。`Endpoint` 保留空地址的外连意图。Unix 必须使用绝对路径，明文 WS 限回环，WSS 默认验证系统信任链，可指定私有根证书。拒绝空地址、用户信息、查询、片段、非 WSS 的 TLS 配置和跳过验证。握手不发送 Authorization，不提供自定义 Header 或凭据刷新。停止 Core 时仅关闭连接。

验收覆盖双填、非法地址、冲突参数在副作用前返回 `invalid_argument`，以及快照隔离、延迟就绪、地址占用、握手拒绝、初始化失败、取消、断线重连和进程退出。用 Unix、回环 WS 和 WSS 对端验证初始化、Session 打开与关闭、私有 CA 和外部服务可复用性。

### Core 接口

| 操作 | 接纳条件与完成依据 |
| --- | --- |
| `Start` | 第一次成功启动时取得 Core 级资源，返回基础能力快照。重复启动复用同一资源。首次获取失败后可以重试。 |
| `Open` | Core 已启动。先校验参数和适配器支持范围，再创建原生主会话。确认非空原生主身份和请求的权限配置后才返回。 |
| `Resume` | 在已启动的 Core 上按指定原生身份恢复，重新应用本次选项。恢复身份、工作目录或权限证据不符时，释放本次取得的资源并报告失败。 |
| `Stop` | 有正在打开、恢复、使用或清理的 Session 时立即拒绝。获准停止后只释放一次 Core 资源，后续停止返回相同结果。即使释放失败，该 Core 的生命周期也已结束。 |
| `Wait` | 等待 Core 终止。正常停止返回成功，异常终止返回稳定原因。可在启动前开始等待。 |

`Start` 与 `Stop` 对共享资源的获取和释放串行生效。打开或恢复失败时，须先清理已取得的原生资源，再解除该操作对 Core 停止的约束。成功时，先登记 Session，再允许观察任务归还占用。即使子进程在初始化后立即退出，也能结清这次登记。关闭一个 Session 不停止其他 Session。

### 模型发现

已启动的 Core 可以实现可选的 [`ModelLister`](core.tsp)。Go 调用方通过接口断言调用 `ListModels(ctx, ListModelsOptions) (ModelCatalog, error)`；不扩充 `Core`、`Session` 或 `Capabilities`。唯一选项是 `Refresh`，没有 cwd、会话 ID 或配置覆盖。发现使用本 Core 的原生运行环境，不创建业务 Session、不向模型发送 prompt，也不以静态列表或 Provider 目录替代原生结果。

成功时返回 `models` 数组；原生明确返回空列表时，成功结果为 `[]`，不是缺失或 `null`。ID 保留原生选择语义；名称、描述、默认项和推理强度只依据原生证据，不根据列表顺序或名称推断。失败不返回部分目录。

| 适配器 | 原生来源及边界 |
| --- | --- |
| Codex | 借用当前 app-server 连接，沿 `model/list` 的游标读完所有页，过滤隐藏项；重复 ID 保留首项。游标无效、重复或达到分页上限仍未结束时整次失败。 |
| Claude | 使用短命的 stream-json 进程发送 `list_models` 控制请求，不持久化会话、启用 hook 或加载外部 MCP 配置；额外启动参数不用于探测。过滤禁用项，保留原生选择器的 `default` 项及明确支持的强度。 |
| Pi | 在隔离的 `--no-session` 临时 RPC 进程读取 `get_available_models`；按 [Pi 选模规则](../pi/native-protocol.md#模型发现与初始选择)返回可直接用于初始配置的 ID，只采用原生声明可推理模型的非空、非 null 强度映射，不设默认模型。 |
| Antigravity | 在隔离工作目录及暂存配置中启动 ACP，初始化后只发 `session/new`；不附着业务会话、不发送 prompt。使用 `availableModels` 和 `currentModelId`；只有模型选择与当前模型一致时才为该模型投影 `thought_level`。结束后回收进程和暂存目录，不写配置来源。 |
| OpenCode | 借用已连接或托管的 OpenCode Server，读取有效 location 的 `/api/model`，仅保留启用的聊天模型（兼容未返回类型），以 `providerID/modelID` 作为 ID。非空目录查询 `/api/model/default`；默认项明确为空或该路由明确不支持时不标默认。变体与默认变体取自原生数据。 |

每个 Core 只保存最近一次成功快照，包括成功空列表。不设 TTL，不跨 Core 共享，不持久化。普通查询命中时返回独立深副本，即使刷新正在进行；`Refresh=true` 绕过快照。需要探测的并发调用共享同一次原生探测，只有成功才原子替换快照。失败不覆盖旧快照，发起刷新的调用仍收到错误。

命中也须通过 Core 生命周期接纳；未启动、停止中、已停止或当前连接不可用时遵循该 Core 的既有错误语义。调用方取消或到期返回自身上下文错误，不取消其他等待者。最后一名等待者离开才取消探测；下一次需要原生探测的调用须等前一次完成清理，不能接收被放弃的结果。探测占用 Core 资源直到清理完成，期间 `Stop` 按在途操作规则拒绝；接纳停止后清除快照。

原生明确不支持所需操作时返回 `unsupported` / `list_models_unsupported`；探测失败或原生结果缺失、损坏时返回 `unavailable` / `list_models_unavailable`，保留原生错误链。OpenCode 两个模型端点的原生 `LocationNotFoundError` 不是路由不支持，冷查和刷新均返回 `unavailable`；刷新失败仍保留旧快照。

#### 模型发现验收

1. 对五个适配器使用受控原生对端，核对请求、选择 ID 和原生元数据；确认未发送 prompt，未创建或附着业务 Session。核对分页、明确空结果、缺失或损坏结果、原生明确不支持与 OpenCode 两个端点的 location 404。
2. 分别在未启动、已启动、成功停止后调用；验证成功空结果可缓存、返回值和强度数组与快照隔离、并发探测只启动一次、刷新错误不污染最近成功结果。
3. 让一个等待者取消而其他调用仍成功，再让最后一个等待者退出；验证探测取消、资源完整回收、其间禁止重叠探测或停止 Core。核对临时进程和目录清理、外部连接不被临时查询关闭。

### 打开失败的证据

`Open`、`Resume`、`ResumeWithReplay` 或 `ResumeWithCoverage` 失败且未返回 Session 时，调用方从 [OpenFailure](core.tsp) 分别判断本次资源归属和恢复材料。字段缺失或为假均表示未证实。保留原有错误分类、原因和可追溯的错误链。`released` 只确认本次尝试未取得资源或已完成清理，不证明原生操作结果、已交付所有输出或重试安全。返回 Session 后仍按该对象的关闭、输出和进程合同验收。

* Claude 和 Codex 在原生附着前拒绝请求时，确认本次没有附着责任。Claude 已启动子进程时须确认进程退出、清理成功并处置未交付的队列。初始化超时可以同时返回 `outcome_unknown` 和 `released = true`。清理超时或退出证据不足时不得确认。
* Codex 共享连接上，`thread/resume` 拒绝须同时确认解绑和本地所有权释放。拒绝、响应解码失败、断线或未知解绑状态本身均不足为证。取得附着后因权限、历史核验或指令注入失败，须核对实际清理结果。验收时分别检查已解绑后可同 ID 再次恢复、解绑未确认时仍保留原有保护。
* `recoveryMaterialMissing` 仅在恢复预检证实目标材料缺失时成立。Claude 查询不完整、材料损坏、身份冲突和原生拒绝均不能用作缺失证据。未提供证据的适配器保留未知。

### Connection 归属与代次

内部 Connection 记录一次实际连接的代次、结束信号和终止原因。Core 在自己的范围内为每条新连接分配递增代次。代次只用于区分连接实例，不能作为持久 Session ID、进程标识或回答凭据。重复 `Start` 复用已启动的 Core。多个 Session 使用同一条连接时共用该代次，关闭其中一个 Session 只解除它自己的附着。

| 适配器 | 连接归属 | 本地进程意外退出时的影响 |
| --- | --- | --- |
| Codex | Core 持有 app-server 连接，各 Session 分别持有 thread 附着和事件流。 | 共享进程退出使 Core 终止，关联 Session 各自完成最后一批输出的交接和结算。 |
| Claude | 每个 Session 独占一条 stream-json 连接。 | 只有该 Session 终止。另一条连接即使报告相同的原生 ID，也独立结算。 |
| Pi | 每个 Session 独占一条 RPC 连接。 | 该 Session 结束观察并归还 ID 占用，其他 Session 可以继续提交输入。 |
| Antigravity | 每个 Session 独占一条 ACP 连接。 | 该 Session 按[进程证据](../antigravity/native-protocol.md#session-进程证据)归还占用。仅 stdout EOF 不能证明子进程已退出。 |

共享连接的结束通知只对当前代次生效。若收到通知时 Core 已接纳停止，或通知属于已替换的连接，观察任务不得覆盖当前状态。独占连接的终止结果保存在所属 Session 上。即使全部独占连接都已结束，已启动的 Core 仍能打开新 Session。

### Codex 共享连接恢复

首次 `Start` 只尝试一次。失败立即返回，下一次 `Start` 可以重新获取资源。首次成功后，Unix 和 WebSocket 自动恢复，stdio 仍按本地进程退出结算。恢复期间重复 `Start` 只返回已确定的能力快照，不能据此判断连接就绪。调用方无需选择策略、手动重连或消费新的状态事件。

| 时点 | Core 的行为 |
| --- | --- |
| 当前连接断开 | 冻结旧代次，按[原生断线合同](../codex/native-protocol.md#断线与关停)结算 RPC 与回答。无论有多少 Session、等待者或并发查询，每个 Core 仅启动一个恢复任务。即使没有 Session 也恢复。 |
| 建连和初始化 | 从断线起共用 **120 秒**，立即尝试一次，连续失败后分别等待 1、2、4、8 秒，此后每次等待 8 秒。每次按原配置构造新 Client，拨号、握手、初始化、退避均计入同一期限。初始化中再次断开或候选连接交接前已失效均不延长期限。 |
| 恢复中 | `NativeClient`、有效的 `Open`、`Resume`、`ResumeWithReplay` 和 `ResumeWithCoverage` 立即返回 `unavailable`，原因 `core_recovering`，本次请求未发送。不可用附着上的业务写同样立即拒绝。SDK 不排队、不跨连接重发、不自动触发或续跑工作。`Wait` 继续等待。 |
| 就绪 | 期限内完成 `initialize` 和 `initialized` 且连接仍有效时，原子发布新代次，结束本轮计时。立即允许只读查询、新建和显式恢复其他 Session。仍登记的 thread ID 继续互斥，旧 Session 的独立附着进度和成败不阻塞 Core。新代次就绪后再断开才开始下一轮 120 秒。 |
| 无法恢复 | 握手明确拒绝认证或权限（HTTP 401、403），初始化明确拒绝方法或参数（RPC -32601、-32602），或本地声明无效时直接终止。其他临时失败继续退避。到期取消未完成的连接，`Core.Wait` 固定返回 `unavailable` / `core_terminated`，到期原因可匹配 `context.DeadlineExceeded`。关联 Session 结束并允许排空已接纳事件。 |
| 主动停止 | 仍有打开操作或登记的 Session 时拒绝 `Stop`，不影响恢复。接纳停止后取消拨号、初始化或退避，释放迟到的候选连接，等待清理，保留首次终态。旧通知、旧操作完成和迟到的初始化均不得复活 Core。 |

每次只读原生查询前重新调用 `NativeClient`。旧指针只代表原代次，不跟随切换。断线前可能已发送但没有确认的业务操作保留 `outcome_unknown`，不得推断为未执行。旧代次的打开操作若在交接前失去连接，释放该附着并返回失败，不能登记到新代次。Session 的恢复时限从 Core 就绪后首次实际开始附着时单独计算，不继承 Core 剩余时间。

#### 共享连接恢复验收

1. 在真实 Unix listener 和回环 WebSocket 上分别重启同一端点。中断已收到的 `thread/start`，核对结果未知、无重复派发、旧查询句柄失效。让初始化临时失败再成功，验证新 Session 可打开，重复 ID 被拒绝，永久拒绝后等待结果稳定。
2. 用可控时钟核对首次启动失败、连续断开、各次尝试时刻、120 秒截止、等待取消及在拨号或退避中停止。截止或停止后交回成功的候选连接也应被关闭。
3. 保持旧附着占用，接近期限才恢复。确认新代次立即可查询、旧通知无效、再次断开有独立期限。核对在途打开和登记占用分别阻止停止，解除占用后可正常停止。

### Codex Session 独立恢复

Unix 和 WebSocket 断开时，每个已登记的 Session 保留原对象、ID、[唯一事件流](events.md#session-附着关闭与原因稳定性)和该身份在 Core 中的占用。旧观察按原顺序交付已接纳的内容。`Wait` 继续等待。仅在[共享连接](#codex-共享连接恢复)就绪后才允许尝试替换附着。stdio 仍按进程终止处理。

| 阶段 | SDK 行为 |
| --- | --- |
| 暂停操作 | 有效的输入、回答、中断、注入、改名、配置和归档操作立即失败，返回 `unavailable` / `session_recovering`。带接受证据的回执给出 `sent=false`。不缓存、不重发。断开前已派发的操作独立结算，可能已发送且未确认的仍报告 `outcome_unknown`。 |
| 选择 Session | 每个 Core 限制同时执行的恢复数。优先调度有工作、待答或状态未知的 Session，空闲 Session 在后台恢复。暂时无法附着时释放执行名额，单独退避，其他 Session 可继续。等待连接和退避均不占执行名额。 |
| 计时 | 从首次取得执行名额并开始附着起独享 **30 秒**。首次排队不计时。后续退避、排队、历史核对和补偿、再次等待连接均计入原期限。仅已成功恢复的 Session 再次断开时重新计时。 |
| 核对 | 在新 Client 上按原 thread ID 调用 [thread/resume](../codex/native-protocol.md#统一层重新附着)。核对原生 home、thread 和所属会话、创建信息、工作目录、审批策略、审核方、沙箱与权限配置。核对根线程状态并处理暂存请求后再恢复业务操作。活动状态无需 Turn ID。当前工作需有原生证据，禁止依据旧输入重启、续跑工作或发送 `turnTrigger: reconnect`。 |
| 再次失败 | 服务端正在关闭 thread、忙或暂时无法确认工作时只重试该 Session。再次断线交由 Core 恢复连接。归档、身份或权限冲突及期限耗尽只终止该 Session。到期原因可匹配 `context.DeadlineExceeded`。全部旧 Session 失败也不终止已就绪的 Core。 |
| 关闭 | `Close` 只取消本 Session 的排队、尝试或等待，释放迟到的候选附着。成功关闭后 `Wait` 正常结束。任何旧操作完成、旧回答或旧工具结果均不得更新新附着。 |

断线即撤销旧回答权，`PendingInteractions` 在恢复期间为空。旧请求按已取得的回答证据结算，未回答的请求过期。原生端可以不再发送审批。只有新附着收到的实时请求才能建立新 `InteractionRef`，即使原生请求 ID 相同也不沿用旧引用。SDK 不自动提交旧答案。动态工具按 Session、Turn 和原生调用 ID 保留派发证据，重发请求不能再次执行已经派发的 handler。无法确认结果时不得假定先前的副作用未发生。

历史补偿完成时记录原生队列中已暂存的请求与通知数量。[交接](events.md#codex-历史补偿和实时合并)须处理完这批内容并核实连接仍有效，期间继续计时和拒绝业务写。新附着可以执行实时工具请求并回执。已交付的新审批引用在交接后仍待答时可直接使用。交接后沿同一队列继续消费后到的请求与通知。宿主读取速度不参与恢复计时。

#### 独立恢复验收

1. 在 Unix 和回环 WebSocket 上分别中断带在途操作、审批和工具调用的连接。核对原 Session 和流、读取取消、恢复期间拒写、重复取流失败、旧引用失效、审批重发后的新引用、当前工作可中断和工具只执行一次。再次断开时主动关闭，确认恢复停止。
2. 用可控时间让 Core 接近 120 秒才就绪。A 先尝试，临时关闭后退避，B 排队后取得完整期限，C 身份错误，D 空闲。核对 A 在自身第 30 秒超时，B 仍能成功，C 单独终止，D 继续恢复。核对再次断开不延长未完成的期限。
3. 分别注入归档、目录变化、权限变化和所属会话变化。检查迟到响应无法复活旧附着，原事件流排空后与 `Wait` 返回同一原因，Core 仍可新建 Session。

#### 历史补偿验收

1. 用受控协议对端交错两个工具的开始与完成、消息增量和多页降序历史。在恢复响应之前和分页期间发出实时通知。核对同一 Item 的调用、结果各自补齐，完整消息不被预览遮蔽，历史按正序先交付，实时重叠不重复派发工具。
   同一条目先交付原文，再补偿更正内容并重收相同通知。核对只交付一次更正，恢复原文时再次交付。让不同 Turn 和子 thread 复用同一原生 Item ID，核对记录互不覆盖。
2. 分别保留当前断点、只保留前一个、移除两个。核对排除前一个 Turn、没有锚点时只续实时、缺失或循环游标与明确耗尽的区别、临时失败重试和分页超时。重新断开不得延长未完成恢复的期限。
3. 暂停历史响应，分别积压超过 1,024 条和超过 16 MiB 的实时内容。同时让另一 Session 完成操作并读取事件。核对条数、顺序、跨 Session 隔离、中途关闭、再断线后的旧代次释放和已接纳前缀排空。记录采样口径、内存峰值和排空结果。对显式回放单独复验跨过这两个旧阈值后的历史、标记和实时交付顺序。

### 等待与终态

Go 调用方通过 `Core.Wait(ctx) error` 和 `Session.Wait(ctx) error` 分别观察两个对象。统一 Session 移除 `Done` 和 `Err`，原生客户端保留自己的生命周期接口。等待不发起关闭、不占用事件流，也不改变正在执行的工作。

1. 多个调用方可以同时等待同一对象。正常终止返回 `nil`，异常终止保留首次确定的原因。终态一经发布，后续调用直接取得该结果，即使传入的 context 已取消。
2. 对象仍存活时，取消或超时只让该次等待返回 `ctx.Err()`。其他等待继续，调用方可换用新的 context 再次等待。可恢复的连接中断尚未形成对象终态时，等待继续。
3. 首次 `Start` 失败允许重试，拒绝 `Stop` 也不会结束等待。启动前获准停止直接正常终止。运行中获准停止后，Core 以共享资源的释放结果完成等待，释放失败也不能重新启动。
4. 本地 Codex 共享连接意外终止时，Core 报告 `unavailable`，原因为 `core_terminated`，随后拒绝启动、打开和恢复。`Stop` 仍检查在途操作和 Session 占用。后续清理结果单独返回，不能覆盖已确定的终止原因。
5. `Core.Wait` 返回时，各 Session 可能仍在交接输出。`Session.Wait` 在[事件流结算](events.md#session-附着关闭与原因稳定性)并归还 Core 占用后返回。需要确认本地进程退出或资源释放时，分别读取[进程证据](#本地子进程生命周期)。

### 主会话身份

| 适配器 | 新建、恢复与工作归属 |
| --- | --- |
| Codex | 从 thread 启动或恢复响应确认身份。同一 Core 上已登记的 thread 不能再显式恢复。普通 `Resume` 排除保存的 turns，[自动恢复](#codex-session-独立恢复)单独核对工作。 |
| Claude | 通过原生 claim 绑定工作目录并取得原生 ID，无须先发用户输入。恢复前检查保存材料，随后以关联的只读状态响应核对原 ID 与 cwd，返回前复核 transcript 文件身份。匹配的实时 init 可刷新能力；身份、目录或回放标志发生冲突时终止附着。[Claude 适配器](../claude/design.md) |
| Pi | 在指定目录新建，或按保存的准确 ID 启动新的原生进程。同一 Core 只能为一个原生 ID 保留一个当前附着。 |
| Antigravity | 每次使用新的 ACP 连接，通过 `session/new` 或 `session/resume` 附着。恢复按[原生协议](../antigravity/native-protocol.md#原生操作与统一能力边界)核对返回的身份。 |

普通恢复后的实时流从本次附着的新观察开始；原运行的工作、未答请求和回答权不随历史记录恢复。

### 打开与恢复配置

`Open` 和 `Resume` 均要求显式的绝对工作目录。每次调用独立应用本次配置。适配器在产生原生副作用前拒绝已知无法支持的选项；Session 返回本次附着的实际能力快照与生效工具。配置类型见[Core 合同](core.tsp)，各项的校验、合成及生效边界见[Session 配置与提交追踪](session-options.md)，各 Provider 的取值见[Provider 能力矩阵](provider-matrix.md)。

- **环境。** Core 环境作用于共享进程或 Session 子进程的基底。`ProcessEnv` 只对该 Session 独占的进程及其子进程生效，Claude、Pi 和 Antigravity 支持，使用共享 app-server 的 Codex 拒绝非空值。`ShellEnv` 只对模型启动的 shell 生效；Codex 支持，Pi 在 macOS/Linux 的本地 bash 工具启用时支持，Claude 和 Antigravity 拒绝非空值。单次 prompt 可以携带追踪上下文，不能借此扩大进程环境作用域。
- **追加指令。** `AdditionalSystemPrompt` 提供原样追加到原生指令后的内联文本。文本须为合法 UTF-8 且不含 NUL。空串省略，恢复时需要调用方再次提供。Codex 使用 developer instructions，Claude 使用 append-system-prompt，Pi 在启动其 Session 进程时传入追加文本。Antigravity 随原生会话请求提交。调用方不应依赖它传递秘密。
- **外部 MCP。** 每次打开或恢复时由调用方交付最终列表。服务名在列表内唯一，统一入口通过 stdio 或 Streamable HTTP 声明服务；适配器在本次会话的文件读取范围内解析文件来源。无法表达的字段需在连接或启动前拒绝。成功打开 Session 不证明服务已连接、认证或具备某个工具。
- **工具软开关。** `ToolOptions.Elicitation` 关闭时必须保持关闭；请求开启时以 `EffectiveTools.Elicitation` 为准。Pi 在省略该字段时不挂载合成提问扩展，只有显式启用才挂载。`ToolOptions.RestrictLocal` 默认关闭；请求开启时可以降级为 false，并以 `EffectiveTools.RestrictLocal` 回报。Claude 启用限制时禁用选定的文件与 shell 工具，Codex 关闭 shell、图像查看和生成工具，Pi 禁用本地工具。Codex 仍可能保留 `apply_patch`。生效值描述已应用的原生工具配置，不能代替权限预设、操作系统隔离或工具发现。
- **模型与推理强度。** `model`、`effort` 的非空值按原生字面值请求，空值沿用原生默认或恢复语义。每次打开或恢复均须明确请求需要的覆盖。原生拒绝时保留拒绝原因，不自动降级。

### 权限预设

`PermissionPreset` 决定一次打开或恢复的默认审批路径和沙箱配置。省略时解析为 `fullAccess`。恢复时要继续使用审批预设，调用方须重新传入。适配器在返回 Session 前确认本次配置；上次的审批结果或历史中的 tool call 均不能授权本次运行。

| 预设 | Codex | Claude | Pi | Antigravity |
| --- | --- | --- | --- | --- |
| `manualReview` | `on-request`，reviewer 为 `user`，沙箱为 `workspace-write` | `default` 权限模式，启用 Bash 沙箱 | 返回 `unsupported` | 启动时传入 `--sandbox`，附着后通过 `session/set_mode` 选 `default` |
| `autoReview` | `on-request`，reviewer 为 `auto_review`，沙箱为 `workspace-write` | `auto` 权限模式，启用同一 Bash 沙箱 | 返回 `unsupported` | 启动时传入 `--sandbox`，附着后通过 `session/set_mode` 选 `auto` |
| `fullAccess` | `never` 审批，沙箱为 `danger-full-access` | `bypassPermissions`，关闭 Bash 沙箱 | 使用原生进程权限，隔离范围由宿主确定 | 启动时传入 `--dangerously-skip-permissions` |

Codex 核对原生响应的审批策略、reviewer 和沙箱。Claude 核对原生报告的当前权限模式与有效沙箱配置；两个审批预设均要求沙箱可用、禁止无沙箱命令。Antigravity 从 `session/new` 或 `session/resume` 的 `modes.availableModes` 核对是否提供 `auto`。缺少该模式时，`autoReview` 请求返回 `unsupported` 并回收本次进程。选择自动审批后若原生端仍要求人工回答，仍须按该条实时请求处理。Pi 的本地写入及 shell 工具可以通过适配器专属选项逐次审批，这项能力不代表支持两个统一审批预设。工具的展示分类不能授予权限。[交互与回答权限](#交互与回答权限)

## Session

Session 身份在 `Open` 或 `Resume` 返回前确认，此后在本次附着期间固定。原生主身份用于核对所有实时事件。子 Agent 的关系信息可以随观察交付；其存在不转移控制或回答权限。

### 生命周期与状态

同一 Session 只接纳一次进行中的输入写入。`StartOrSteer` 让原生端决定输入可并入活动工作、启动新工作，还是由原生端调度。遇到并发写入时返回 `not_applied` 与空提交引用，输入仍属调用方。派发结果未知时返回 `outcome_unknown`，保留本次写出、接纳和关联证据。调用方停止等待后，尚未完成的底层写入继续占用写入权。原生调用返回且写入结束后，即使没有新状态通知，独立输入也可直接提交。SDK 不读取历史来决定准入，不排队等候空闲或自动重发。未知回执本身不改变前台状态。关闭和恢复期间仍按生命周期规则拒写。

`Close` 停止新操作并释放当前附着的资源。调用方用 `Wait` 读取稳定的终止原因，仍可排空已接纳的事件。业务工作是否成功与附着如何结束分别判断。[关闭与流终止](events.md#session-附着关闭与原因稳定性)

`Status()` 从当前附着读取独立的内存副本，无需领取事件流或调用原生端。Codex 的输入回执不改变根线程状态。宿主独立保护在途写入和待答请求。未建立可靠前台状态或断线时可以返回 `unknown`，后台未报告则返回 `[]`。后台列表只接受明确的原生观察。

仅具备原生定向停止能力的 Session 实现可选接口 `BackgroundCanceler`。调用方先断言该接口，再原样传入目标工作携带的 `cancel` 对象。Claude 通过 `stop_task` 提交停止请求。

`CancelBackground` 通过当前附着校验取消对象、工作实例和已注册的控制能力。传回旧事件中的对象不会创建权限。操作成功提交后，工作仍由后续明确终态或权威列表移除。

Session 前台状态与已知后台工作的实时快照设计见 [ADR 0010](../../adr/0010-session-status-snapshot.md)。后台发现与独立取消的设计分别见 [ADR 0011](../../adr/0011-native-background-discovery.md)和 [ADR 0012](../../adr/0012-background-cancel-capability.md)。

### 中断回执

`Interrupt` 只向当前 Session 已识别的工作发送控制。成功和失败都返回[回执](core.tsp)，保留控制请求自身的 `Acceptance`。未确认的结果留空，未观察的阶段省略（Go 为 nil）。四种协议均未证明控制已被持久记录，`NativeRecorded` 留空。`control_acknowledged` 不保证工作停止或工具副作用撤销，工作结局由后续原生观察确认。[ADR 0009](../../adr/0009-interrupt-acceptance.md)

| 验收场景 | 结果与证据 |
| --- | --- |
| 无活跃工作 | `no_active_work`，`Sent=false` |
| 恢复中、已关闭、派发前取消或拒绝的新控制 | 返回错误，`Sent=false`，原生接纳未知 |
| 已尝试写入，未确认完整写出 | `outcome_unknown`，`Sent` 和原生接纳均未知 |
| 完整写出后断线或等待取消，没有响应 | `outcome_unknown`，`Sent=true`，原生接纳未知，不自动重发 |
| Codex `turn/interrupt`、Claude `interrupt`、Pi `abort` 收到明确响应 | `Sent=true`。确认时 `control_acknowledged` 且 `NativeAccepted=true`，明确拒绝时返回错误且 `NativeAccepted=false` |
| Antigravity `session/cancel` 通知完整写出 | `control_acknowledged`，`Sent=true`，原生接纳未知 |

默认每次中断独立派发。Codex 和 Claude 支持 `oncePerTarget=true`。Session 在选定当前工作时同时登记本次控制。同一目标上的并发调用共享在途结果，后续启用该选项的调用复用原回执及错误，包括明确拒绝和结果未知。仅 `Sent=false` 允许下一次调用重试。单独取消等待不会中断共享请求，等待者在结算前返回 `outcome_unknown`，发送证据未知。默认调用独立于这组请求。Pi 和 Antigravity 收到该选项为 true 时返回 `unsupported` 和 `Sent=false`。

恢复或关闭会阻止新派发。若最后的工作未观察到失活，启用复用时仍可读取该控制的原有证据，包括写失败导致连接关闭的情况。

验收时应覆盖输入回执前的审批、同轮追加和恢复到同一 Codex Turn，均保留同一目标的控制证据。工作失活、终止或被替换后，旧控制的迟到响应只结算原调用，后续工作即使重用标识也独立派发。Claude 在控制获准写入前若发现选定工作已失活，启用该选项的中断返回错误及 `Sent=false`。

Antigravity 即使在本地撤回尚未写出的排队 prompt，仍尽可能发送取消通知。撤回只决定该输入的回执。调用方在取消写入中途结束等待时，异步结算期间拒绝并发中断，后续完成不改写已返回的回执。

### 回执

收到与本次输入匹配且符合原生协议的成功回执，即确认原生接纳（`NativeAccepted=true`）。仅能确认写出时报告 `Sent=true`，原生接纳保持未知。SDK 无需等待后续事件或补查历史来确认接纳，执行进展和终态另据原生观察判断。[ADR 0013](../../adr/0013-session-uncertainty.md)

`Sent`、`NativeAccepted`、`NativeRecorded` 分别报告写出、原生接纳和原生记录三种观察。缺省表示未知，显式 false 表示有否定证据。提交引用仅标识这次输入。适配器在写出前因帧超限等原因明确拒绝输入时，保留错误并返回 `not_applied`、`Sent=false`，原生接纳与记录未知。已尝试写入但未确认写完时 `Sent` 保持未知。

| 输入结果 | 足以给出该结果的观察 |
| --- | --- |
| `applied` | 提交成功，原生接纳以独立证据为准。 |
| `not_applied` | 确认未应用，提交引用为空。本地拒绝仅报告 `Sent=false`；已经发出而被原生明确拒绝时，报告 `Sent=true` 和 `NativeAccepted=false`。 |

### 输入操作的 provider 实现

- **Codex** 使用原生 `turn/start`。匹配成功响应后报告接纳。匹配的原生拒绝响应返回 `not_applied` 和 `native_rejected`，保留原始 RPC 错误及回执中的写出和拒绝证据。响应缺少原生 Turn ID 或派发结果未知时，报告 `outcome_unknown`。无 Turn ID 的 idle 可更新前台状态，未确定归属的提交仍可由后续原生审批关联。已空闲或已完成的旧 Turn 不能据此重新取得回答权，其他 Turn 的审批也不能取代当前目标。
- **Claude** 使用 `priority="next"` 和 `shouldQuery=true` 提交用户输入。成功写出报告 `applied` 与 `Sent=true`。完整写出后若结果未知，保留帧 UUID 作为 `submission` 及 `Sent=true`，结果和原生接纳仍未知。适配器可保留这次提交作为交互归属与中断的候选，直到原生 idle 清除它。
- **Pi** 按原生命令响应判定。`started` 表示已启动新工作；`queued` 或 `handled` 证明原生已接纳命令，但具体消费工作仍未知，报告 `applied`。未知 disposition 返回 `outcome_unknown`。
- **Antigravity** 使用 `session/prompt`。帧完整写出后报告 `applied` 与 `Sent=true`，原生回复通过事件交付。写出后可在同一 Session 提交后续 prompt，即使前一个 prompt 仍在执行。撤回与取消见[中断回执](#中断回执)。

输入必须是有序且非空的内容块数组。每个块恰好选择 `text`、`image`、`audio`、内嵌 `resource` 或 `resource_link` 中的一种。内嵌资源恰有文本或 Base64 正文之一。适配器在写入前检查整个输入；有任何块不能表达时报告失败。Codex 可表达文本、图片、音频和受支持的链接，Claude 可表达文本、图片、纯文本或 PDF 文档以及受支持的链接。两者拒绝带 annotations 的块。两者对省略 MIME 类型的资源链接均保留其 URI 字面文本。Pi 接纳一个可选的起始文本块及其后的内嵌图片。Antigravity 接纳文本、图片、内嵌资源和无 icons 的资源链接，以文本引用表达链接。Antigravity 仅在 `initialize` 响应的 `promptCapabilities.audio` 为 `true` 时接纳音频。[原生协议](../antigravity/native-protocol.md#原生操作与统一能力边界) · [内容块合同](values.tsp)

### 结构化用户输入与补录

`UserCapabilityReporter` 和 `UserInputSubmitter` 是可选的 Session 接口。原有 `Input`、`StartOrSteer` 和 `Next` 保持原语义。`UserCapabilities(submit | steer)` 分别报告本端回显 `Echo`、同一根会话的其他写者通知 `External`、历史可读性 `History` 和请求关联 `Correlation`。每项有独立的 `Status` 和 `Basis`。这四项与注入就绪分别查询，均不证明作者、写权独占或历史连续。[^core]

适配器按当前连接、实际版本、协商结果、启动参数和操作判定，不用写入探测。`SubmitUserInput` 在派发前复核并冻结本次快照。换连接或出现反例后重新判定，不改写已返回的证据。四种状态下均接收有据的独立原生观察。

| 本次 `Echo.Status` | 用户消息来源 |
| --- | --- |
| `supported` | 按原生观察投影。回显缺失或迟到均不补录。 |
| `unsupported` | 已证实此操作无常规回显，满足下列提交条件时补录一次。 |
| `not_ready` | 就绪条件未满足。等待超时不改变结论。 |
| `unknown` | 依据不足或冲突。仍可按普通准入发送，只用原生观察生成发言。 |

调用方用 `InputID` 标记一次意图，每次实际尝试前生成并保存独立的不透明 UUID `AttemptID`。可信入口声明 `Purpose`，只接受 `user`、`internal`、`command` 或 `context`。`Original` 保留包装前的非空有序内容块，`Prefix` 只放同次发送的历史引文。`EncodeUserSubmitContent` 复制原问。若有前缀且首块是无注解的文本，前缀拼入首块开头。其他有前缀的情况单独前置一个文本块。提交用同一编码结果，按普通输入校验整条内容并争用同一写入资格。`Encoded` 可供核对内容，不含完整传输信封。

仅当 `Purpose=user`、`Echo.Status=unsupported`、本次无错误、`Result=applied` 且 `Acceptance.Sent=true` 时，SDK 随 `UserSubmitResult.Submitted` 交付一次本地 `input.submitted`。事实用固定 `EventID`、原生根、意图和尝试引用原问，标记 `local` 及 `written` 或有明确接纳依据的 `accepted`，不存前缀、不虚构原生条目。任何错误均保留已有回执证据。未应用、取消、拒绝、超时或写后丢回执时不补录、不自动重发。原生观察和调用返回可以任意先后到达。[事件交付与投影](events.md#用户观察与规范投影)

### 用户消息归并

`ProjectUser` 每次接收一条 `UserObservation`。原生事件和本地事实同时出现时报 `invalid_argument / ambiguous_user_observation`。无观察或非用户事件返回空结果。本地事实须带回可信原问。宿主按已核实的来源提供 `UserCorrelationState`，通过 `ByKey` 查既有位置，通过 `ByAttempt` 查同一根会话的可信尝试，未命中表示无此证据。SDK 只读这些关联。使用 `UserCorrelationMap.Record` 时由调用方维护一对一约束和持久化。[^core]

- `DialogueUser.Key` 是不透明的发生标识。原生键区分存储域、原生根、主线或子来源及稳定发生坐标；各字段分段无歧义编码，空存储域保留占位，不同域、根、主线或子来源及发生坐标不得得到同一键。未显式提供 `NativeDomain` 时使用已核实的来源域，同一原生来源的历史与实时观察归一致；显式值覆盖默认并隔离其他域。本地键区分来源、根和意图。连接代次与交付 `EventID` 不进入跨重连的键。同一 Turn 内不同项即使同文也保留。已有键用 `Revision` 在原位置整条替换。
- 只有来源、原生根、用途和不可冒领的一对一关联均已核实，才可用 `AliasOf` 折叠同一发生。先到的条目保留位置，原生证据优先。若为合发的输入，按关联取 `Original` 展示。正文、前缀、摘要、时间、Turn、到达顺序和裸 `clientId` 都不能建立关联。另一次有据的手工粘贴独立保留。
- 关联冲突或可能混入包装时保留各观察及独立发送状态，用 `Conflict` 或 `Ambiguous` 标明待核。重编 ID 的历史只有可靠别名或权威完整覆盖且替代边界明确时才可折叠。单独设置 `AuthoritativeHistory` 不能证明边界。
- 已证主线真人可标 `human`，作者可以是 `unknown`，无需本地提交。仅有 user 角色时保留 `unverified`。命令、合成输入、工具结果、子会话、中断占位、注入和系统内容不得计作真人。`CountsAsMainlineHuman()` 只接受没有冲突和歧义的 `human`。此判定不代表工作已完成或允许转交。

<a id="context-inject"></a>

### 仅注入上下文

可选操作 `Inject` 将 user 内容加入本 Session 上下文。它与 `StartOrSteer` 共用内容校验和写入准入，且不会触发新的模型响应、启动工作或改变中断目标。另一笔输入写入在途时，注入返回 `failed_precondition` 与 `Sent=false`。关闭中的 Session 不接纳注入。不支持时返回 `unsupported`。

| 适配器 | 接纳证据与消费时机 |
| --- | --- |
| Codex | 通过 `thread/inject_items` 追加。接受响应证明原生接纳，使用该内容的模型请求由原生执行顺序决定。原生方法不可用时返回 `unsupported`。 |
| Claude | 原生实时初始化已确认支持版本时，提交 `shouldQuery=false` 的用户消息。成功写出仅证明 `Sent=true`。 |
| Pi | 在会话扩展启用并验证后提供注入。收到 `handled` 证明原生接纳命令；空闲时追加，活动工作期间在当前 turn 后追加。 |

#### 注入就绪与批量历史

`InjectReadinessReader.InjectReadiness()` 只读当前附着的内存快照，报告 `Status`、`Channel`、`Reason` 和两个独立的验证结果。`none`、`single_user`、`batch_history` 标明所指通道。`supported` 只覆盖已有依据的操作。`not_ready` 表示尚缺就绪条件，`unknown` 表示依据不足或冲突，只有确证不可用时才报告 `unsupported`。`RequiresFirstInputForInit` 需要当前版本和启动方式下的因果证据。`MixedRolesVerified` 需要目标服务对多角色接纳、保留与可用性的独立证据。更换附着后重判，旧回执不能覆盖新结论。[^core]

`HistoryInjector.InjectHistory` 接受有序的非空 `[]HistoryMessage`。`ValidateHistoryMessage` 和 `ValidateHistoryMessages` 限定每项为 `user` 或 `assistant` 的单个非空、无注解、有效 UTF-8 文本块。任一项无效则整批拒绝，不接受原生 JSON、其他角色或附件。该限制只适用于历史注入。每批至多一次原生提交，不拆分、不启动模型轮次。原 `Injector.Inject` 仍只注入一条 user。调用方负责将两种注入与普通输入排序，SDK 在实际写入时复核准入、连接和关闭状态。

`InjectMeasurer.MeasureInject` 与 `InjectHistoryMeasurer.MeasureInjectHistory` 复用各自发送编码，不写入。`PayloadBytes` 是负载字节数，`EnvelopeBytes` 包括信封、转义和多字节编码，动态字段未定时用保守上界并标记 `Conservative`。`FitsFrame()` 当且仅当 `MaxFrameBytes > 0` 且 `EnvelopeBytes <= MaxFrameBytes`。上界放不下时，实际帧仍可能合限。最终按实际帧复核，超限写前返回 `resource_exhausted` 和 `Sent=false`。字节数不能用于推断模型 token 数。

注入沿用[回执](#回执)的证据分级。部分写、写后断线或超时无法判定结果时保留已知证据，返回 `outcome_unknown`。SDK 不选材、不自动重试、不替调用方切换通道。只有已证通道不支持且本次完全未应用，调用方才可据此改道。忙、参数错误、未就绪或仅有 `Sent=false` 均不足。一次接纳不保证整批原子应用、持久化或模型采用。[Codex 映射](../codex/native-protocol.md#用户消息与历史注入) · [Claude 映射](../claude/design.md#单条注入的就绪依据)

## 交互与回答权限

`session.interaction_requested` 交付不透明的 `InteractionRef`、请求及是否阻塞的标志。引用绑定原 Session、本次附着、工作与原生请求。回答者仅使用这个引用和请求内实际提供的选项。Session ID、条目 ID、原生请求 ID、历史通知、子 Agent 的父子关系和工具类别都不能单独授予回答权。[请求与回答](values.tsp) · [交互事件](events.tsp)

| 请求 | 合法回答及校验 |
| --- | --- |
| `permission` | 请求至少给出一个选项，其 `optionId` 在该请求中唯一。选 `selected` 时提交该请求提供的 ID；`cancelled` 省略 ID。选项 `allow` 和 `reject` 明确给出 `once`、`turn`、`session` 或 `always` 作用域，`cancel` 不带作用域。独立的 MCP 审批可以没有 `toolCallId`。 |
| `form` | `accept` 携带符合原请求 schema 的 JSON 对象，`decline` 和 `cancel` 省略内容。适配器只接受其能准确表达的 schema。Claude 的多选回答接受字符串或字符串数组，数组按原有选项校验后用逗号加空格连接并写回。 |
| `url` | 请求提供外部流程的入口，回答仅含 `accept`、`decline` 或 `cancel`。用户同意进入流程只证明这次回答，流程是否完成须有原生证据。 |

每次 `Answer` 先核对本次附着仍持有原请求、请求可回答且回答类型匹配，再接纳至多一个原生提交。跨 Session 的引用、已过期的请求、重复回答和旧运行引用均被拒绝。本地校验失败保留原回答权；原生尚未收到任何提交的确定证据允许恢复本次回答资格。若派发结果未知则不能重发。不同交互独立，某一项结算不会关闭其他待决请求。

原生结算事件可以先于调用回执到达。Claude 接受 URL 请求后，按同一 Session、MCP 服务和原生 elicitation ID 等待完成通知，再报告 `completed`；等待期间关闭 Session 时报告 `expired`。Codex 按原生 `serverRequest/resolved` 确认并报告 `answered`。Pi 的审批和单题表单按各自期限接纳一次回答，写成功只证明本地已发送，工具结果另行报告结算。通用关闭结果还包括 `cancelled` 和 `failed`。

## 错误模型

调用方使用稳定分类与原因识别错误。无效参数、能力不支持和会话状态不允许的操作，在可预先确认时均须在原生副作用前失败。明确的原生拒绝、原生不可用、资源耗尽、已经关闭和派发结果未知分别表达。错误信息须去除凭据与恢复材料。涉及提交的操作即使失败也保留本次已观察到的接受证据。[错误与回执声明](core.tsp)

## 能力接口

`Start` 报告 Core 的基础能力；Session 给出本次打开后实际可用的能力快照和 `EffectiveTools`。能力按 `prompt`、`permissions`、`elicitation`、`tools`、`injectEnv`、`workspace`、`trace` 七域表达，Session 快照只能收窄 Core 快照。调用方通过可选的归档、标题设置、配置、上下文注入或待答交互查询操作访问相应能力。缺失的能力或本次原生环境不支持的操作须明确报告。完整的能力分工和 Provider 取值见[Provider 能力矩阵](provider-matrix.md)。

支持 `SetConfig` 的 Session 每次只接收一个 `model` 或 `effort` 更新和一个非空值。重复请求仍须独立派发。发送与原生接纳证据见[配置回执](session-options.md#模型与-effort)；调用方需要多项顺序更新时须自行串行提交。Codex 使用 thread settings，须具备相应实验能力。Claude 使用 `set_model` 或在读取当前设置后仅更新 effort 对应项。Pi 的模型更新须有明确 provider；effort 更新后还核对 Pi 报告的实际 thinking level。Antigravity 使用 [ACP 配置选项](session-options.md#模型与-effort)。

### 按 ID 归档

已启动的 Codex Core 提供可选的 [SessionArchiver](core.tsp)。调用方用主会话 ID 查询归档状态，或在从未附着、已关闭时归档和解档。已附着的 Session 仍通过 `Archiver` 操作固定主身份。两条入口共享[原生归档语义](../client/session.md#归档与恢复)。

按 ID 设置时，每次重新查询。已达目标也成功，回执为 `sent=false` 且省略 `nativeAccepted`。查询失败时同样没有派发写请求，并返回错误。写请求收到明确拒绝时返回 `native_rejected`，保留拒绝证据。写出后丢失响应或解档响应身份错误时返回 `outcome_unknown`，不自动重发。

调用方自动重连时传 `ResumeOptions.requireUnarchived=true`。Codex 的普通恢复、指定权限恢复和回放恢复复用前置读取，确认目标主线程已归档时返回 `failed_precondition/session_archived`，释放本次占用，禁止解档、附着和输入派发。省略该字段或传 `false` 表示显式恢复。

Codex 的显式 `Resume`、`ResumeWithPermissions`、`ResumeWithReplay` 和 `ResumeWithCoverage` 在本地配置校验后按原 ID 读取一次主线程元数据。确认已归档时，先调用 [原生解档](../client/session.md#归档与恢复)，再按原 ID 执行一次 `thread/resume`。解档被拒、结果未知或身份冲突时终止。附着后发现所属会话或创建时间改变时按恢复失败规则清理。恢复本身不派发用户输入。后续恢复失败也不自动回写归档状态。

普通恢复遇到对端明确不支持 `thread/read` 或缺少可识别的存储路径时，沿用原生恢复，跳过解档。其他读取失败直接返回。显式回放复用原有前置读取，先核对历史来源，解档后以返回的主线程为基准继续核验。自动重连遇到归档按[独立恢复](#codex-session-独立恢复)规则终止该 Session，禁止自动解档。

### 本地子进程生命周期

`LocalProcessOwner` 是具体 Session 或 Core 的可选接口。不改动 `Session`、`Core` 或事件流。`LocalProcess()` 只返回该对象拥有的本地子进程句柄。外部传输即使提供完成回调，也不提供本地进程证据。句柄绑定本次进程实例，不能用 PID 或持久 Session ID 替换。

`WaitExit` 读取进程拥有者的唯一等待结果。拥有者记录退出前已接纳显式关闭时，`Expected` 为 true。零退出码只表示进程以零码退出，也可能是意外退出。流 EOF、链路错误及 Session 终止信号都不替代进程等待。

`WaitRelease` 独立确认本地资源和原生句柄已释放，SDK 已将接纳的原生输出交给原有事件路径。未完成的清理或交付失败不能返回成功。成功不要求调用方已经消费统一事件，也不证明旧输入的业务结果。

回放完成前，事件流按[回放合同](events.md)结算暂存的实时事件。历史读取中断时，`Next` 保留首个错误；按合同清空暂存区后，进程可以完成释放。实时事件无法进入暂存区或无法从暂存区移交到实时队列时，`WaitRelease` 返回交付错误。

两个结果均可晚观察、重复读取，并可由多个调用方等待。取消只结束本次等待。等待不接纳关闭，也不创建第二个事件消费者。当前实现见 [Claude 的 Session 进程证据](../claude/design.md#session-进程证据)和 [Codex 的 Core 进程证据](../codex/native-protocol.md#本地-app-server-的退出与释放)。

### 设置原生标题

`TitleSetter.SetTitle` 作用于本次打开或恢复附着的主会话。它不改变 Session ID，不提交聊天输入，也不直接修改历史文件。标题必须为有效 UTF-8，至少包含一个非空白字符，且不得含 NUL。SDK 原样发送合法标题。

Codex 将调用映射为 `thread/name/set`，用本次附着的 thread ID 填写 `threadId`，用标题填写 `name`。Claude 使用[当前 stream-json 附着的 `rename_session`](../claude/native-protocol.md#主会话重命名)。Pi 使用[当前 RPC 附着的 `set_session_name`](../pi/native-protocol.md#设置会话标题)。

关闭开始后拒绝新写入。原生方法明确不存在时返回 `unsupported`，其他原生拒绝返回 `native_rejected`。派发后无法确认结果时返回 `outcome_unknown`。SDK 不自动重发，并保留下层错误及派发证据供调用方检查。

成功仅表示原生确认请求，不表示已回读标题。原生端可以规范化名称。`session.info_update` 继续报告已观察到的原生事实。SDK 不根据改名响应合成事件。调用方需要按顺序更新标题时自行串行提交。

### 查询待答交互

`PendingInteractionReader.PendingInteractions` 是可选的只读 Session 接口，查询当前附着内仍可回答的交互请求。适配器接到原生请求后，先在本次附着的交互账本中登记原生回答入口和标准化请求事件，再发布 `session.interaction_requested`；查询与 `Answer` 共用同一份内存状态。

查询按登记顺序返回原 `session.interaction_requested` 事件的独立副本，保留原事件 ID、时间、条目关联、`InteractionRef`、标准化请求、`blocking` 及元数据。修改返回值不影响内部状态或后续查询与回答；接口不对外暴露原生回答句柄。

无待答请求时返回空列表；附着显式关闭或观察终止后返回 `closed`。查询排除已结算、原生已取消或解析、已知不可重试以及已接受但等待原生完成的 URL 请求。一次在途回答仅在原生写授权开始前仍可能回退重试时保持可见；原生写授权一旦启动，即使底层写入尚未返回，也不再作为待答项返回。查询结果只属于当前附着，新的附着不继承旧请求。回答资格仍由 `Answer` 串行作最终校验。当前由 Codex 与 Claude 适配器实现。

### 恢复并读取历史

`ReplayCore.ResumeWithReplay` 接受普通恢复选项。它核实原生主会话的身份、来源和配置，沿用普通恢复的失败清理规则。成功后，调用方拥有本次附着并负责关闭。返回的 `ReplaySession` 保留各适配器已支持的配置、注入和归档等可选操作。恢复请求的上下文只约束附着过程。

在取流前，调用方可通过 `ReplaySource()` 读取 Session ID、历史范围和原生证据。`Events` 交付唯一的消费者句柄。调用方在收到 `session.replay_completed` 后才提交新输入。若调用方负责持久化和发布，还须等待这些操作成功。[事件顺序与失败语义](events.md#历史回放流)

| 适配器 | 历史范围与穷尽证据 |
| --- | --- |
| Codex | 主 thread。依据见[原生协议](../codex/native-protocol.md#附着历史读取)。 |
| Claude | 已保留的活动主链。通过原生查询核实 Session、路径、完整范围与读取稳定性。允许以压缩摘要起始。 |
| Pi | 已附着 Session 中 `get_entries` 所报告的 leafId 及其父链。空叶表示空分支。按根到叶的顺序交付，父链缺失或循环时失败。 |

完成事件的 `ReplayCompletedPayload` 记录验证方法和原生证据。游标、稳定 ID 和重复读取提供的是各适配器的穷尽证据。宿主负责保管恢复材料并处理失败前已读取的内容。录制或模拟原生协议交互使用独立的 [Replay 测试工具](../replay/design.md)。

### 按原生锚点补读

`CoverageCore.ResumeWithCoverage` 用 `RecoveryOptions` 恢复同一原生主会话。普通恢复选项、身份和权限核对、资源归属及失败清理均沿用 `Resume`。可选的 `Anchor` 保存调用方上次确认的原生重叠边界。成功返回的 `RecoverableSession` 仍由调用方关闭。普通 `Resume` 不提供这份报告，自动重连的进程内断点不能代替保存的锚点。显式回放有独立的完成标记。[^core]

SDK 先缓冲实时观察，再核对存储域、根会话、历史模式和固定上界，读到重叠锚点，按[补读与实时交界](events.md#补读与实时交界)交付。补读不发起普通输入、注入或模型任务。`Coverage()` 返回 `HistoryCoverageReport` 的独立副本，保留 `Source`、原 `Anchor` 和可用的缺口原因及详情。

- `complete` 只覆盖本次已证连续的范围。无锚点时须证明从获准范围起点到上界完整，重建时标记 `Rebuilt`。空历史可以没有 `NextAnchor`。
- `gap` 表示缺项、丢锚、页链不完整、来源漂移或其他连续性缺口。`unknown` 表示证据不足。两者均不得推进锚点。丢锚后只有重新证明整个范围才可按重建处理。不能用时间戳、最后一帧、摘要或空页推断已覆盖。
- `NextAnchor` 只是可保存的候选。宿主在对应规范事件和修订已持久化、交界已核清后才能保存。交付或刷盘失败保留原边界，重读重叠按发生键归位。同一进程内的显式补读交接完成后，后续自动重连沿已交付的核对边界继续，不重交已交付历史，也不跳过其后的 Turn。刷新历史不能用于重发先前的输入。

### 读取主会话消息

`HistoryReader.ReadMainHistory` 接受已知主会话的原生 ID 和绝对工作目录。调用方可以提供原生进程的环境覆盖，以访问原来的会话存储。Core 必须已启动。SDK 负责释放读取所用的资源，清理完成前 Core 拒绝 `Stop`。返回值只包含读取结果，没有实时附着或旧交互的回答权限。

Antigravity 在独立 ACP 连接发送 `session/load`。读取请求不提交新输入、不启动模型执行，也不配置外部 MCP。SDK 按原生顺序返回请求与对应响应之间的用户和助手内容块。每个更新的 Session ID 必须与请求一致。响应可以省略 Session ID，返回时也必须一致。成功响应没有消息更新时，返回空列表。

Antigravity 按 ACP 原有的分块交付。结果报告缺少完整消息边界、原生记录 ID、父链、游标及分页。响应只界定这次观察的结束。读取不产生 `ReplaySource` 或 `ReplayCompletedPayload`。

身份冲突、意外的原生反向请求、无效内容、读取超限、请求失败、取消及清理失败都返回错误。SDK 关闭本次 ACP 客户端，错误时不交付部分结果。取消返回调用上下文的错误，清理失败也保留其诊断。

### 独立的原生历史查询

原生历史保留各自的身份和顺序。Codex 按 thread、turn、item 分页，Claude 按保存作用域读取 transcript 与父链，Pi 按记录顺序及分支读取保存文件。查询这些材料不创建实时 Session，不获得事件订阅或回答权限。借用 Codex Core 连接的查询只在 Core 已启动且未停止时可用，借用者限于查看服务信息和读取 thread、turn、item，由 Core 负责关闭连接。

## MASS 与 SDK 的职责边界

SDK 保证单 Session 交付和原生回答权。MASS 把观察绑定到本次运行，负责跨 Session 汇聚、应用寻址、历史导入、持久化与发布。加入应用信封时保留 SDK 的事件身份、时间、条目身份、payload 和元数据。加载保存的原生记录不会让旧请求重新可回答。

## 验收入口

| 场景 | 调用方可确认的结果 |
| --- | --- |
| 恢复时从完全访问切换为人工审批 | 返回的 Session 已核实本次审批及沙箱。如果原生证据不符，释放本次资源并返回错误。 |
| 打开或清理尚未结束时调用 Stop | 当前 Core 拒绝停止。清理完成后可再次停止；重复停止返回同一释放结果。 |
| 多方等待同一 Core 或 Session，取消其中一次 | 只有该次等待返回取消错误。其余等待与终止后重复等待取得相同结果。获准停止时若释放失败，后续等待仍保留该错误。 |
| 两个 Codex Session 共享的本地进程在最后一批输出后意外以零码退出 | `WaitExit` 报告 `Expected=false`。Core 报告 `core_terminated`。两个 Session 均可在终止后按原顺序排空各自输出，`WaitRelease` 独立报告交接结果。 |
| 分别对 Claude、Pi 和 Antigravity 终止一个独占进程 | 对应 Session 结算，另一 Session 仍可使用。关闭剩余 Session 后，Core 继续运行，直到获准停止。 |
| 前一代连接的终止通知晚到 | 旧连接保留原结果，新连接和已确定的 Core 终态不受影响。 |
| 两次输入同时提交 | 已在途写入继续，另一次不写原生帧并报告 `not_applied`。 |
| 暂停事件交付，分别模拟有效的原生成功回执、原生明确拒绝和单向写入完成 | 分别核对原生接纳为 true、false 或未知。三种情况均可取得输入回执。 |
| A 写完后回执未知，期间无状态更新 | 独立提交或支持的注入 B 各自只发送一次。迟到的 A 回执不能替换 B 的中断目标或恢复已消费的回答权。 |
| 重复或跨附着回答同一请求 | 至多一个回答获准进入原生提交；旧引用和新引用不能互换。 |
| 查询当前附着的待答交互 | 返回与实时流一致的原请求事件独立副本，按登记顺序排列；原生写授权开始、结算或取消后不再返回，附着关闭后返回 `closed`。 |
| 关闭前已有事件等待消费 | 已取得的流保留原顺序并可排空，关闭结果与原生工作是否完成分别报告。[事件流与终止](events.md#session-附着关闭与原因稳定性) |
| 未提交输入，关闭原文交付，同一根线程收到两个同文项和一次重复 | 保留两个独立的规范键，重复项只修订原位置。无独立关联或可信原生来源证据时保持 `unverified`，不计真人；错根项不计入主线。 |
| 普通问题与历史引文合发，原生观察早到、晚到或缺失 | 有据关联只展示原问。独立粘贴不删前缀。只在确证无回显且满足成功条件时补录一次。 |
| 保存锚点后补读，混入同项修订与实时重复 | 修订保留，重叠不新增条目。丢项或漂移不推进。Claude 多块仍逐块交付，投影后保留完整一行。 |
| 有序 user、assistant 注入，含转义和多字节文本 | 一次原生调用，零模型轮次。实际帧恰好合限可发送，超一字节不写。 |
| 注入中发生并发输入、恢复、部分写或响应丢失 | 不交错写入，按证据区分未发送和结果未知。无探测、自动降级或重放。 |

[^core]: [结构化输入、用户投影、历史覆盖与注入接口](core.tsp)。
