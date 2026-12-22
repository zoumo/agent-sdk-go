package agent

import (
	"encoding/json"
	"time"
)

type MessagePayload struct {
	MessageID string         `json:"messageId"`
	Content   []ContentBlock `json:"content"`
	Phase     string         `json:"phase,omitempty"`
}

type UserMessage MessagePayload

func (UserMessage) eventType() EventType { return EventUserMessage }

type AgentMessage MessagePayload

func (AgentMessage) eventType() EventType { return EventAgentMessage }

type AgentThinking MessagePayload

func (AgentThinking) eventType() EventType { return EventAgentThinking }

type MessageChunk MessagePayload

func (MessageChunk) eventType() EventType { return EventAgentMessageChunk }

type ThinkingChunk MessagePayload

func (ThinkingChunk) eventType() EventType { return EventAgentThinkingChunk }

type ToolOutput struct {
	Availability string      `json:"availability"`
	Completeness string      `json:"completeness"`
	Truncation   *Truncation `json:"truncation,omitempty"`
}

type Truncation struct {
	RetainedBytes int64  `json:"retainedBytes"`
	OmittedBytes  *int64 `json:"omittedBytes,omitempty"`
}

// ToolCallPayload records an observed provider-native tool call. ToolName and
// Provider form the required identity; Kind is a required action category.
// Status is a native-specific lifecycle projection.
//
//nolint:recvcheck // JSON decoding mutates payloads; reads and encoding accept values.
type ToolCallPayload struct {
	ToolCallID          string         `json:"toolCallId"`
	Kind                ToolKind       `json:"kind"`
	ToolName            string         `json:"toolName"`
	Provider            ToolProvider   `json:"provider"`
	Title               string         `json:"title,omitempty"`
	Phase               string         `json:"phase,omitempty"`
	InputRepresentation string         `json:"inputRepresentation,omitempty"`
	RawInput            any            `json:"rawInput"`
	RawOutput           *any           `json:"rawOutput,omitempty"`
	Content             []ContentBlock `json:"content,omitempty"`
	ExitCode            *int32         `json:"exitCode,omitempty"`
	DurationMs          *float64       `json:"durationMs,omitempty"`
	Output              *ToolOutput    `json:"output,omitempty"`
	Status              string         `json:"status,omitempty"`
}

func (ToolCallPayload) eventType() EventType { return EventAgentToolCall }

func (p ToolCallPayload) MarshalJSON() ([]byte, error) {
	type payload ToolCallPayload
	return marshalToolContent(payload(p), p.Content)
}

func (p *ToolCallPayload) UnmarshalJSON(data []byte) error {
	if err := rejectJSONMembers(data, "name"); err != nil {
		return err
	}
	if err := requireJSONMemberPresence(data, "rawInput"); err != nil {
		return err
	}
	if err := requireJSONMembers(data, "toolCallId", "kind", "toolName", "provider"); err != nil {
		return err
	}
	type payload ToolCallPayload
	var decoded payload
	if err := decodeSingleJSON(data, &decoded); err != nil {
		return err
	}
	rawOutput, err := optionalDynamicJSONMember(data, "rawOutput")
	if err != nil {
		return err
	}
	decoded.RawOutput = rawOutput
	*p = ToolCallPayload(decoded)
	return nil
}

// ToolResultPayload records an observed provider-native tool result. Its
// provider and tool name must equal the call identity remembered by the adapter,
// and its kind must equal the call classification. The core validates this
// event independently rather than reconstructing missing fields from another
// event.
//
//nolint:recvcheck // JSON decoding mutates payloads; reads and encoding accept values.
type ToolResultPayload struct {
	ToolCallID          string         `json:"toolCallId"`
	Kind                ToolKind       `json:"kind"`
	ToolName            string         `json:"toolName"`
	Provider            ToolProvider   `json:"provider"`
	Title               string         `json:"title,omitempty"`
	Phase               string         `json:"phase,omitempty"`
	InputRepresentation string         `json:"inputRepresentation,omitempty"`
	RawInput            *any           `json:"rawInput,omitempty"`
	RawOutput           *any           `json:"rawOutput,omitempty"`
	Content             []ContentBlock `json:"content,omitempty"`
	ExitCode            *int32         `json:"exitCode,omitempty"`
	DurationMs          *float64       `json:"durationMs,omitempty"`
	Output              *ToolOutput    `json:"output,omitempty"`
	Status              string         `json:"status"`
}

func (ToolResultPayload) eventType() EventType { return EventAgentToolResult }

func (p ToolResultPayload) MarshalJSON() ([]byte, error) {
	type payload ToolResultPayload
	return marshalToolContent(payload(p), p.Content)
}

func (p *ToolResultPayload) UnmarshalJSON(data []byte) error {
	if err := rejectJSONMembers(data, "name"); err != nil {
		return err
	}
	if err := requireJSONMembers(data, "toolCallId", "kind", "toolName", "provider"); err != nil {
		return err
	}
	type payload ToolResultPayload
	var decoded payload
	if err := decodeSingleJSON(data, &decoded); err != nil {
		return err
	}
	rawInput, err := optionalDynamicJSONMember(data, "rawInput")
	if err != nil {
		return err
	}
	rawOutput, err := optionalDynamicJSONMember(data, "rawOutput")
	if err != nil {
		return err
	}
	decoded.RawInput = rawInput
	decoded.RawOutput = rawOutput
	*p = ToolResultPayload(decoded)
	return nil
}

// ToolChunkPayload is partial tool input. It intentionally carries only the
// call ID and content because a chunk may precede the complete tool identity.
type ToolChunkPayload struct {
	ToolCallID string         `json:"toolCallId"`
	Content    []ContentBlock `json:"content"`
}

func (ToolChunkPayload) eventType() EventType { return EventAgentToolCallChunk }

type SessionState string

const (
	StateIdle           SessionState = "idle"
	StateRunning        SessionState = "running"
	StateRequiresAction SessionState = "requires_action"
	StateUnknown        SessionState = "unknown"
)

type ObservedError struct {
	Code    any    `json:"code,omitempty"`
	Message string `json:"message"`
}

//nolint:recvcheck // JSON decoding mutates a payload; encoding accepts values.
type StateUpdatePayload struct {
	PreviousState SessionState `json:"previousState"`
	SessionStatus
	StopReason string         `json:"stopReason,omitempty"`
	Error      *ObservedError `json:"error,omitempty"`
}

func (StateUpdatePayload) eventType() EventType { return EventSessionStateUpdate }

type SessionErrorPayload struct {
	Message string `json:"message"`
	Reason  string `json:"reason,omitempty"`
}

func (SessionErrorPayload) eventType() EventType { return EventSessionError }

// NativeEventReason describes why a native event is published on its own.
type NativeEventReason string

const (
	NativeEventConsumed    NativeEventReason = "consumed"
	NativeEventUnsupported NativeEventReason = "unsupported"
	NativeEventExpanded    NativeEventReason = "expanded"
)

type NativeEventPayload struct {
	Reason NativeEventReason `json:"reason"`
}

func (NativeEventPayload) eventType() EventType { return EventSessionNativeEvent }

type InfoUpdatePayload struct {
	Title     *string    `json:"title,omitempty"`
	UpdatedAt *time.Time `json:"updatedAt,omitempty"`
}

func (InfoUpdatePayload) eventType() EventType { return EventSessionInfoUpdate }

type ConfigOptionValue struct {
	Value       string `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type ConfigOptionGroup struct {
	Group   string              `json:"group"`
	Name    string              `json:"name"`
	Options []ConfigOptionValue `json:"options"`
}

type ConfigOption struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Description  string `json:"description,omitempty"`
	Category     string `json:"category,omitempty"`
	Type         string `json:"type"`
	CurrentValue any    `json:"currentValue"`
	Options      any    `json:"options,omitempty"`
}

type ConfigOptionUpdatePayload struct {
	ConfigOptions []ConfigOption `json:"configOptions"`
}

func (ConfigOptionUpdatePayload) eventType() EventType {
	return EventSessionConfigOptionUpdate
}

type AvailableCommand struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type AvailableCommandsUpdatePayload struct {
	AvailableCommands []AvailableCommand `json:"availableCommands"`
}

func (AvailableCommandsUpdatePayload) eventType() EventType {
	return EventSessionCommandsUpdate
}

type UsageCost struct {
	Amount   json.Number `json:"amount"`
	Currency string      `json:"currency"`
}

type ContextUsageState string

const (
	ContextUsageAvailable ContextUsageState = "available"
	ContextUsageUnknown   ContextUsageState = "unknown"
)

type UsageCoverage string

const (
	UsageCoverageMain   UsageCoverage = "main"
	UsageCoverageTree   UsageCoverage = "tree"
	UsageCoverageNative UsageCoverage = "native"
)

type UsageScope string

const (
	UsageScopeSession    UsageScope = "session"
	UsageScopeAttachment UsageScope = "attachment"
)

// ContextUsagePayload is one native context observation. Unknown carries no
// reading and invalidates an earlier value.
type ContextUsagePayload struct {
	State        ContextUsageState `json:"state"`
	ObservedAt   time.Time         `json:"observedAt"`
	UsedTokens   *int64            `json:"usedTokens,omitempty"`
	WindowTokens *int64            `json:"windowTokens,omitempty"`
	UsedPercent  *float64          `json:"usedPercent,omitempty"`
	Model        *string           `json:"model,omitempty"`
}

// TurnUsagePayload is settled foreground work that can be attributed to one
// logical turn.
type TurnUsagePayload struct {
	TurnID           string        `json:"turnId"`
	TotalTokens      int64         `json:"totalTokens"`
	CacheReadTokens  *int64        `json:"cacheReadTokens,omitempty"`
	CacheWriteTokens *int64        `json:"cacheWriteTokens,omitempty"`
	Coverage         UsageCoverage `json:"coverage"`
}

// TotalsPayload is an absolute observation, never an event sum. It replaces
// the same scope and coverage rather than accumulating.
type TotalsPayload struct {
	Scope            UsageScope    `json:"scope"`
	Coverage         UsageCoverage `json:"coverage"`
	TotalTokens      *int64        `json:"totalTokens,omitempty"`
	CacheReadTokens  *int64        `json:"cacheReadTokens,omitempty"`
	CacheWriteTokens *int64        `json:"cacheWriteTokens,omitempty"`
	Cost             *UsageCost    `json:"cost,omitempty"`
}

// UsageUpdatePayload reports only the blocks that this event updates. An
// omitted block is unchanged, not cleared.
type UsageUpdatePayload struct {
	Context *ContextUsagePayload `json:"context,omitempty"`
	Turn    *TurnUsagePayload    `json:"turn,omitempty"`
	Totals  *TotalsPayload       `json:"totals,omitempty"`
}

func (UsageUpdatePayload) eventType() EventType { return EventSessionUsageUpdate }

type InteractionRequestedPayload struct {
	Interaction InteractionRef     `json:"interaction"`
	Request     InteractionRequest `json:"request"`
	Blocking    bool               `json:"blocking"`
}

func (InteractionRequestedPayload) eventType() EventType {
	return EventInteractionRequested
}

type InteractionClosedPayload struct {
	Interaction InteractionRef     `json:"interaction"`
	Outcome     InteractionOutcome `json:"outcome"`
	Reason      string             `json:"reason,omitempty"`
}

func (InteractionClosedPayload) eventType() EventType {
	return EventInteractionClosed
}

func marshalToolContent(value any, content []ContentBlock) ([]byte, error) {
	data, err := json.Marshal(value)
	if err != nil || content == nil {
		return data, err
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(data, &members); err != nil {
		return nil, err
	}
	members["content"], err = json.Marshal(content)
	if err != nil {
		return nil, err
	}
	return json.Marshal(members)
}
