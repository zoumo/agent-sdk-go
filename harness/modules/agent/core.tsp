import "./events.tsp";

namespace AgentSDK;

/**
 * 下列 interface 表示对活对象的操作。open、resume 和 events 返回调用权限，
 * 其类型分别是 Session 和 EventStream。相同的原生 sessionId 不能代替该权限。
 * 操作参数及回执均为逻辑值；等待、取消、文件访问和原生错误由语言绑定承载。
 */
interface Core {
  /** 首次成功后固定基础能力。重复调用返回同一能力快照的副本。 */
  start(): Capabilities | OperationError;

  /** 要求 Core 已启动。在确认新建主会话的原生身份后返回。 */
  open(options: OpenOptions): Session | OperationError;

  /** 定向恢复指定的原生主会话。历史记录不能作为当前附着的实时事件。 */
  resume(options: ResumeOptions): Session | OperationError;

  /** 仍有进行中的打开操作或存活的 Session 时拒绝。接纳停止后只释放一次资源，
   * 缓存清理结果，随后 Core 处于终态，包括释放失败的情况。 */
  stop(): void | OperationError;
}

/** 可选的两阶段恢复能力。返回的两个句柄绑定同一次附着。 */
interface ReplayCore {
  resumeWithReplay(options: ResumeOptions): { session: Session, reader: HistoryReader } | OperationError;
}

interface HistoryReader {
  source(): HistorySource;
  read(consume: HistoryConsumer): HistoryResult | OperationError;
}

interface HistoryConsumer {
  consume(record: HistoryRecord): void | OperationError;
}

model HistorySource {
  sessionId: NonEmptyString;
  scope: "all_retained_main_history" | "active_branch";
  native: JsonObject;
}

model HistoryResult {
  verification: NonEmptyString;
  meta?: JsonObject;
}

model HistoryFact<Type extends string, Payload> {
  nativeRecordId: NonEmptyString;
  nativeParentId?: NonEmptyString;
  itemId: NonEmptyString;
  time?: utcDateTime;
  native: JsonObject;
  meta?: JsonObject;
  type: Type;
  payload: Payload;
}

union HistoryRecord {
  userMessage: HistoryFact<EventName.UserMessage, MessagePayload>,
  agentMessage: HistoryFact<EventName.AgentMessage, MessagePayload>,
  agentThinking: HistoryFact<EventName.AgentThinking, MessagePayload>,
  toolCall: HistoryFact<EventName.ToolCall, ToolCallPayload>,
  toolResult: HistoryFact<EventName.ToolResult, ToolResultPayload>,
}

/** 句柄绑定一次附着、它的原生资源和交互权限。 */
interface Session {
  id(): NonEmptyString;
  capabilities(): Capabilities;
  effectiveFeatures(): EffectiveFeatures;

  /** 唯一消费者只能成功取流一次。显式关闭开始后拒绝新取流。 */
  events(): EventStream | OperationError;

  /** 先校验并复制整条输入，再尝试提交。可接受当前工作时尝试加入，
   * 否则交给原生端启动或调度。每个 Session 同时只接纳一次输入写入。 */
  startOrSteer(input: Input): InputReceipt | ReceiptFailure<FailedInputReceipt>;

  /** 使用当前附着、工作和未结算的原生请求校验回答，每个请求至多提交一次。 */
  answer(interaction: InteractionRef, answer: Answer):
    | InteractionReceipt
    | ReceiptFailure<FailedInteractionReceipt>;

  /** 向本 Session 已识别的目标提交中断。该调用没有跨适配器的配置参数。 */
  interrupt(): InterruptReceipt | ReceiptFailure<FailedInterruptReceipt>;

  /** 释放本附着的资源并拒绝新操作。重复调用返回同一清理结果。
   * 已取得的 reader 可以继续排空已接纳的事件。 */
  close(): void | OperationError;

  /** 异步终止信号。原生观察结束、资源清理完成并释放 Session 后就绪。 */
  done(): void;

  /** 读终止原因。done 就绪后结果稳定，正常终止返回 null。
   * 等待 done 之前读到 null 不能证明终止成功。 */
  err(): OperationError | null;
}

interface EventStream {
  /** 由一名消费者顺序等待。返回 void 表示正常排空。异常排空后重复读取返回
   * 稳定终止原因。单次等待取消只结束该次读取，不关闭流或中断工作。 */
  next(): Event | void | OperationError;
}

/** true 表示已声明支持。省略和 false 均表示不可用。有效快照只含以下键。 */
model Capabilities {
  textInput?: boolean;
  imageInput?: boolean;
  audioInput?: boolean;
  resourceInput?: boolean;
  resourceLinkInput?: boolean;
  permission?: boolean;
  form?: boolean;
  url?: boolean;
  processEnv?: boolean;
  shellEnv?: boolean;
  promptTrace?: boolean;
}

model Features {
  agentQuestions?: boolean = true;
  restrictLocalTools?: boolean = false;
}

/** 本次 Session 实际配置的映射。请求开启可以降级；显式关闭必须得到 false。 */
model EffectiveFeatures {
  agentQuestions: boolean;
  restrictLocalTools: boolean;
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

model OpenOptions {
  /** 主会话工作目录，必须是绝对路径。 */
  cwd: NonEmptyString;

  permissionPreset?: PermissionPreset = "fullAccess";

  /** 仅作用于 Session 自有的原生进程。 */
  processEnv?: Environment;

  /** 仅作用于该 Session 中受支持的命令执行环境。 */
  shellEnv?: Environment;

  /** 空字符串表示省略；附加在默认系统提示之后，不含 NUL。 */
  additionalSystemPrompt?: string;

  additionalDirs?: string[];
  features?: Features;

  /** 调用方已经合并的最终列表。恢复时调用方须重传。 */
  mcpServers?: MCPServer[];

  mcpFiles?: MCPFileSystem;
  config?: SessionConfig;
}

model ResumeOptions extends OpenOptions {
  sessionId: NonEmptyString;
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

alias AppliedInputResult =
  | "applied_current_work"
  | "applied_new_work"
  | "applied_best_effort";

alias InputResult = AppliedInputResult | "not_applied";

/** 已应用时 submission 标识该次提交。确定未应用时 submission 为空字符串，
 * 调用方保留输入。回执仅表达提交证据，执行进展另见实时事件。 */
union InputReceipt {
  applied: {
    submission: NonEmptyString,
    result: AppliedInputResult,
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

model InteractionReceipt {
  interaction: InteractionRef;
  acceptance: Acceptance;
}

model FailedInteractionReceipt {
  interaction?: InteractionRef;
  acceptance: Acceptance;
}

union InterruptReceipt {
  acknowledged: {
    target: NonEmptyString,
    result: "control_acknowledged",
  },
  noActiveWork: {
    target: "",
    result: "no_active_work",
  },
}

model FailedInterruptReceipt {
  target?: NonEmptyString;
  result?: "control_acknowledged" | "no_active_work";
}

/** 以下三个接口均是可选的 Session 能力。未提供时，调用方不得假定操作成功。 */
interface Injector {
  /** 只追加上下文，不要求模型响应。调用方自行与其他输入操作排序。 */
  inject(input: Input): InjectReceipt | ReceiptFailure<InjectReceipt>;
}

model InjectReceipt {
  acceptance: Acceptance;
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

interface Archiver {
  archive(): ActionReceipt | ReceiptFailure<ActionReceipt>;
  unarchive(): ActionReceipt | ReceiptFailure<ActionReceipt>;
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
