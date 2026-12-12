namespace AgentSDK;

/** Extension fields preserve JSON values, including null and numeric precision. */
union JsonValue {
  null,
  boolean,
  numeric,
  string,
  JsonValue[],
  JsonObject,
}

model JsonObject is Record<JsonValue>;

@minLength(1)
scalar NonEmptyString extends string;

/** Standard Base64 with padding when required; the value contains only the data. */
@encode("base64")
scalar Base64Data extends bytes;

model Annotations {
  audience?: ("user" | "assistant")[];

  @minValue(0)
  @maxValue(1)
  priority?: float64;

  lastModified?: utcDateTime;
}

model ResourceIcon {
  @format("uri")
  src: NonEmptyString;

  mimeType?: NonEmptyString;
  sizes?: NonEmptyString[];
  theme?: "light" | "dark";
}

/** Each embedded resource carries exactly one of text and blob. */
union EmbeddedResource {
  text: {
    uri: NonEmptyString,
    mimeType?: NonEmptyString,
    text: string,
  },
  blob: {
    uri: NonEmptyString,
    mimeType?: NonEmptyString,
    blob: Base64Data,
  },
}

/** Each branch expresses the complete object for its type. Block order is significant. */
union ContentBlock {
  text: {
    type: "text",
    text: string,
    annotations?: Annotations,
  },
  image: {
    type: "image",
    data: Base64Data,
    mimeType: NonEmptyString,
    uri?: NonEmptyString,
    annotations?: Annotations,
  },
  audio: {
    type: "audio",
    data: Base64Data,
    mimeType: NonEmptyString,
    annotations?: Annotations,
  },
  resource: {
    type: "resource",
    resource: EmbeddedResource,
    annotations?: Annotations,
  },
  resourceLink: {
    type: "resource_link",
    uri: NonEmptyString,
    name: NonEmptyString,
    mimeType?: NonEmptyString,
    title?: string,
    description?: string,

    @minValue(0)
    size?: int64,

    icons?: ResourceIcon[],
    annotations?: Annotations,
  },
}

/** An opaque reference bound to one live request on one attachment.
 * A replacement attachment issues a fresh reference even for a reused native request ID. */
scalar InteractionRef extends NonEmptyString;

union PermissionOption {
  scoped: {
    optionId: NonEmptyString,
    name: NonEmptyString,
    kind: "allow" | "reject",
    scope: "once" | "turn" | "session" | "always",
  },
  cancel: {
    optionId: NonEmptyString,
    name: NonEmptyString,
    kind: "cancel",
  },

  /** Readers accept these older scope-free values, including an empty name. */
  historical: {
    optionId: NonEmptyString,
    name: string,
    kind: "allow_once" | "allow_always" | "reject_once" | "reject_always",
  },
}

model PermissionRequest {
  kind: "permission";
  toolCallId?: NonEmptyString;
  title?: string;
  content?: ContentBlock[];

  /** IDs are unique within this request. At most one option has kind cancel. */
  @minItems(1)
  options: PermissionOption[];
}

union InteractionRequest {
  permission: PermissionRequest,
  form: {
    kind: "form",
    message: NonEmptyString,
    requestedSchema: JsonObject,
  },
  url: {
    kind: "url",
    message: NonEmptyString,
    url: NonEmptyString,
  },
}

/** These are logical answer variants. The original request selects the kind. */
union Answer {
  permission: PermissionAnswer,
  form: FormAnswer,
  url: URLAnswer,
}

union PermissionAnswer {
  /** optionId must be one of the original request's options. */
  selected: {
    outcome: "selected",
    optionId: NonEmptyString,
  },

  cancelled: {
    outcome: "cancelled",
  },
}

union FormAnswer {
  accepted: {
    outcome: "accept",
    content: JsonObject,
  },
  declinedOrCancelled: {
    outcome: "decline" | "cancel",
  },
}

model URLAnswer {
  outcome: "accept" | "decline" | "cancel";
}
