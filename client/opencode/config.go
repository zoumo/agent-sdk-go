package opencode

import (
	"context"
	"net/http"
	"regexp"

	"github.com/zoumo/agent-sdk-go/client/opencode/internal/wire"
)

type (
	SessionUpdateRequest    = wire.SessionUpdateJSONRequestBody
	PermissionCreateRequest = wire.SessionPermissionCreateJSONRequestBody
	PermissionRequest       = wire.PermissionRequest
	PermissionSource        = wire.PermissionSource
	InstructionEntry        = wire.InstructionEntryInfo
	MCPServer               = wire.McpServer
	MCPProtocol             = wire.McpProtocol
	MCPConfig               = wire.ExperimentalMcpAddJSONBody_Config
	MCPRemoteConfig         = wire.McpRemoteConfigEncoded
	MCPLocalConfig          = wire.McpLocalConfigEncoded
	MCPOAuth                = wire.McpRemoteConfigEncoded_Oauth
	MCPOAuthConfig          = wire.McpOAuthConfigEncoded
)

type PermissionDecision struct {
	ID     string           `json:"id"`
	Effect PermissionEffect `json:"effect"`
}

func (c *Client) UpdateSession(ctx context.Context, id string, req *SessionUpdateRequest) error {
	if !validID.MatchString(id) || req == nil || (req.Permissions != nil && *req.Permissions == nil) {
		return ErrRequest
	}
	return c.call(ctx, nil, func(ctx context.Context) (*http.Response, error) {
		return c.api.SessionUpdate(ctx, id, *req)
	})
}

// CreatePermission evaluates the action and may open a pending permission request.
func (c *Client) CreatePermission(ctx context.Context, id string, req *PermissionCreateRequest) (*PermissionDecision, error) {
	if !validID.MatchString(id) || req == nil || req.Action == "" || req.Resources == nil {
		return nil, ErrRequest
	}
	var res struct {
		Data PermissionDecision `json:"data"`
	}
	err := c.call(ctx, &res, func(ctx context.Context) (*http.Response, error) {
		return c.api.SessionPermissionCreate(ctx, id, *req)
	})
	if err != nil {
		return nil, err
	}
	if !validID.MatchString(res.Data.ID) || !res.Data.Effect.Valid() || (req.ID != nil && res.Data.ID != *req.ID) {
		return nil, ErrProtocol
	}
	return &res.Data, nil
}

func (c *Client) ListPermissions(ctx context.Context, id string) ([]PermissionRequest, error) {
	if !validID.MatchString(id) {
		return nil, ErrRequest
	}
	var res struct {
		Data []PermissionRequest `json:"data"`
	}
	err := c.call(ctx, &res, func(ctx context.Context) (*http.Response, error) {
		return c.api.SessionPermissionList(ctx, id)
	})
	if err != nil {
		return nil, err
	}
	if res.Data == nil {
		return nil, ErrProtocol
	}
	for _, p := range res.Data {
		if p.SessionID != id || !validID.MatchString(p.ID) || p.Action == "" || p.Resources == nil {
			return nil, ErrProtocol
		}
	}
	return res.Data, nil
}

var instructionKey = regexp.MustCompile("^[a-z0-9][a-z0-9._-]*$")

// PutInstruction replaces a persistent, keyed JSON value on the native session.
func (c *Client) PutInstruction(ctx context.Context, id, key string, value any) error {
	if !validID.MatchString(id) || !instructionKey.MatchString(key) {
		return ErrRequest
	}
	return c.call(ctx, nil, func(ctx context.Context) (*http.Response, error) {
		return c.api.ExperimentalSessionInstructionsEntryPut(ctx, id, key, wire.ExperimentalSessionInstructionsEntryPutJSONRequestBody{Value: value})
	})
}

func (c *Client) RemoveInstruction(ctx context.Context, id, key string) error {
	if !validID.MatchString(id) || !instructionKey.MatchString(key) {
		return ErrRequest
	}
	return c.call(ctx, nil, func(ctx context.Context) (*http.Response, error) {
		return c.api.ExperimentalSessionInstructionsEntryRemove(ctx, id, key)
	})
}

func (c *Client) ListInstructions(ctx context.Context, id string) ([]InstructionEntry, error) {
	if !validID.MatchString(id) {
		return nil, ErrRequest
	}
	var res struct {
		Data []InstructionEntry `json:"data"`
	}
	err := c.call(ctx, &res, func(ctx context.Context) (*http.Response, error) {
		return c.api.ExperimentalSessionInstructionsEntryList(ctx, id)
	})
	if err != nil {
		return nil, err
	}
	if res.Data == nil {
		return nil, ErrProtocol
	}
	for _, entry := range res.Data {
		if !instructionKey.MatchString(entry.Key) {
			return nil, ErrProtocol
		}
	}
	return res.Data, nil
}

var mcpName = regexp.MustCompile(`^[a-zA-Z0-9_-][a-zA-Z0-9_.-]*$`)

type locationQuery = struct {
	Directory *string `json:"directory"`
}

// AddMCP creates or replaces a location-wide registration. Set config with
// FromMcpRemoteConfigEncoded or FromMcpLocalConfigEncoded before calling.
func (c *Client) AddMCP(ctx context.Context, directory, name string, config *MCPConfig) error {
	if directory == "" || !mcpName.MatchString(name) || config == nil {
		return ErrRequest
	}
	raw, err := config.MarshalJSON()
	if err != nil || len(raw) == 0 || string(raw) == "null" {
		return ErrRequest
	}
	params := wire.ExperimentalMcpAddParams{Location: &locationQuery{Directory: &directory}}
	return c.call(ctx, nil, func(ctx context.Context) (*http.Response, error) {
		return c.api.ExperimentalMcpAdd(ctx, name, &params, wire.ExperimentalMcpAddJSONRequestBody{Config: *config})
	})
}

// RemoveMCP removes the current registration by name, regardless of its creator.
func (c *Client) RemoveMCP(ctx context.Context, directory, name string) error {
	if directory == "" || !mcpName.MatchString(name) {
		return ErrRequest
	}
	params := wire.ExperimentalMcpRemoveParams{Location: &locationQuery{Directory: &directory}}
	return c.call(ctx, nil, func(ctx context.Context) (*http.Response, error) {
		return c.api.ExperimentalMcpRemove(ctx, name, &params)
	})
}

func (c *Client) ListMCP(ctx context.Context, directory string) ([]MCPServer, error) {
	if directory == "" {
		return nil, ErrRequest
	}
	params := wire.McpListParams{Location: &locationQuery{Directory: &directory}}
	var res struct {
		Location LocationPublicRef `json:"location"`
		Data     []MCPServer       `json:"data"`
	}
	err := c.call(ctx, &res, func(ctx context.Context) (*http.Response, error) {
		return c.api.McpList(ctx, &params)
	})
	if err != nil {
		return nil, err
	}
	if res.Location.Directory != directory || res.Data == nil {
		return nil, ErrProtocol
	}
	for _, server := range res.Data {
		status, err := server.Status.AsMcpStatusConnected()
		if server.Name == "" || err != nil || status.Status == "" {
			return nil, ErrProtocol
		}
	}
	return res.Data, nil
}
