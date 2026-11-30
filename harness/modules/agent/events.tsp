import "./values.tsp";

namespace AgentSDK;

/** A Session publishes one ordered stream of live events. Each branch fixes its type and payload. */
union Event {
  userMessage: ItemEvent<"user.message", MessagePayload>,
  agentMessage: ItemEvent<"agent.message", MessagePayload>,
  agentThinking: ItemEvent<"agent.thinking", MessagePayload>,
  messageChunk: ItemEvent<"agent.message_chunk", MessagePayload>,
  thinkingChunk: ItemEvent<"agent.thinking_chunk", MessagePayload>,
  toolCall: ItemEvent<"agent.tool_call", ToolCallPayload>,
  toolResult: ItemEvent<"agent.tool_result", ToolResultPayload>,
  toolCallChunk: ItemEvent<"agent.tool_call_chunk", ToolChunkPayload>,
  stateUpdate: SessionEvent<"session.state_update", StateUpdate>,
  error: SessionEvent<
    "session.error",
    {
      message: NonEmptyString,
      reason?: string,
    }
  >,
  unsupportedNativeEvent: SessionEvent<
    "session.unsupported_native_event",
    {
      agentType: NonEmptyString,
      raw: JsonObject,
    }
  >,
  infoUpdate: SessionEvent<"session.info_update", InfoUpdate>,
  configOptionUpdate: SessionEvent<
    "session.config_option_update",
    {
      configOptions: ConfigOption[],
    }
  >,
  availableCommandsUpdate: SessionEvent<
    "session.available_commands_update",
    {
      availableCommands: AvailableCommand[],
    }
  >,
  usageUpdate: SessionEvent<"session.usage_update", UsageUpdate>,
  interactionRequested: SessionEvent<
    "session.interaction_requested",
    {
      interaction: InteractionRef,
      request: InteractionRequest,
      blocking: boolean,
    }
  >,
  interactionClosed: SessionEvent<
    "session.interaction_closed",
    {
      interaction: InteractionRef,
      outcome: "answered" | "completed" | "cancelled" | "expired" | "failed",
      reason?: string,
    }
  >,
}

model SessionEvent<Type extends string, Payload> {
  /** The event's UUID remains fixed through delivery and identifies only this observation. */
  @format("uuid")
  eventId: string;

  /** The confirmed native main Session ID, including on events about child work. */
  sessionId: NonEmptyString;

  /** Native observation time when available, otherwise the adapter observation time. */
  time: utcDateTime;

  type: Type;
  payload: Payload;

  /** A session notification may carry a proven item association. */
  itemId?: NonEmptyString;

  /** Optional adapter diagnostics. Credentials and recovery material must be excluded. */
  _meta?: JsonObject;
}

model ItemEvent<Type extends string, Payload> extends SessionEvent<
  Type,
  Payload
> {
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
  id: NonEmptyString;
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

/** The result retains the original call's id, provider, toolName and kind. */
model ToolResultPayload extends ToolFields {
  /** Omission and explicit null carry different information. */
  rawInput?: JsonValue;

  status: ToolStatus;
}

model ToolChunkPayload {
  id: NonEmptyString;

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

model StateUpdate {
  /** Both state members are present. null denotes an unknown observation. */
  previousState: SessionState | null;

  state: SessionState | null;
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

model UsageUpdate {
  @minValue(0)
  used: int64;

  /** Zero is permitted when the provider does not report its context-window size. */
  @minValue(0)
  size: int64;

  cost?: {
    amount: numeric;
    currency: string;
  };
}
