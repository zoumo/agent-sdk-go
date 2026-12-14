import "./values.tsp";

namespace AgentSDK;

/** Wire literals shared by the live union and event type filters. */
namespace EventName {
  alias UserMessage = "user.message";
  alias AgentMessage = "agent.message";
  alias AgentThinking = "agent.thinking";
  alias MessageChunk = "agent.message_chunk";
  alias ThinkingChunk = "agent.thinking_chunk";
  alias ToolCall = "agent.tool_call";
  alias ToolResult = "agent.tool_result";
  alias ToolCallChunk = "agent.tool_call_chunk";
  alias StateUpdate = "session.state_update";
  alias Error = "session.error";
  alias NativeEvent = "session.native_event";
  alias InfoUpdate = "session.info_update";
  alias ConfigOptionUpdate = "session.config_option_update";
  alias AvailableCommandsUpdate = "session.available_commands_update";
  alias UsageUpdate = "session.usage_update";
  alias InteractionRequested = "session.interaction_requested";
  alias InteractionClosed = "session.interaction_closed";
}

/** A host may use this closed set in an event type filter. */
union EventType {
  EventName.UserMessage,
  EventName.AgentMessage,
  EventName.AgentThinking,
  EventName.MessageChunk,
  EventName.ThinkingChunk,
  EventName.ToolCall,
  EventName.ToolResult,
  EventName.ToolCallChunk,
  EventName.StateUpdate,
  EventName.Error,
  EventName.NativeEvent,
  EventName.InfoUpdate,
  EventName.ConfigOptionUpdate,
  EventName.AvailableCommandsUpdate,
  EventName.UsageUpdate,
  EventName.InteractionRequested,
  EventName.InteractionClosed,
}

/** Each event in a Session's live stream fixes its type and payload. A host
 * can add its own fields to every branch by supplying an envelope model. */
union Event<Envelope extends {} = {}> {
  userMessage: ItemEvent<EventName.UserMessage, MessagePayload, Envelope>,
  agentMessage: ItemEvent<EventName.AgentMessage, MessagePayload, Envelope>,
  agentThinking: ItemEvent<EventName.AgentThinking, MessagePayload, Envelope>,
  messageChunk: ItemEvent<EventName.MessageChunk, MessagePayload, Envelope>,
  thinkingChunk: ItemEvent<EventName.ThinkingChunk, MessagePayload, Envelope>,
  toolCall: ItemEvent<EventName.ToolCall, ToolCallPayload, Envelope>,
  toolResult: ItemEvent<EventName.ToolResult, ToolResultPayload, Envelope>,
  toolCallChunk: ItemEvent<EventName.ToolCallChunk, ToolChunkPayload, Envelope>,
  stateUpdate: SessionEvent<EventName.StateUpdate, StateUpdate, Envelope>,
  error: SessionEvent<
    EventName.Error,
    {
      message: NonEmptyString,
      reason?: string,
    },
    Envelope
  >,
  nativeEvent: StandaloneNativeEvent<Envelope>,
  infoUpdate: SessionEvent<EventName.InfoUpdate, InfoUpdate, Envelope>,
  configOptionUpdate: SessionEvent<
    EventName.ConfigOptionUpdate,
    {
      configOptions: ConfigOption[],
    },
    Envelope
  >,
  availableCommandsUpdate: SessionEvent<
    EventName.AvailableCommandsUpdate,
    {
      availableCommands: AvailableCommand[],
    },
    Envelope
  >,
  usageUpdate: SessionEvent<EventName.UsageUpdate, UsageUpdate, Envelope>,
  interactionRequested: SessionEvent<
    EventName.InteractionRequested,
    {
      interaction: InteractionRef,
      request: InteractionRequest,
      blocking: boolean,
    },
    Envelope
  >,
  interactionClosed: SessionEvent<
    EventName.InteractionClosed,
    {
      interaction: InteractionRef,
      outcome: "answered" | "completed" | "cancelled" | "expired" | "failed",
      reason?: string,
    },
    Envelope
  >,
}

/** Available only on the stream of an explicit ReplaySession. */
union ReplayEvent {
  live: Event,
  history: ReplayContentEvent,
  completed: OmitProperties<SessionEvent<"session.replay_completed", ReplayCompletedPayload>, "native">,
}

model ReplaySource {
  nativeRecordId: NonEmptyString;
  nativeParentId?: NonEmptyString;
  native: JsonValue;
}

model ReplayEnvelope {
  replay: ReplaySource;
}

union ReplayContentEvent {
  userMessage: OmitProperties<ItemEvent<EventName.UserMessage, MessagePayload, ReplayEnvelope>, "native">,
  agentMessage: OmitProperties<ItemEvent<EventName.AgentMessage, MessagePayload, ReplayEnvelope>, "native">,
  agentThinking: OmitProperties<ItemEvent<EventName.AgentThinking, MessagePayload, ReplayEnvelope>, "native">,
  toolCall: OmitProperties<ItemEvent<EventName.ToolCall, ToolCallPayload, ReplayEnvelope>, "native">,
  toolResult: OmitProperties<ItemEvent<EventName.ToolResult, ToolResultPayload, ReplayEnvelope>, "native">,
}

model ReplayCompletedPayload {
  verification: NonEmptyString;
  meta?: JsonObject;
}

model WorkEvidence {
  /** inactive 关联实际撤销的中断目标，未撤销目标时可省略。 */
  id?: NonEmptyString;
  child?: boolean;
  status?: "active" | "inactive" | "terminal";
}

model NativeEvent {
  agentType: NonEmptyString;
  raw: JsonObject;
}

model NativeEventPayload {
  reason: "consumed" | "unsupported" | "expanded";
}

model StandaloneNativeEvent<Envelope extends {} = {}> {
  ...OmitProperties<SessionEvent<EventName.NativeEvent, NativeEventPayload, Envelope>, "work" | "native">;

  native: NativeEvent;
}

model SessionEvent<Type extends string, Payload, Envelope extends {} = {}> {
  ...Envelope;

  /** The event's UUID remains fixed through delivery and identifies only this observation. */
  @format("uuid")
  eventId: string;

  /** The confirmed native main Session ID, including on events about child work. */
  sessionId: NonEmptyString;

  work?: WorkEvidence;

  /** Native observation time when available, otherwise the adapter observation time. */
  time: utcDateTime;

  type: Type;
  payload: Payload;
  native?: NativeEvent;

  /**
   * Native coordinates are diagnostic evidence. A retained Codex Item may carry
   * codex.method (thread/resume or thread/turns/list). Exclude native frames,
   * credentials and recovery material.
   */
  _meta?: JsonObject;
}

model ItemEvent<
  Type extends string,
  Payload,
  Envelope extends {} = {}
> extends SessionEvent<Type, Payload, Envelope> {
  /** Opaque within (sessionId, type). Each chunk has its own itemId. */
  itemId: NonEmptyString;
}

model MessagePayload {
  messageId: NonEmptyString;

  @minItems(1)
  content: ContentBlock[];

  phase?: string;
}

enum ToolKind {
  read,
  edit,
  delete,
  move,
  search,
  execute,
  think,
  fetch,
  switchMode: "switch_mode",
  other,
}

/** A located MCP provider retains its entire nonempty server identifier. */
@pattern("^(agent|dynamic|mcp|mcp:[\\s\\S]+)$")
scalar ToolProvider extends string;

enum ToolStatus {
  pending,
  inProgress: "in_progress",
  completed,
  failed,
  declined,
  unknownStatus: "unknown",
}

model ToolFields {
  toolCallId: NonEmptyString;
  toolName: NonEmptyString;
  provider: ToolProvider;
  kind: ToolKind;
  title?: string;
  phase?: string;
  inputRepresentation?: string;

  /** Omission and explicit null carry different information. */
  rawOutput?: JsonValue;

  /** An observed empty list is emitted as []. */
  content?: ContentBlock[];

  exitCode?: int32;

  @minValue(0)
  durationMs?: float64;

  output?: ToolOutput;
}

model ToolCallPayload extends ToolFields {
  /** The member is required even when its observed value is null. */
  rawInput: JsonValue;

  status?: ToolStatus;
}

/** The result retains the original call's toolCallId, provider, toolName and kind. */
model ToolResultPayload extends ToolFields {
  /** Omission and explicit null carry different information. */
  rawInput?: JsonValue;

  status: ToolStatus;
}

model ToolChunkPayload {
  toolCallId: NonEmptyString;

  @minItems(1)
  content: ContentBlock[];
}

model ToolOutput {
  availability: "provided" | "unavailable";
  completeness: "retained" | "truncated" | "unknown";
  truncation?: {
    @minValue(0)
    retainedBytes: int64;

    @minValue(0)
    omittedBytes?: int64;
  };
}

enum SessionState {
  idle,
  running,
  requiresAction: "requires_action",
}

union ForegroundSessionState {
  SessionState,
  "unknown",
}

alias PreviousSessionState = ForegroundSessionState;

/** Opaque object issued by the live attachment. */
alias BackgroundCancel = JsonObject;

model BackgroundWorkFields {
  title: string;
  cancel?: BackgroundCancel;
}

union BackgroundWork {
  terminal: {
    ...BackgroundWorkFields;
    type: "terminal";
    terminalId: NonEmptyString;
  },
  toolCall: {
    ...BackgroundWorkFields;
    type: "tool_call";
    toolCallId: NonEmptyString;
  },
  subagent: {
    ...BackgroundWorkFields;
    type: "subagent";
    sessionId: NonEmptyString;
  },
}

model SessionStatus {
  state: ForegroundSessionState;
  background: BackgroundWork[];
}

model StateUpdate extends SessionStatus {
  /** "unknown" means the adapter could not establish the previous state. */
  previousState: PreviousSessionState;
  stopReason?: string;
  error?: {
    code?: string | numeric;
    message: string;
  };
}

/** At least one item of metadata changed. */
union InfoUpdate {
  titleChanged: {
    title: string,
    updatedAt?: utcDateTime,
  },
  timeOnly: {
    updatedAt: utcDateTime,
  },
}

model ConfigOptionDetails {
  id: NonEmptyString;
  name: NonEmptyString;
  category?: string;
  description?: string;
}

model ConfigOptionValue {
  value: string;
  name: string;
  description?: string;
}

model ConfigOptionGroup {
  group: NonEmptyString;
  name: NonEmptyString;
  options: ConfigOptionValue[];
}

union ConfigOption {
  booleanOption: {
    ...ConfigOptionDetails,
    type: "boolean",
    currentValue: boolean,
  },
  selectOption: {
    ...ConfigOptionDetails,
    type: "select",
    currentValue: string,
    options: ConfigOptionValue[] | ConfigOptionGroup[],
  },
}

model AvailableCommand {
  name: NonEmptyString;
  description: string;
}

/** At least one block is present. An omitted block is unchanged, not cleared.
 * `turn` and `totals` are absolute observations, never event deltas. */
model UsageUpdate {
  context?: ContextUsage;
  turn?: TurnUsage;
  totals?: TotalsUsage;
}

/** One native context observation. Unknown carries no reading and invalidates
 * an earlier value. Available requires usedTokens; an absent window is unknown,
 * not zero. */
model ContextUsage {
  state: "available" | "unknown";

  /** Time the adapter obtained the sample or confirmed invalidation. */
  observedAt: utcDateTime;

  @minValue(0)
  usedTokens?: int64;

  /** Present only when the native source reports a positive window. */
  @minValue(1)
  windowTokens?: int64;

  @minValue(0)
  @maxValue(100)
  usedPercent?: float64;

  `model`?: NonEmptyString;
}

enum UsageCoverage {
  /** Main loop only, excluding child agents. */
  main,

  /** The root loop and its child agents. */
  tree,

  /** Clear ownership under the backend's native child-agent accounting. */
  native,
}

/** Settled foreground work attributable to one logical turn. */
model TurnUsage {
  turnId: NonEmptyString;

  @minValue(0)
  totalTokens: int64;

  coverage: UsageCoverage;
}

/** An absolute observation, never an event sum. totalTokens and cost are
 * independent replacements; at least one is present. */
model TotalsUsage {
  scope: "session" | "attachment";
  coverage: UsageCoverage;

  @minValue(0)
  totalTokens?: int64;

  cost?: {
    @minValue(0)
    amount: numeric;
    currency: NonEmptyString;
  };
}
