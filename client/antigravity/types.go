package antigravity

import (
	"bytes"
	"encoding/json"
	"errors"
	"strconv"
	"sync/atomic"
)

var (
	ErrClosed               = errors.New("antigravity: client closed")
	ErrDisconnected         = errors.New("antigravity: peer disconnected")
	ErrProtocol             = errors.New("antigravity: invalid ACP message")
	ErrFrameTooLarge        = errors.New("antigravity: ACP frame exceeds byte limit")
	ErrInboundOverflow      = errors.New("antigravity: inbound ACP backlog exceeds limit")
	ErrTooManyCalls         = errors.New("antigravity: too many outstanding calls")
	ErrPromptWithdrawn      = errors.New("antigravity: prompt withdrawn before write")
	ErrCancelOutcomeUnknown = errors.New("antigravity: cancellation write outcome unknown")
	ErrSessionAlreadyOpened = errors.New("antigravity: connection already used to open a session")
	ErrInteractionResolved  = errors.New("antigravity: interaction already resolved")
	ErrAnswerWithdrawn      = errors.New("antigravity: answer withdrawn before write")
	ErrProcess              = errors.New("antigravity: ACP subprocess failed")
)

// Response reports whether the request was written and retains the original
// JSON-RPC frame without the framing delimiter.
type Response struct {
	Sent bool            `json:"-"`
	Raw  json.RawMessage `json:"-"`
	Meta json.RawMessage `json:"_meta,omitempty"`
}

// RPCError preserves a peer rejection, including its original response frame.
// Message and Data are peer-controlled and may contain sensitive values.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
	Raw     json.RawMessage `json:"-"`
}

func (e *RPCError) Error() string {
	return "antigravity: ACP request rejected (code " + strconv.Itoa(e.Code) + ")"
}

type Implementation struct {
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version"`
}

type InitializeResponse struct {
	Response
	ProtocolVersion   int               `json:"protocolVersion"`
	AgentCapabilities AgentCapabilities `json:"agentCapabilities"`
	AgentInfo         *Implementation   `json:"agentInfo"`
	AuthMethods       []AuthMethod      `json:"authMethods"`
}

type AuthMethod struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Type        string          `json:"type"`
	Meta        json.RawMessage `json:"_meta"`
}

type AgentCapabilities struct {
	LoadSession bool                    `json:"loadSession"`
	Session     SessionCapabilities     `json:"sessionCapabilities"`
	Prompt      PromptCapabilities      `json:"promptCapabilities"`
	MCP         MCPCapabilities         `json:"mcpCapabilities"`
	Auth        json.RawMessage         `json:"auth"`
	Meta        json.RawMessage         `json:"_meta"`
	Antigravity AntigravityCapabilities `json:"-"`
}

// SessionCapabilities contains the advertised capability objects. A nil
// field means the peer omitted it. The original frame also preserves nulls.
type SessionCapabilities struct {
	Resume                json.RawMessage `json:"resume"`
	Load                  json.RawMessage `json:"load"`
	List                  json.RawMessage `json:"list"`
	Close                 json.RawMessage `json:"close"`
	AdditionalDirectories json.RawMessage `json:"additionalDirectories"`
}

type PromptCapabilities struct {
	Image           bool `json:"image"`
	Audio           bool `json:"audio"`
	EmbeddedContext bool `json:"embeddedContext"`
}

type MCPCapabilities struct {
	HTTP bool `json:"http"`
	SSE  bool `json:"sse"`
}

type AntigravityCapabilities struct {
	Tier         bool `json:"tier"`
	SystemPrompt struct {
		Append bool `json:"append"`
	} `json:"systemPrompt"`
}

// SessionOptions configure a new, resumed, or loaded session.
type SessionOptions struct {
	Cwd                    string
	AdditionalDirectories  []string
	MCPServers             []MCPServer
	AdditionalSystemPrompt string
}

// MCPServer describes an ACP stdio, http, or sse server. Set Type to an
// empty string for stdio, or to the native transport name for http or sse.
type MCPServer struct {
	Name    string
	Type    string
	Command string
	Args    []string
	Env     []NameValue
	URL     string
	Headers []NameValue
}

type NameValue struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type SessionResponse struct {
	Response
	SessionID     string         `json:"sessionId"`
	Models        *ModelState    `json:"models"`
	Modes         *ModeState     `json:"modes"`
	ConfigOptions []ConfigOption `json:"configOptions"`
}

type ModelState struct {
	CurrentModelID  string  `json:"currentModelId"`
	AvailableModels []Model `json:"availableModels"`
}

type Model struct {
	ID          string `json:"modelId"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

type ModeState struct {
	CurrentModeID  string `json:"currentModeId"`
	AvailableModes []Mode `json:"availableModes"`
}

type Mode struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

type ConfigOption struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Description  string          `json:"description"`
	Category     string          `json:"category"`
	Type         string          `json:"type"`
	CurrentValue json.RawMessage `json:"currentValue"`
	Options      json.RawMessage `json:"options"`
}

type ConfigResponse struct {
	Response
	ConfigOptions []ConfigOption `json:"configOptions"`
}

type ListSessionsOptions struct {
	Cwd    string `json:"cwd,omitempty"`
	Cursor string `json:"cursor,omitempty"`
}

type ListSessionsResponse struct {
	Response
	Sessions   []SessionInfo `json:"sessions"`
	NextCursor string        `json:"nextCursor"`
}

type SessionInfo struct {
	SessionID             string   `json:"sessionId"`
	Cwd                   string   `json:"cwd"`
	Title                 string   `json:"title"`
	UpdatedAt             string   `json:"updatedAt"`
	AdditionalDirectories []string `json:"additionalDirectories"`
}

// ContentBlock holds native ACP content. Set Resource to a JSON text or blob
// resource for type "resource". Annotations and Meta retain optional ACP data.
type ContentBlock struct {
	Type        string          `json:"type"`
	Text        string          `json:"text,omitempty"`
	Data        string          `json:"data,omitempty"`
	MIMEType    string          `json:"mimeType,omitempty"`
	URI         string          `json:"uri,omitempty"`
	Name        string          `json:"name,omitempty"`
	Title       string          `json:"title,omitempty"`
	Description string          `json:"description,omitempty"`
	Size        *uint64         `json:"size,omitempty"`
	Resource    json.RawMessage `json:"resource,omitempty"`
	Annotations json.RawMessage `json:"annotations,omitempty"`
	Meta        json.RawMessage `json:"_meta,omitempty"`
}

type PromptOptions struct {
	// Write optionally allows withdrawal before the writer claims the prompt.
	// Use a fresh PromptWrite for each prompt.
	Write *PromptWrite
	// OnSent runs once in the Prompt caller's goroutine after a successful
	// frame write. It should return promptly so Prompt can return its result.
	OnSent func()
	// ObservationID delivers the prompt response through Receive, in wire order
	// with session updates. The ID is local and never sent to the peer.
	ObservationID string
}

const (
	promptUnclaimed uint32 = iota
	promptClaimed
	promptWithdrawn
)

// PromptWrite arbitrates between withdrawing a prompt and starting its write.
// Its zero value is ready to use.
type PromptWrite struct {
	state atomic.Uint32
}

// Withdraw reports whether the prompt was withdrawn before writing began.
func (w *PromptWrite) Withdraw() bool {
	return w.state.CompareAndSwap(promptUnclaimed, promptWithdrawn)
}

// Started reports whether the writer has claimed the prompt.
func (w *PromptWrite) Started() bool {
	return w.state.Load() == promptClaimed
}

// CancelWrite observes one cancellation notification's write admission.
// Its zero value is ready to use. Use a fresh value for each cancellation.
type CancelWrite struct {
	started atomic.Bool
}

// Started reports whether the writer claimed the cancellation notification,
// not whether its bytes were sent.
func (w *CancelWrite) Started() bool {
	return w.started.Load()
}

// PromptResponse reports native completion and whether the request was
// written. Inspect Sent even when Prompt returns an error.
type PromptResponse struct {
	Response
	StopReason string `json:"stopReason"`
	Usage      *Usage `json:"usage"`
}

func (r *PromptResponse) UnmarshalJSON(data []byte) error {
	var wire struct {
		StopReason string          `json:"stopReason"`
		Usage      json.RawMessage `json:"usage"`
		Meta       json.RawMessage `json:"_meta"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	r.StopReason = wire.StopReason
	r.Meta = wire.Meta
	r.Usage = nil
	raw := bytes.TrimSpace(wire.Usage)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil
	}
	var usage Usage
	if err := json.Unmarshal(raw, &usage); err != nil {
		// Usage is a native extension. A malformed optional count must not drop
		// the prompt terminal state.
		return nil //nolint:nilerr // The prompt terminal remains usable without the optional count.
	}
	r.Usage = &usage
	return nil
}

type Usage struct {
	InputTokens       uint64  `json:"inputTokens"`
	OutputTokens      uint64  `json:"outputTokens"`
	TotalTokens       uint64  `json:"totalTokens"`
	ThoughtTokens     *uint64 `json:"thoughtTokens"`
	CachedReadTokens  *uint64 `json:"cachedReadTokens"`
	CachedWriteTokens *uint64 `json:"cachedWriteTokens"`

	totalTokensPresent bool
}

// HasTotalTokens distinguishes an absent or null count from an explicit zero.
func (u Usage) HasTotalTokens() bool {
	return u.totalTokensPresent
}

func (u *Usage) UnmarshalJSON(data []byte) error {
	type usageJSON Usage
	var decoded usageJSON
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(data, &members); err != nil {
		return err
	}
	*u = Usage(decoded)
	raw, present := members["totalTokens"]
	u.totalTokensPresent = present && !bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
	return nil
}

// Event is a native notification or an answerable request from the peer.
// Raw contains the original JSON-RPC frame.
type Event struct {
	Raw         json.RawMessage
	Update      *SessionUpdate
	Permission  *PermissionRequest
	Elicitation *ElicitationRequest
	Prompt      *PromptCompletion
}

// SessionUpdate includes fields common to the update kinds. Raw holds the
// complete frame, and Payload holds the original params.update object.
type SessionUpdate struct {
	SessionID  string          `json:"-"`
	Kind       string          `json:"sessionUpdate"`
	Content    json.RawMessage `json:"content"`
	ToolCallID string          `json:"toolCallId"`
	Name       string          `json:"name"`
	Args       json.RawMessage `json:"args"`
	Status     string          `json:"status"`
	ToolKind   string          `json:"kind"`
	Title      string          `json:"title"`
	RawInput   json.RawMessage `json:"rawInput"`
	RawOutput  json.RawMessage `json:"rawOutput"`
	Meta       json.RawMessage `json:"_meta"`
	Payload    json.RawMessage `json:"-"`
	Raw        json.RawMessage `json:"-"`
}

// PromptCompletion is an observed response to a prompt with an ObservationID.
// The matching peer response proves Response.Sent even before the local write returns.
type PromptCompletion struct {
	ID       string
	Response PromptResponse
	Err      error
}
