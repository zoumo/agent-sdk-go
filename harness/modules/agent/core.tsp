import "./events.tsp";

namespace AgentSDK;

/** 各适配器独立提供的本机安装发现，不属于 Core。 */
op discover(options: DiscoverOptions): Installation | OperationError;

model DiscoverOptions {
  /** 仅查找入口，不执行版本命令。 */
  pathOnly?: boolean;
}

model Installation {
  /** 可执行入口的绝对路径，保留符号链接入口。 */
  executable: NonEmptyString;

  /** pathOnly 时不填。 */
  version?: NonEmptyString;
}

/** 进程内启动声明。四种适配器均可省略，默认使用各自的程序和 stdio。 */
model LaunchOptions {
  executable?: string;
  args?: string[];
  dir?: string;
  env?: unknown;
}

/** Claude Core 的用户回显配置。缺省不改变启动参数。 */
model ClaudeCoreConfig {
  launch?: LaunchOptions;
  replayUserMessages?: boolean = false;
}

model CodexLaunchOptions extends LaunchOptions {
  /** 空值走 stdio，非空值只接受 Unix 绝对地址或回环 ws IP 和端口。 */
  listen?: string;
}

model CodexConnectOptions {
  url: NonEmptyString;
  tlsConfig?: unknown;
}

/** launch 与 connect 互斥。两者均省略时使用默认启动声明。
 * Unix 和 WebSocket 首次初始化后自动恢复，托管进程退出终止 Core。
 * 追踪、指标和原生选项由语言绑定提供，不作为协议字段发送。 */
model CodexCoreConfig {
  launch?: CodexLaunchOptions;
  connect?: CodexConnectOptions;
  initialize?: unknown;
  limits?: unknown;
  tracer?: unknown;
  tracerProvider?: unknown;
  meterProvider?: unknown;
}

/**
 * 下列 interface 表示对活对象的操作。open、resume 和 events 返回调用权限，
 * 其类型分别是 Session 和 EventStream。相同的原生 sessionId 不能代替该权限。
 * 操作参数及回执均为逻辑值；等待、取消、文件访问和原生错误由语言绑定承载。
 */
interface Core {
  /** 首次失败直接返回，允许重试。首次成功后固定基础能力。
   * 恢复中重复调用只返回能力副本，不启动另一轮重连，也不证明就绪。 */
  start(): Capabilities | OperationError;

  /** 要求 Core 就绪。在确认新建主会话的原生身份后返回。
   * 连接恢复中立即返回 unavailable / core_recovering，未发送。
   * 可能已发送但无确认时保留 outcome_unknown，禁止自动重发。 */
  open(options: OpenOptions): Session | OpenFailure;

  /** 定向恢复指定的原生主会话。历史记录不能作为当前附着的实时事件。
   * 断线结算同 open。新代次就绪后可独立恢复其他身份，已登记身份仍互斥。 */
  resume(options: ResumeOptions): Session | OpenFailure;

  /** 仍有使用 Core 资源的操作或存活的 Session 时拒绝。接纳停止后只释放一次资源，
   * 取消连接恢复并丢弃迟到结果。缓存清理结果，随后 Core 处于终态，包括释放失败的情况。 */
  stop(): void | OperationError;

  /** 可并发、重复等待 Core 终止。正常停止返回 void，异常终止保留首次原因。
   * 取消只结束本次等待。重连中继续等待，永久失败或超期返回 unavailable / core_terminated。
   * 单个 Session 结束不会使健康的 Core 终止。 */
  wait(): void | OperationError;
}

/** 已启动 Core 的可选能力，不创建业务 Session 或发送 prompt。 */
interface ModelLister {
  listModels(options: ListModelsOptions): ModelCatalog | OperationError;
}

model ListModelsOptions {
  /** 缺省为 false；刷新失败不替换上次成功的快照。 */
  refresh?: boolean;
}

model ModelCatalog {
  /** 成功时必有数组，无可用模型时返回空数组。 */
  models: Model[];
}

model Model {
  /** 原生运行时接受的模型选择 ID。 */
  id: NonEmptyString;

  name?: string;
  description?: string;
  isDefault?: boolean;
  reasoningEfforts?: ReasoningEffort[];
  defaultReasoningEffort?: NonEmptyString;
}

model ReasoningEffort {
  id: NonEmptyString;
  description?: string;
}

/** 可选的恢复能力。成功后调用方拥有本次附着。连接恢复期间与 resume 同样拒绝。 */
interface ReplayCore {
  resumeWithReplay(options: ResumeOptions): ReplaySession | OpenFailure;
}

/** 可选的同一主会话补读能力。附着失败沿用 resume 的释放证据。
 * 已附着但不能证明历史连续时，仍可通过 coverage 查询缺口。 */
interface CoverageCore {
  resumeWithCoverage(options: RecoveryOptions):
    | RecoverableSession
    | OpenFailure;
}

model RecoveryOptions extends ResumeOptions {
  /** 上次已持久化的重叠边界。省略时要求核实完整保留范围。 */
  anchor?: HistoryCoverageAnchor;
}

interface RecoverableSession extends Session {
  /** 本次补读所能证明的范围，返回独立副本。 */
  coverage(): HistoryCoverageReport;
}

model HistoryCoverageAnchor {
  sourceDomain?: NonEmptyString;
  sessionId: NonEmptyString;
  historyMode?: NonEmptyString;
  turnId?: NonEmptyString;

  /** 有值时必须在指定的 turn 中找到。 */
  itemId?: NonEmptyString;

  cursor?: NonEmptyString;
  recordUuid?: NonEmptyString;
}

alias HistoryCoverageStatus = "complete" | "gap" | "unknown";

model HistoryCoverageReport {
  status: HistoryCoverageStatus;
  source: HistorySource;
  anchor?: HistoryCoverageAnchor;

  /** 仅 complete 可提供。调用方持久化对应事件与修订后才可推进。 */
  nextAnchor?: HistoryCoverageAnchor;

  rebuilt?: boolean;
  gapReason?: NonEmptyString;
  gapDetail?: string;
}

/** 可选接口。只返回本次附着或运行拥有的本地进程。 */
interface LocalProcessOwner {
  localProcess(): LocalProcess | null;
}

/** 结果可重复读取，单次等待取消由语言绑定承载。 */
interface LocalProcess {
  /** 唯一进程等待的结果，独立于事件流。 */
  waitExit(): ProcessExit | OperationError;

  /** 本地资源已释放且 SDK 已交接已接纳输出。调用方不必消费统一流。 */
  waitRelease(): void | OperationError;
}

model ProcessExit {
  expected: boolean;

  /** 语言绑定保留的原生等待诊断。零退出码时省略。 */
  waitErr?: string;
}

/** 可选的只读能力。Core 已启动时可读取指定主会话的消息。 */
interface HistoryReader {
  readMainHistory(options: MainHistoryOptions): MainHistory | OperationError;
}

model MainHistoryOptions {
  sessionId: NonEmptyString;

  /** 主会话的绝对工作目录。 */
  cwd: NonEmptyString;

  processEnv?: Environment;
}

model MainHistory {
  sessionId: NonEmptyString;
  messages: HistoryMessage[];
  limitations: HistoryLimitation[];
}

model HistoryMessage {
  role: "user" | "assistant";

  /** 原生端按块交付时，每块对应一个条目。 */
  content: ContentBlock;
}

union HistoryLimitation {
  "no_message_boundaries",
  "no_native_record_ids",
  "no_native_parent_chain",
  "no_native_cursor",
  "no_native_pagination",
}

interface ReplaySession extends Session<ReplayEventStream> {
  replaySource(): HistorySource;
}

model HistorySource {
  sessionId: NonEmptyString;
  scope: "all_retained_main_history" | "active_branch";
  native: JsonObject;
}

/** 句柄绑定固定的主会话身份和唯一事件流。
 * Codex Unix 和 WebSocket 断开时独立替换原生附着。首次排队不计时，
 * 从实际开始恢复起独享 30 秒，退避、补偿和再次等待连接均不重置期限。
 * 恢复期间有效业务写立即返回 unavailable / session_recovering，
 * 有接受证据的回执给出 sent=false。已派发且结果未知的操作不重发。
 * 单个 Session 到期或身份、权限核对失败只终止本 Session。 */
interface Session<Stream = EventStream> {
  id(): NonEmptyString;
  capabilities(): Capabilities;
  effectiveTools(): EffectiveTools;

  /** 读当前附着的内存快照，无需取流。 */
  status(): SessionStatus;

  /** 唯一消费者只能成功取流一次。自动恢复保留原流和已接纳事件顺序。
   * 显式关闭开始后拒绝新取流。 */
  events(): Stream | OperationError;

  /** 先校验并复制整条输入，再尝试提交。可接受当前工作时尝试加入，
   * 否则交给原生端启动或调度。每个 Session 同时只接纳一次输入写入。 */
  startOrSteer(input: Input): InputReceipt | ReceiptFailure<FailedInputReceipt>;

  /** 使用当前附着、工作和未结算的原生请求校验回答，每个请求至多提交一次。
   * 替换附着后旧引用失效。重发的实时请求分配新的引用，不自动重发旧回答。 */
  answer(interaction: InteractionRef, answer: Answer):
    | InteractionReceipt
    | ReceiptFailure<FailedInteractionReceipt>;

  interrupt(options?: InterruptOptions):
    | InterruptReceipt
    | ReceiptFailure<FailedInterruptReceipt>;

  /** 取消本 Session 的恢复，释放当前附着的资源并拒绝新操作。重复调用返回同一清理结果。
   * 普通实时流可以排空已接纳的事件。完成标记前关闭会终止回放。 */
  close(): void | OperationError;

  /** 替换附着期间继续等待。解除对 Core 的占用后报告 Session 终态，无须等待消费者排空事件。
   * 并发和重复等待得到同一结果。正常终止返回 void，异常终止保留首次原因。
   * 取消只结束本次等待，不触发关闭。 */
  wait(): void | OperationError;
}

/** 仅具备原生定向停止能力的 Session 实现此可选接口。 */
interface BackgroundCanceler {
  /** 按当前附着授权提交单项停止。接纳回执不代表工作已经结束。 */
  cancelBackground(cancel: BackgroundCancel): void | OperationError;
}

/** 支持可选 EventStreamDiscard 能力的流可主动丢弃未读事件。 */
interface EventStream {
  /** 由一名消费者顺序等待。自动恢复期间没有事件时继续等待。
   * 返回 void 表示正常排空。异常排空后重复读取返回
   * 稳定终止原因。单次等待取消只结束该次读取，不关闭流或中断工作。 */
  next(): Event | void | OperationError;
}

/** 支持可选 EventStreamDiscard 能力的流也会释放暂存的实时事件。 */
interface ReplayEventStream {
  /** 顺序交付历史、一个完成标记和实时事件。完成标记前的读取取消会终止回放。 */
  next(): ReplayEvent | void | OperationError;
}

/** 实时流或回放流可选的附加能力，不改变取流返回类型。 */
interface EventStreamDiscard {
  /** 幂等丢弃未交付事件。返回后新发起的 next 不再返回事件，
   * 并发读取可能已经取出事件。不关闭 Session。 */
  discard(): void;
}

/** 能力快照按 7 个域组织。true 表示已声明支持；省略和 false 均表示不可用。
 * 子域全为 false 时省略该子对象。text 输入、基础 AdditionalSystemPrompt 和
 * 基础 MCPServers 是通用基线，不在此声明。Core.Start() 报告 Core 级已知上限；
 * Session.capabilities() 报告本次附着的实际可用快照，只能收窄该上限。 */
model Capabilities {
  prompt?: PromptCapabilities;
  permissions?: PermissionCapabilities;
  elicitation?: ElicitationCapabilities;
  tools?: ToolCapabilities;
  injectEnv?: InjectEnvCapabilities;
  workspace?: WorkspaceCapabilities;
  trace?: TraceCapabilities;
}

model PromptCapabilities {
  image?: boolean;
  audio?: boolean;
  resource?: boolean;
  resourceLink?: boolean;
}

model PermissionCapabilities {
  approvalRequest?: boolean;
  presets?: PermissionPresetCapabilities;
}

model PermissionPresetCapabilities {
  fullAccess?: boolean;
  manualReview?: boolean;
  autoReview?: boolean;
}

model ElicitationCapabilities {
  form?: boolean;
  url?: boolean;
}

model ToolCapabilities {
  elicitation?: boolean;
  restrictLocal?: boolean;

  /** 是否支持在本次附着注册进程内工具。空注册集合不影响此能力值。 */
  dynamicTools?: boolean;
}

model InjectEnvCapabilities {
  process?: boolean;
  shell?: boolean;
}

model WorkspaceCapabilities {
  additionalDirs?: boolean;
}

model TraceCapabilities {
  prompt?: boolean;
}

/** 本次打开或恢复的内置工具选项。 */
model ToolOptions {
  /** 省略按启用请求。Pi 仅在显式 true 时挂载合成提问扩展。
   * 请求开启可以降级为 false，并在 EffectiveTools 回报；
   * 显式关闭必须得到 false，无法保证时在原生副作用前返回 unsupported。 */
  elicitation?: boolean;

  /** 省略按 false 请求。 */
  restrictLocal?: boolean;

  /** 省略按 false 处理，沿用 adapter 默认行为。true 请求关闭本次附着的原生子 Agent 派生。
   * 恢复时须重新提供。不改变历史和观测范围。Claude 仅限制直接派生工具；forked Skill 仍可启动子 Agent。
   * Pi 和 Antigravity 没有该映射。
   * 没有原生映射时，在原生附着前返回 unsupported，原因为 disable_subagents_unsupported。
   * 此选项不进入 EffectiveTools。 */
  disableSubagents?: boolean;
}

/** 本次 Session 实际生效的内置工具配置。 */
model EffectiveTools {
  elicitation: boolean;
  restrictLocal: boolean;
}

/** 环境 overlay 逐键设置；空值表示设置为空字符串。键非空、无等号和 NUL，
 * 按 ASCII 大小写折叠后唯一。键和值均为 UTF-8，值不得含 NUL。 */
alias Environment = Record<string>;

alias PermissionPreset = "manualReview" | "autoReview" | "fullAccess";

/** model 和 effort 使用 provider 接受的 UTF-8 原文，不含 NUL。空值表示省略。 */
model SessionConfig {
  `model`?: string;
  effort?: string;
}

/** Pi 保留原生扩展发现，SDK 按本次附着选项显式加载会话扩展。 */
model OpenOptions {
  /** 主会话工作目录，必须是绝对路径。 */
  cwd: NonEmptyString;

  permissionPreset?: PermissionPreset = "fullAccess";

  /** 省略或 false 时交付当前 Session 收到的原生事件。 */
  disableNativeEvents?: boolean = false;

  /** 仅作用于 Session 自有的原生进程。 */
  processEnv?: Environment;

  /** 仅作用于该 Session 中受支持的命令执行环境。 */
  shellEnv?: Environment;

  /** 空字符串表示省略；附加在默认系统提示之后，不含 NUL。 */
  additionalSystemPrompt?: string;

  additionalDirs?: string[];
  tools?: ToolOptions;

  /** 本次附着的完整注册集合。空列表表示本次未绑定工具。
   * 恢复时重传并重新绑定。Codex 使用原生保存的定义，调用方须重传一致的定义。 */
  dynamicTools?: DynamicTool[];

  /** 调用方已经合并的最终列表。恢复时调用方须重传。 */
  mcpServers?: MCPServer[];

  mcpFiles?: MCPFileSystem;
  config?: SessionConfig;
}

model ResumeOptions extends OpenOptions {
  sessionId: NonEmptyString;

  /** 自动重连传 true。发现原生会话已归档时拒绝恢复，省略或 false 允许显式解档。 */
  requireUnarchived?: boolean;
}

/** 描述字段沿用 MCP。名称在本次注册中区分大小写且唯一。 */
model DynamicTool {
  @pattern("^[A-Za-z0-9_-]{1,64}$")
  name: string;

  /** 至少包含一个非空白字符。 */
  description: NonEmptyString;

  inputSchema: DynamicToolInputSchema;
  handler: DynamicToolHandler;
}

model DynamicToolInputSchema is JsonObject {
  type: "object";
}

/** 本次 Session 的进程内调用权限。语言绑定提供原生请求的取消信号。
 * Codex 自动恢复保留已派发工具的证据，同一 Turn 和调用 ID 不重复执行。 */
interface DynamicToolHandler {
  invoke(arguments: JsonObject): DynamicToolResult;
}

/** 语言绑定报告调用结果。失败且文本为空时使用通用说明。 */
model DynamicToolResult {
  text: string;
  isError: boolean;
}

/** 调用方提供的只读文件系统权限。提供时只接纳其中的相对路径；
 * 省略时只接纳宿主可读取的本地绝对路径。该权限仅在本次打开操作中使用。 */
scalar MCPFileSystem;

/** 同一列表中的服务名称区分大小写、必须唯一且不含句点。统一层接受 stdio
 * 和 Streamable HTTP。适配器在执行原生操作前验证该 transport 和字段组合。 */
union MCPServer {
  stdio: MCPStdioServer,
  http: MCPHTTPServer,
}

model MCPStdioServer {
  name: NonEmptyString;
  transport: "stdio";
  command: NonEmptyString;
  args?: string[];
  cwd?: string;
  env?: MCPNamedValue[];
  envFrom?: MCPImportSource[];
}

model MCPHTTPServer {
  name: NonEmptyString;
  transport: "http";
  url: NonEmptyString;
  headers?: MCPNamedValue[];
  headersFrom?: MCPImportSource[];

  /** 从给定环境变量名解析 header 值。仅在适配器支持时使用。 */
  envHeaders?: Record<string>;

  bearerTokenEnvVar?: string;
}

/** 先按声明顺序导入文件，再应用显式赋值；相同名称由后一项覆盖。
 * 文件中的键区分大小写。目标 HTTP 头名称按大小写不敏感规则匹配。 */
model MCPImportSource {
  fileRef: {
    path: NonEmptyString;
  };
}

/** 同一显式列表内名称唯一，值和文件来源必须恰有一项。 */
union MCPNamedValue {
  literal: {
    name: NonEmptyString,
    value: string,
  },
  fromFile: {
    name: NonEmptyString,
    valueFrom: {
      fileKeyRef: {
        path: NonEmptyString,
        key: NonEmptyString,
      },
    },
  },
}

model Input {
  @minItems(1)
  content: ContentBlock[];
}

/** sent、nativeAccepted 和 nativeRecorded 分别表示发送、原生接纳和原生记录。
 * 未观察就省略；明确否定才填 false。 */
model Acceptance {
  sent?: boolean;
  nativeAccepted?: boolean;
  nativeRecorded?: boolean;
}

alias InputResult = "applied" | "not_applied";

/** 已应用时 submission 标识该次提交。确定未应用时 submission 为空字符串，
 * 调用方保留输入。回执仅表达提交证据，执行进展另见实时事件。 */
union InputReceipt {
  applied: {
    submission: NonEmptyString,
    result: "applied",
    acceptance: Acceptance,
  },
  notApplied: {
    submission: "",
    result: "not_applied",
    acceptance: Acceptance,
  },
}

/** 失败时分别保留能够证明的身份、结果及接纳阶段。丢失原生响应时可只有
 * 接纳证据；未知结果不能推定为 not_applied。 */
model FailedInputReceipt {
  submission?: NonEmptyString;
  result?: InputResult;
  acceptance: Acceptance;
}

alias UserInputOperation = "submit" | "steer";
alias UserCapabilityStatus =
  | "supported"
  | "unsupported"
  | "not_ready"
  | "unknown";

model UserCapabilityFact {
  status: UserCapabilityStatus;
  basis: NonEmptyString;
}

/** 四项分别判定，均不授予写权限。 */
model UserCapabilities {
  echo: UserCapabilityFact;
  external: UserCapabilityFact;
  history: UserCapabilityFact;
  correlation: UserCapabilityFact;
}

/** 可选的 Session 查询，不发探测写。 */
interface UserCapabilityReporter {
  userCapabilities(operation: UserInputOperation): UserCapabilities;
}

alias UserInputPurpose = "user" | "internal" | "command" | "context";

model UserSubmitRequest {
  inputId: NonEmptyString;

  /** 调用方在每次发送前分配并保存的不透明 UUID。 */
  @format("uuid")
  attemptId: NonEmptyString;

  purpose: UserInputPurpose;

  @minItems(1)
  original: ContentBlock[];

  prefix?: string;
}

alias UserSubmitEvidence = "written" | "accepted";

/** 一次返回的本地事实，通过请求身份引用原问，不进入 Event。 */
model InputSubmittedFact {
  type: "input.submitted";

  @format("uuid")
  eventId: NonEmptyString;

  root: NonEmptyString;
  source: "local";
  inputId: NonEmptyString;

  @format("uuid")
  attemptId: NonEmptyString;

  purpose: "user";
  evidence: UserSubmitEvidence;
}

model UserSubmitResult {
  receipt: InputReceipt;

  /** 仅限 user、echo 为 unsupported、applied 且 sent 为 true。 */
  submitted?: InputSubmittedFact;

  capabilities: UserCapabilities;

  @minItems(1)
  encoded: ContentBlock[];
}

/** 校验失败可以尚未编码或判定能力。错误时保留已有证据，不补录。 */
model FailedUserSubmitResult extends ReceiptFailure<FailedInputReceipt> {
  capabilities?: UserCapabilities;
  encoded?: ContentBlock[];
}

/** 可选的结构化普通输入，与 startOrSteer 共用写入准入。 */
interface UserInputSubmitter {
  submitUserInput(request: UserSubmitRequest):
    | UserSubmitResult
    | FailedUserSubmitResult;
}

/** 进程内纯函数。返回普通输入内容块，未包含传输信封。 */
op encodeUserSubmitContent(original: ContentBlock[], prefix: string):
  | ContentBlock[]
  | OperationError;

alias DialogueUserSource = "native" | "local";

union DialogueUserKind {
  "human",
  "unverified",
  "command",
  "synthetic",
  "tool_result",
  "subagent",
  "interrupt",
  "inject",
  "system",
}

/** 调用方按 key 保存的规范视图，不增加实时事件分支。 */
model DialogueUser {
  key: NonEmptyString;
  source: DialogueUserSource;
  root: NonEmptyString;
  kind: DialogueUserKind;
  content: ContentBlock[];
  author?: string;
  link?: NonEmptyString;
  inputId?: NonEmptyString;
  evidence?: UserSubmitEvidence | "native";
  aliasOf?: NonEmptyString;
  revision?: boolean;
  conflict?: boolean;
  ambiguous?: boolean;
  origin?: "live" | "recovery" | "replay" | "local";
  turnId?: NonEmptyString;
  nativeItemId?: NonEmptyString;
  historyMode?: NonEmptyString;
  nativeDomain?: NonEmptyString;
}

model UserCorrelationEntry {
  key: NonEmptyString;
  root: NonEmptyString;
  domain?: NonEmptyString;
  inputId?: NonEmptyString;
  attemptId?: NonEmptyString;
  purpose?: UserInputPurpose;
  original?: ContentBlock[];
  prefix?: string;
  evidence?: string;
  source?: DialogueUserSource;
  linkedNativeKey?: NonEmptyString;
}

/** 查询范围限于本次已核实的来源。未命中返回 null。 */
interface UserCorrelationState {
  byAttempt(root: NonEmptyString, attemptId: NonEmptyString):
    | UserCorrelationEntry
    | null;
  byKey(key: NonEmptyString): UserCorrelationEntry | null;
}

/** 原生分支直接传入 next 返回的对象。两种观察互斥。 */
union UserObservation {
  native: {
    event: ReplayEvent,
    nativeDomain?: NonEmptyString,
    authoritativeHistory?: boolean,
  },
  local: {
    submitted: InputSubmittedFact,

    @minItems(1)
    original: ContentBlock[],

    nativeDomain?: NonEmptyString,
  },
}

/** 只读投影。没有用户观察时返回 null。 */
op projectUser(observation: UserObservation, known?: UserCorrelationState):
  | DialogueUser
  | null
  | OperationError;

model InteractionReceipt {
  interaction: InteractionRef;
  acceptance: Acceptance;
}

model FailedInteractionReceipt {
  interaction?: InteractionRef;
  acceptance: Acceptance;
}

model InterruptOptions {
  oncePerTarget?: boolean = false;
}

union InterruptReceipt {
  acknowledged: {
    result: "control_acknowledged",
    acceptance: Acceptance,
  },
  noActiveWork: {
    result: "no_active_work",
    acceptance: Acceptance,
  },
}

model FailedInterruptReceipt {
  result?: "control_acknowledged" | "no_active_work";
  acceptance: Acceptance;
}

/** 以下接口均是可选的 Session 能力。未提供时，调用方不得假定操作成功。 */
interface Injector {
  /** 只追加上下文，不要求模型响应。调用方自行与其他输入操作排序。 */
  inject(input: Input): InjectReceipt | ReceiptFailure<InjectReceipt>;
}

model InjectReceipt {
  acceptance: Acceptance;
}

alias InjectReadinessStatus =
  | "supported"
  | "not_ready"
  | "unsupported"
  | "unknown";
alias InjectChannel = "none" | "single_user" | "batch_history";

model InjectReadinessInfo {
  status: InjectReadinessStatus;
  channel: InjectChannel;
  reason: NonEmptyString;

  /** 仅在已证实本次启动依赖首问时为 true。 */
  requiresFirstInputForInit: boolean;

  /** 独立核实同一服务对混合角色的接纳、保留和可用性。 */
  mixedRolesVerified: boolean;
}

interface InjectReadinessReader {
  /** 查询当前附着的内存快照，不探测写入或预留写权限。 */
  injectReadiness(): InjectReadinessInfo;
}

/** Go 绑定复用 HistoryMessage。注入只允许一个无 annotations 的 UTF-8 文本块。 */
model HistoryInjectionMessage is OmitProperties<HistoryMessage, "content"> {
  content: {
    type: "text";
    text: NonEmptyString;
  };
}

@minItems(1)
model HistoryInjectionBatch is HistoryInjectionMessage[];

interface HistoryInjector {
  /** 一次原生提交，保序且不发起模型轮次。 */
  injectHistory(messages: HistoryInjectionBatch):
    | InjectReceipt
    | ReceiptFailure<InjectReceipt>;
}

/** 计量编码后的 UTF-8 字节。maxFrameBytes 为 0 表示上限未知。 */
model InjectEncodingMeasurement {
  payloadBytes: uint64;
  envelopeBytes: uint64;
  maxFrameBytes: uint64;

  /** 为 true 时 envelopeBytes 为含动态字段的保守上界。 */
  conservative: boolean;
}

interface InjectMeasurer {
  measureInject(input: Input): InjectEncodingMeasurement | OperationError;
}

interface InjectHistoryMeasurer {
  measureInjectHistory(messages: HistoryInjectionBatch):
    | InjectEncodingMeasurement
    | OperationError;
}

interface ConfigController {
  /** 单次请求一个配置项；调用方自行排序。回执始终保留原请求，包括校验失败。 */
  setConfig(change: ConfigChange):
    | ConfigReceipt
    | ReceiptFailure<FailedConfigReceipt>;
}

alias ConfigID = "model" | "effort";

model ConfigChange {
  id: ConfigID;

  /** 字面值，必须为有效 UTF-8 且不含 NUL。 */
  value: NonEmptyString;
}

model ConfigReceipt {
  change: ConfigChange;
  acceptance: Acceptance;
}

model FailedConfigReceipt {
  /** 原样保留请求中的 id 和 value，即使 id 未知或 value 为空。 */
  change: {
    id: string;
    value: string;
  };

  acceptance: Acceptance;
}

/** 已启动的 Core 按持久主会话 ID 管理归档，无需附着。 */
interface SessionArchiver {
  isSessionArchived(sessionId: NonEmptyString): boolean | OperationError;
  archiveSession(sessionId: NonEmptyString):
    | ActionReceipt
    | ReceiptFailure<ActionReceipt>;
  unarchiveSession(sessionId: NonEmptyString):
    | ActionReceipt
    | ReceiptFailure<ActionReceipt>;
}

interface Archiver {
  archive(): ActionReceipt | ReceiptFailure<ActionReceipt>;
  unarchive(): ActionReceipt | ReceiptFailure<ActionReceipt>;
}

interface TitleSetter {
  /** 原样发送有效 UTF-8，不得含 NUL 或仅含空白。成功只表示原生确认请求。 */
  setTitle(title: NonEmptyString): void | OperationError;
}

interface PendingInteractionReader {
  /** 返回当前附着仍可回答的原 session.interaction_requested 事件独立副本，按登记顺序排列。
   * 无待答项或正在恢复时返回空列表，Session 关闭后返回 closed。在途回答仅在原生写授权前仍可能回退重试时可见；
   * 写授权开始、已结算、原生取消、不可重试及已接受等待完成的 URL 请求均不再返回。 */
  pendingInteractions(): Event[] | OperationError;
}

model ActionReceipt {
  acceptance: Acceptance;
}

/** 操作失败也返回可用回执。receipt 和 error 属于同一次调用。 */
model ReceiptFailure<R> {
  receipt: R;
  error: OperationError;
}

enum ErrorCode {
  invalidArgument: "invalid_argument",
  failedPrecondition: "failed_precondition",
  unsupported: "unsupported",
  unavailable: "unavailable",
  resourceExhausted: "resource_exhausted",
  outcomeUnknown: "outcome_unknown",
  nativeRejected: "native_rejected",
  closed: "closed",
}

/** 底层错误由具体绑定保留，可用于检查取消、超时或原生失败原因。 */
scalar NativeCause;

model OperationError {
  /** 未分类错误省略 code。诊断文本须排除凭据及恢复材料。 */
  code?: ErrorCode;

  reason?: string;
  message: string;
  cause?: NativeCause;
}

model OpenFailure extends OperationError {
  released?: boolean;
  recoveryMaterialMissing?: boolean;
}
