package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/zoumo/agent-sdk-go/internal/antigravitycontrol"
)

// Initialize negotiates ACP v1 and returns the advertised capabilities.
func (c *Client) Initialize(ctx context.Context, info *Implementation) (InitializeResponse, error) {
	if nativeEvents, configured := antigravitycontrol.SessionObservationFromContext(ctx); configured {
		mode := observeBusiness
		if nativeEvents {
			mode = observeNative
		}
		c.transport.observation.Store(mode)
	}
	var response InitializeResponse
	if err := c.protocol.initialize(ctx, info, &response); err != nil {
		return response, err
	}
	// agy 1.5.20 sends both spellings. Prefer ACP camelCase when present.
	var fields struct {
		Result struct {
			Capabilities struct {
				LoadSession       *bool                `json:"loadSession"`
				LegacyLoadSession bool                 `json:"load_session"`
				Session           *SessionCapabilities `json:"sessionCapabilities"`
				LegacySession     SessionCapabilities  `json:"session_capabilities"`
			} `json:"agentCapabilities"`
		} `json:"result"`
	}
	if err := json.Unmarshal(response.Raw, &fields); err != nil {
		return response, ErrProtocol
	}
	wire := fields.Result.Capabilities
	if wire.LoadSession == nil {
		response.AgentCapabilities.LoadSession = wire.LegacyLoadSession
	}
	if wire.Session == nil {
		response.AgentCapabilities.Session = wire.LegacySession
	}
	if meta := response.AgentCapabilities.Meta; len(meta) > 0 {
		var extensions struct {
			Antigravity AntigravityCapabilities `json:"antigravity"`
		}
		if err := json.Unmarshal(meta, &extensions); err != nil {
			return response, ErrProtocol
		}
		response.AgentCapabilities.Antigravity = extensions.Antigravity
	}
	return response, nil
}

func (c *Client) Authenticate(ctx context.Context, methodID string) (Response, error) {
	var response Response
	err := c.protocol.call(ctx, "authenticate", struct {
		MethodID string `json:"methodId"`
	}{methodID}, &response, &response)
	return response, err
}

func (c *Client) NewSession(ctx context.Context, options SessionOptions) (SessionResponse, error) {
	return c.openSession(ctx, "session/new", "", options, nil)
}

func (c *Client) ResumeSession(ctx context.Context, id string, options SessionOptions) (SessionResponse, error) {
	if id == "" {
		return SessionResponse{}, errors.New("antigravity: missing session ID")
	}
	return c.openSession(ctx, "session/resume", id, options, nil)
}

const loadSessionMethod = "session/load"

// LoadSession opens the session and delivers replayed updates to [Client.Receive]
// in wire order. Consume updates promptly to limit memory used by the unbounded
// queue. [Client.LoadSessionHistory] separately limits the total bytes of
// retained message frames.
func (c *Client) LoadSession(ctx context.Context, id string, options SessionOptions) (SessionResponse, error) {
	if id == "" {
		return SessionResponse{}, errors.New("antigravity: missing session ID")
	}
	return c.openSession(ctx, loadSessionMethod, id, options, nil)
}

type sessionParams struct {
	SessionID             string         `json:"sessionId,omitempty"`
	Cwd                   string         `json:"cwd"`
	AdditionalDirectories []string       `json:"additionalDirectories,omitempty"`
	MCPServers            []any          `json:"mcpServers"`
	Meta                  map[string]any `json:"_meta,omitempty"`
}

func (c *Client) openSession(ctx context.Context, method, id string, options SessionOptions, load *loadObservation) (SessionResponse, error) {
	var response SessionResponse
	params, err := options.params(id)
	if err != nil {
		return response, err
	}
	c.sessionMu.Lock()
	defer c.sessionMu.Unlock()
	if c.sessionOpened {
		return response, ErrSessionAlreadyOpened
	}
	err = c.protocol.callWithLoad(ctx, method, &params, &response.Response, &response, load)
	var rejection *RPCError
	// After an ambiguous result, the process may already own a session.
	c.sessionOpened = response.Sent && !errors.As(err, &rejection)
	if err != nil {
		return response, err
	}
	if id != "" && response.SessionID == "" {
		response.SessionID = id
	}
	if response.SessionID == "" || (id != "" && response.SessionID != id) {
		return response, ErrProtocol
	}
	return response, nil
}

func (o SessionOptions) params(id string) (sessionParams, error) {
	if !validAbsoluteDir(o.Cwd) {
		return sessionParams{}, errors.New("antigravity: session cwd must be an absolute path")
	}
	for _, dir := range o.AdditionalDirectories {
		if !validAbsoluteDir(dir) {
			return sessionParams{}, errors.New("antigravity: additional directory must be an absolute path")
		}
	}
	params := sessionParams{
		SessionID: id, Cwd: o.Cwd, AdditionalDirectories: o.AdditionalDirectories,
		MCPServers: make([]any, 0, len(o.MCPServers)),
	}
	if prompt := o.AdditionalSystemPrompt; prompt != "" {
		if !utf8.ValidString(prompt) || strings.ContainsRune(prompt, 0) {
			return sessionParams{}, errors.New("antigravity: invalid additional system prompt")
		}
		params.Meta = map[string]any{"antigravity": map[string]any{
			"systemPrompt": map[string]string{"append": prompt},
		}}
	}
	for _, server := range o.MCPServers {
		switch server.Type {
		case "", "stdio":
			if server.Name == "" || server.Command == "" {
				return sessionParams{}, errors.New("antigravity: missing stdio MCP server name or command")
			}
			params.MCPServers = append(params.MCPServers, struct {
				Name    string      `json:"name"`
				Command string      `json:"command"`
				Args    []string    `json:"args"`
				Env     []NameValue `json:"env"`
			}{server.Name, server.Command, server.Args, server.Env})
		case "http", "sse":
			if server.Name == "" || server.URL == "" {
				return sessionParams{}, errors.New("antigravity: missing remote MCP server name or URL")
			}
			params.MCPServers = append(params.MCPServers, struct {
				Name    string      `json:"name"`
				Type    string      `json:"type"`
				URL     string      `json:"url"`
				Headers []NameValue `json:"headers"`
			}{server.Name, server.Type, server.URL, server.Headers})
		default:
			return sessionParams{}, errors.New("antigravity: unsupported MCP server transport")
		}
	}
	return params, nil
}

func validAbsoluteDir(value string) bool {
	return filepath.IsAbs(value) && utf8.ValidString(value) && !strings.ContainsRune(value, 0)
}

func (c *Client) ListSessions(ctx context.Context, options ListSessionsOptions) (ListSessionsResponse, error) {
	var response ListSessionsResponse
	err := c.protocol.call(ctx, "session/list", &options, &response.Response, &response)
	return response, err
}

// CloseSession releases the remote session. Close shuts down the connection.
func (c *Client) CloseSession(ctx context.Context, id string) (Response, error) {
	var response Response
	err := c.protocol.call(ctx, "session/close", struct {
		SessionID string `json:"sessionId"`
	}{id}, &response, &response)
	return response, err
}

const (
	setSessionModeMethod   = "session/set_mode"
	setSessionConfigMethod = "session/set_config_option"
)

func (c *Client) SetSessionMode(ctx context.Context, id, modeID string) (Response, error) {
	var response Response
	err := c.protocol.call(ctx, setSessionModeMethod, struct {
		SessionID string `json:"sessionId"`
		ModeID    string `json:"modeId"`
	}{id, modeID}, &response, &response)
	return response, err
}

// SetSessionConfigOption writes a native select option value.
func (c *Client) SetSessionConfigOption(ctx context.Context, id, configID, value string) (ConfigResponse, error) {
	var response ConfigResponse
	err := c.protocol.call(ctx, setSessionConfigMethod, struct {
		SessionID string `json:"sessionId"`
		ConfigID  string `json:"configId"`
		Value     string `json:"value"`
	}{id, configID, value}, &response.Response, &response)
	return response, err
}

// CancelSession writes session/cancel for the active work.
func (c *Client) CancelSession(ctx context.Context, id string) error {
	_, err := c.CancelSessionWithCompletion(ctx, id)
	return err
}

// CancelSessionWithCompletion writes session/cancel for the active work.
// When the caller context ends during a write, it returns ErrCancelOutcomeUnknown
// and a channel that yields the eventual write result once, then closes.
func (c *Client) CancelSessionWithCompletion(ctx context.Context, id string) (<-chan error, error) {
	return c.protocol.cancel(ctx, id)
}

// Prompt runs a turn or steers an active turn. The caller context controls
// admission until writing begins. Once writing begins, Prompt waits on the
// client's lifetime. CancelSession explicitly interrupts native work.
func (c *Client) Prompt(ctx context.Context, id string, blocks []ContentBlock, options PromptOptions) (PromptResponse, error) {
	if err := ctx.Err(); err != nil {
		return PromptResponse{}, err
	}
	return c.protocol.prompt(ctx, id, blocks, options)
}
