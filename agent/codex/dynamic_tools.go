package agentcodex

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/dynamictools"
	"github.com/zoumo/agent-sdk-go/client/codex"
	codextypes "github.com/zoumo/agent-sdk-go/client/codex/types"
)

const dynamicToolNamespace = "sdk_dynamic"

type dynamicToolHandler func(context.Context, json.RawMessage) (string, error)

func bindDynamicTools(tools []agent.DynamicTool) map[string]dynamicToolHandler {
	if len(tools) == 0 {
		return nil
	}
	bindings := make(map[string]dynamicToolHandler, len(tools))
	for _, tool := range tools {
		bindings[tool.Name] = tool.Handler
	}
	return bindings
}

func encodeDynamicTools(tools []agent.DynamicTool) codextypes.Optional[[]codextypes.DynamicToolSpec] {
	if len(tools) == 0 {
		return codextypes.Optional[[]codextypes.DynamicToolSpec]{}
	}
	functions := make([]codextypes.DynamicToolNamespaceTool, 0, len(tools))
	for _, tool := range tools {
		functions = append(functions, codextypes.DynamicToolNamespaceTool{
			Function: &codextypes.FunctionDynamicToolNamespaceTool{
				Type:        codextypes.FunctionDynamicToolNamespaceToolTypeFunction,
				Name:        tool.Name,
				Description: tool.Description,
				InputSchema: slices.Clone(tool.InputSchema),
			},
		})
	}
	return codextypes.Some([]codextypes.DynamicToolSpec{{
		Namespace: &codextypes.NamespaceDynamicToolSpec{
			Type:        codextypes.NamespaceDynamicToolSpecTypeNamespace,
			Name:        dynamicToolNamespace,
			Description: "Application-hosted tools",
			Tools:       functions,
		},
	}})
}

type dynamicToolCall struct {
	ThreadID  string          `json:"threadId"`
	TurnID    string          `json:"turnId"`
	CallID    string          `json:"callId"`
	Namespace string          `json:"namespace"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
}

type toolExecution struct {
	turn, call string
}

func (s *session) dispatchDynamicTool(received codex.Received, stop context.CancelCauseFunc) bool {
	request := received.Request
	if received.Kind != codex.ReceivedRequest || received.Origin != "live" || request == nil ||
		request.Method() != "item/tool/call" || !s.provider.experimentalAPI {
		return false
	}
	var call dynamicToolCall
	if json.Unmarshal(request.Params(), &call) != nil || call.Namespace != dynamicToolNamespace {
		return false
	}

	handle := request.Handle()
	ctx := request.Context()
	if ctx.Err() != nil {
		return true
	}
	// The native registry can deliver duplicates with the same answer handle.
	// Reserve execution before starting the worker, even while a reply is pending.
	if _, seen := s.dynamicCalls[handle]; seen {
		return true
	}
	if s.dynamicCalls == nil {
		s.dynamicCalls = make(map[codex.AnswerHandle]struct{})
	}
	s.dynamicCalls[handle] = struct{}{}
	var handler dynamicToolHandler
	switch {
	case call.ThreadID != s.ID() || call.ThreadID != received.Source.ThreadID:
		// Observation of a child thread does not bind the main thread's handlers.
	case call.CallID == "" || call.TurnID == "":
	default:
		handler = s.dynamicTools[call.Tool]
	}
	if handler != nil && s.recovery != nil {
		key := toolExecution{turn: call.TurnID, call: call.CallID}
		if s.executed == nil {
			s.executed = make(map[toolExecution]struct{})
		}
		if _, duplicate := s.executed[key]; duplicate {
			handler = nil
		}
		s.executed[key] = struct{}{}
	}
	go s.runDynamicTool(ctx, s.native, handle, call.Arguments, handler, stop)
	return true
}

func (s *session) runDynamicTool(
	ctx context.Context,
	native *codex.Session,
	handle codex.AnswerHandle,
	arguments json.RawMessage,
	handler dynamicToolHandler,
	stop context.CancelCauseFunc,
) {
	s.mu.Lock()
	stale := s.closed || s.native != native || s.disconnectedLocked()
	s.mu.Unlock()
	if stale || ctx.Err() != nil {
		return
	}
	success := false
	var output string
	switch {
	case handler == nil:
		output = "Tool is unavailable in this session."
	case len(arguments) == 0 || arguments[0] != '{':
		output = "Tool arguments must be a JSON object."
	default:
		var failed bool
		output, failed = dynamictools.Call(ctx, arguments, handler)
		success = !failed
	}
	if ctx.Err() != nil {
		return
	}
	response := struct {
		ContentItems []codextypes.InputTextDynamicToolCallOutputContentItem `json:"contentItems"`
		Success      bool                                                   `json:"success"`
	}{
		ContentItems: []codextypes.InputTextDynamicToolCallOutputContentItem{{
			Type: codextypes.InputTextDynamicToolCallOutputContentItemTypeInputText,
			Text: output,
		}},
		Success: success,
	}
	if err := handle.Answer(ctx, response); err != nil && ctx.Err() == nil {
		// A live handle after an answer error leaves the turn waiting. End the
		// attachment with the native error rather than retrying the handler.
		s.mu.Lock()
		if s.native == native && !s.disconnectedLocked() {
			stop(nativeOperationError("answer_dynamic_tool", err))
		}
		s.mu.Unlock()
	}
}
