package agentclaude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/dynamictools"
	"github.com/zoumo/agent-sdk-go/client/claude"
	claudetypes "github.com/zoumo/agent-sdk-go/client/claude/types"
)

const dynamicToolsServerName = "sdk_dynamic"

const dynamicToolsInitializeResult = `{"protocolVersion":"2025-11-25","capabilities":{"tools":{"listChanged":false}},"serverInfo":{"name":"sdk_dynamic","version":"1.0.0"}}`

type dynamicToolDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

type dynamicToolsServer struct {
	handlers map[string]func(context.Context, json.RawMessage) (string, error)
	manifest claudetypes.SDKMCPServerManifest
}

func configureDynamicTools(options *claude.Options, tools []agent.DynamicTool) error {
	if len(tools) == 0 {
		return nil
	}
	initialize := claudetypes.InitializeOptions{}
	if options.Initialize == nil {
		forward := true
		initialize.ForwardSubagentText = &forward
	} else {
		initialize = *options.Initialize
	}
	if _, exists := initialize.SDKMCPServerManifests[dynamicToolsServerName]; exists {
		return dynamicToolsServerConflict()
	}

	server := dynamicToolsServer{
		handlers: make(map[string]func(context.Context, json.RawMessage) (string, error), len(tools)),
	}
	definitions := make([]dynamicToolDefinition, 0, len(tools))
	for _, tool := range tools {
		definitions = append(definitions, dynamicToolDefinition{
			Name: tool.Name, Description: tool.Description, InputSchema: tool.InputSchema,
		})
		server.handlers[tool.Name] = tool.Handler
	}
	// Marshal copies the schema bytes into the attachment's fixed discovery result.
	list, err := json.Marshal(struct {
		Tools []dynamicToolDefinition `json:"tools"`
	}{Tools: definitions})
	if err != nil {
		return adapterError(agent.ErrorInvalidArgument, agent.ErrorReasonDynamicToolInvalid, "encode Claude dynamic tool definitions", err)
	}
	server.manifest = claudetypes.SDKMCPServerManifest{
		InitializeResult: json.RawMessage(dynamicToolsInitializeResult),
		ToolsListResult:  list,
	}
	manifests := make(map[string]claudetypes.SDKMCPServerManifest, len(initialize.SDKMCPServerManifests)+1)
	maps.Copy(manifests, initialize.SDKMCPServerManifests)
	manifests[dynamicToolsServerName] = server.manifest
	initialize.SDKMCPServerManifests = manifests
	options.Initialize = &initialize
	options.SDKMCPServers = []string{dynamicToolsServerName}
	options.HandleSDKMCP = server.reply
	return nil
}

func dynamicToolsServerConflict() error {
	return adapterError(agent.ErrorInvalidArgument, ErrorReasonDynamicToolsServerConflict, "Claude dynamic tools require the MCP server name sdk_dynamic", nil)
}

type dynamicToolRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type dynamicToolResponse struct {
	JSONRPC string               `json:"jsonrpc"`
	ID      json.RawMessage      `json:"id,omitempty"`
	Result  any                  `json:"result,omitempty"`
	Error   *dynamicToolRPCError `json:"error,omitempty"`
}

func (s dynamicToolsServer) reply(ctx context.Context, incoming claude.IncomingRequest) error {
	select {
	case <-ctx.Done():
		return nil
	default:
	}
	metadata, err := incoming.MCPRequest()
	if err != nil {
		return err
	}
	if metadata.ServerName != dynamicToolsServerName {
		return claude.ErrUnsupported
	}
	var request map[string]json.RawMessage
	if err := json.Unmarshal(metadata.Message, &request); err != nil {
		return err
	}
	var version, method string
	response := dynamicToolResponse{JSONRPC: "2.0", ID: request["id"]}
	if json.Unmarshal(request["jsonrpc"], &version) != nil || version != "2.0" ||
		json.Unmarshal(request["method"], &method) != nil || method == "" {
		if response.ID == nil {
			response.ID = json.RawMessage(`null`)
		}
		response.Error = &dynamicToolRPCError{Code: -32600, Message: "Invalid MCP request"}
	} else {
		response.Result, response.Error = s.result(ctx, method, response.ID, request["params"])
	}
	select {
	case <-ctx.Done():
		return nil
	default:
	}
	var wire bytes.Buffer
	encoder := json.NewEncoder(&wire)
	encoder.SetEscapeHTML(false) // ReplyMCP validates the original ID lexeme.
	if err := encoder.Encode(response); err != nil {
		return err
	}
	err = incoming.ReplyMCP(ctx, wire.Bytes())
	if ctx.Err() != nil && !errors.Is(err, claude.ErrUnknownOutcome) &&
		(errors.Is(err, context.Canceled) || errors.Is(err, claude.ErrPermissionCancelled) || errors.Is(err, claude.ErrClosed)) {
		return nil
	}
	return err
}

func (s dynamicToolsServer) result(ctx context.Context, method string, id, params json.RawMessage) (any, *dynamicToolRPCError) {
	if id == nil {
		// Claude wraps MCP notifications in native controls that need an acknowledgement.
		return struct{}{}, nil
	}
	// The outer control handle and the inner JSON-RPC request ID are independent.
	// Only a request with a string or numeric ID can call a handler.
	if !strings.ContainsRune(`"-0123456789`, rune(id[0])) {
		return nil, &dynamicToolRPCError{Code: -32600, Message: "Invalid MCP request ID"}
	}
	switch method {
	case "initialize":
		return s.manifest.InitializeResult, nil
	case "ping", "notifications/initialized":
		return struct{}{}, nil
	case "tools/list":
		return s.manifest.ToolsListResult, nil
	case "tools/call":
		return s.call(ctx, params)
	default:
		return nil, &dynamicToolRPCError{Code: -32601, Message: "Unknown MCP method"}
	}
}

type dynamicToolContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func (s dynamicToolsServer) call(ctx context.Context, raw json.RawMessage) (any, *dynamicToolRPCError) {
	var params map[string]json.RawMessage
	var name string
	if json.Unmarshal(raw, &params) != nil || json.Unmarshal(params["name"], &name) != nil || name == "" {
		return nil, &dynamicToolRPCError{Code: -32602, Message: "Invalid tool call parameters"}
	}
	handler, found := s.handlers[name]
	if !found {
		return nil, &dynamicToolRPCError{Code: -32602, Message: "Unknown tool"}
	}
	args := params["arguments"]
	switch {
	case args == nil:
		args = json.RawMessage(`{}`)
	case args[0] != '{':
		return nil, &dynamicToolRPCError{Code: -32602, Message: "Tool arguments must be a JSON object"}
	}
	if ctx.Err() != nil {
		return nil, nil
	}
	text, failed := dynamictools.Call(ctx, args, handler)
	return struct {
		Content []dynamicToolContent `json:"content"`
		IsError bool                 `json:"isError"`
	}{
		Content: []dynamicToolContent{{Type: "text", Text: text}},
		IsError: failed,
	}, nil
}
