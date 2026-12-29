package agentcodex

import (
	"bytes"
	"fmt"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/codex"
	codextypes "github.com/zoumo/agent-sdk-go/client/codex/types"
)

type unifiedToolItem struct {
	kind         agent.ToolKind
	name         string
	provider     agent.ToolProvider
	title        string
	callStatus   string
	resultStatus string
	rawInput     any
	rawOutput    *any
	truncated    bool
	content      []agent.ContentBlock
	exitCode     *int32
	durationMs   *float64
	meta         map[string]any
}

type toolIdentityKey struct {
	threadID string
	turnID   string
	itemID   string
}

type toolIdentity struct {
	kind     agent.ToolKind
	toolName string
	provider agent.ToolProvider
}

func (s *session) toolCall(
	received codex.Received,
	startedAtMs int64,
	item parsedThreadItem,
) ([]agent.Event, error) {
	tool := *item.tool
	if item.id == "" {
		return nil, invalidNativeEvent(received.Event.Method)
	}
	key := toolIdentityKey{threadID: received.Source.ThreadID, turnID: received.Source.TurnID, itemID: item.id}
	if received.Event.Method == "item/started" && item.nativeType == "commandExecution" &&
		key.threadID == s.id && key.itemID == received.Source.ItemID {
		if identity, known := s.overlap.commandIdentities[key]; known {
			tool.name = identity.toolName
		}
	}
	event, err := s.newEvent(
		received,
		received.Event.Method,
		item.id,
		agent.ToolCallPayload{
			ToolCallID: item.id,
			Kind:       tool.kind,
			ToolName:   tool.name,
			Provider:   tool.provider,
			Title:      tool.title,
			RawInput:   tool.rawInput,
			Content:    tool.content,
			ExitCode:   tool.exitCode,
			DurationMs: tool.durationMs,
			Status:     nonemptyToolStatus(tool.callStatus),
		},
		unixMilliOrNow(startedAtMs),
		tool.meta,
	)
	if err != nil {
		return nil, err
	}
	if (key.threadID != s.id || tool.kind != agent.ToolKindExecute) && !s.pendingCommand(key) {
		s.rememberToolIdentity(key, toolIdentity{kind: tool.kind, toolName: tool.name, provider: tool.provider})
	}
	return []agent.Event{event}, nil
}

func (s *session) toolResult(
	received codex.Received,
	completedAtMs int64,
	item parsedThreadItem,
) ([]agent.Event, error) {
	tool := *item.tool
	if item.id == "" {
		return nil, invalidNativeEvent(received.Event.Method)
	}
	key := toolIdentityKey{threadID: received.Source.ThreadID, turnID: received.Source.TurnID, itemID: item.id}
	identity, remembered := s.lookupToolIdentity(key)
	// A different native item type cannot borrow or consume a main-thread command identity.
	mainThread := key.threadID == s.id
	if mainThread && (identity.kind == agent.ToolKindExecute) != (tool.kind == agent.ToolKindExecute) {
		remembered = false
	}
	if mainThread && item.nativeType == "commandExecution" && key.itemID == received.Source.ItemID &&
		commandFinished(tool.resultStatus) && s.overlap.turns[key.turnID] {
		if command, carried := s.overlap.commandIdentities[key]; carried {
			identity, remembered = command, true
		}
	}
	if remembered {
		tool.kind = identity.kind
		tool.name = identity.toolName
		tool.provider = identity.provider
	}
	var rawInput *any
	if tool.rawInput != nil {
		value := tool.rawInput
		rawInput = &value
	}
	output := unavailableToolOutput()
	if tool.rawOutput != nil && *tool.rawOutput != nil {
		output = providedToolOutput()
	}
	event, err := s.newEvent(
		received,
		received.Event.Method,
		item.id,
		agent.ToolResultPayload{
			ToolCallID: item.id,
			Kind:       tool.kind,
			ToolName:   tool.name,
			Provider:   tool.provider,
			Title:      tool.title,
			RawInput:   rawInput,
			RawOutput:  tool.rawOutput,
			Content:    tool.content,
			ExitCode:   tool.exitCode,
			DurationMs: tool.durationMs,
			Output:     output,
			Status:     nonemptyToolStatus(tool.resultStatus),
		},
		unixMilliOrNow(completedAtMs),
		tool.meta,
	)
	if err != nil {
		return nil, err
	}
	if remembered && (!mainThread || tool.kind != agent.ToolKindExecute) {
		s.forgetToolIdentity(key)
	}
	return []agent.Event{event}, nil
}

func (s *session) rememberToolIdentity(key toolIdentityKey, identity toolIdentity) {
	if s.toolIdentities == nil {
		s.toolIdentities = make(map[toolIdentityKey]toolIdentity)
	}
	s.toolIdentities[key] = identity
}

func (s *session) lookupToolIdentity(key toolIdentityKey) (toolIdentity, bool) {
	identity, present := s.toolIdentities[key]
	return identity, present
}

func (s *session) forgetToolIdentity(key toolIdentityKey) {
	delete(s.toolIdentities, key)
}

func commandTool(item *codextypes.CommandExecutionThreadItem) unifiedToolItem {
	duration := optionalFloat(item.DurationMs)
	exitCode := optionalInt32(item.ExitCode)
	tool := unifiedToolItem{
		kind:         agent.ToolKindExecute,
		name:         commandToolName(item),
		provider:     agent.ToolProviderAgent,
		title:        item.Command,
		callStatus:   toolStatus(string(item.Status)),
		resultStatus: toolStatus(string(item.Status)),
		rawInput: map[string]any{
			"command": item.Command,
			"cwd":     item.Cwd,
		},
		exitCode:   exitCode,
		durationMs: duration,
		rawOutput:  optionalToolOutput(item.AggregatedOutput),
		truncated:  truncatedOutput(item.UnknownFields["truncated"]),
	}
	if value, present := item.AggregatedOutput.Get(); present {
		tool.content = []agent.ContentBlock{textBlock(value)}
	}
	return tool
}

func commandToolName(item *codextypes.CommandExecutionThreadItem) string {
	source, present := item.Source.Get()
	if present {
		switch source {
		case codextypes.CommandExecutionSourceUnifiedExecStartup:
			return "exec_command"
		case codextypes.CommandExecutionSourceUnifiedExecInteraction:
			return "write_stdin"
		}
	}
	return "commandExecution"
}

func fileChangeTool(item *codextypes.FileChangeThreadItem) unifiedToolItem {
	return unifiedToolItem{
		kind:         agent.ToolKindEdit,
		name:         "fileChange",
		provider:     agent.ToolProviderAgent,
		callStatus:   toolStatus(string(item.Status)),
		resultStatus: toolStatus(string(item.Status)),
		rawInput:     map[string]any{"changes": item.Changes},
	}
}

func functionTool(item *codextypes.FunctionCallOutputThreadItem) unifiedToolItem {
	return unifiedToolItem{
		kind:         agent.ToolKindOther,
		name:         flattenedToolName(item.Namespace, item.Name),
		provider:     agent.ToolProviderDynamic,
		callStatus:   "in_progress",
		resultStatus: "completed",
		rawOutput:    anyValuePointer(item.Output),
	}
}

func mcpTool(item *codextypes.MCPToolCallThreadItem) unifiedToolItem {
	tool := unifiedToolItem{
		kind:         agent.ToolKindOther,
		name:         item.Tool,
		provider:     mcpToolProvider(item.Server),
		title:        item.Tool,
		callStatus:   toolStatus(string(item.Status)),
		resultStatus: toolStatus(string(item.Status)),
		rawInput:     item.Arguments,
		durationMs:   optionalFloat(item.DurationMs),
		rawOutput:    optionalToolOutput(item.Result),
		truncated:    truncatedOutput(item.UnknownFields["truncated"]),
	}
	if itemError, present := item.Error.Get(); present {
		tool.rawOutput = anyValuePointer(itemError)
	}
	return tool
}

func dynamicTool(item *codextypes.DynamicToolCallThreadItem) unifiedToolItem {
	return unifiedToolItem{
		kind:         agent.ToolKindOther,
		name:         flattenedToolName(item.Namespace, item.Tool),
		provider:     agent.ToolProviderDynamic,
		title:        item.Tool,
		callStatus:   toolStatus(string(item.Status)),
		resultStatus: toolStatus(string(item.Status)),
		rawInput:     item.Arguments,
		durationMs:   optionalFloat(item.DurationMs),
		rawOutput:    optionalToolOutput(item.ContentItems),
		truncated:    truncatedOutput(item.UnknownFields["truncated"]),
	}
}

func collabTool(item *codextypes.CollabAgentToolCallThreadItem) unifiedToolItem {
	rawInput := map[string]any{
		"agentsStates":      item.AgentsStates,
		"receiverThreadIds": item.ReceiverThreadIDs,
		"senderThreadId":    item.SenderThreadID,
		"tool":              item.Tool,
	}
	if value, present := item.Model.Get(); present {
		rawInput["model"] = value
	}
	if value, present := item.Prompt.Get(); present {
		rawInput["prompt"] = value
	}
	if value, present := item.ReasoningEffort.Get(); present {
		rawInput["reasoningEffort"] = value
	}
	return unifiedToolItem{
		kind:         agent.ToolKindOther,
		name:         string(item.Tool),
		provider:     agent.ToolProviderAgent,
		callStatus:   toolStatus(string(item.Status)),
		resultStatus: toolStatus(string(item.Status)),
		rawInput:     rawInput,
		rawOutput:    anyValuePointer(item.AgentsStates),
		meta: map[string]any{
			"agentReceiverThreadIds": append([]string(nil), item.ReceiverThreadIDs...),
			"agentSenderThreadId":    item.SenderThreadID,
		},
	}
}

func webSearchTool(item *codextypes.WebSearchThreadItem) unifiedToolItem {
	rawInput := map[string]any{
		"query": item.Query,
	}
	if action, present := item.Action.Get(); present {
		rawInput["action"] = action
	}
	tool := unifiedToolItem{
		kind:         agent.ToolKindSearch,
		name:         "webSearch",
		provider:     agent.ToolProviderAgent,
		title:        item.Query,
		callStatus:   "in_progress",
		resultStatus: "completed",
		rawInput:     rawInput,
		rawOutput:    optionalToolOutput(item.Results),
	}
	return tool
}

func imageViewTool(item *codextypes.ImageViewThreadItem) unifiedToolItem {
	return unifiedToolItem{
		kind:         agent.ToolKindRead,
		name:         "view_image",
		provider:     agent.ToolProviderAgent,
		title:        item.Path,
		callStatus:   "in_progress",
		resultStatus: "completed",
		rawInput:     map[string]any{"path": item.Path},
	}
}

func sleepTool(item *codextypes.SleepThreadItem) unifiedToolItem {
	return unifiedToolItem{
		kind:         agent.ToolKindOther,
		name:         "sleep",
		provider:     agent.ToolProviderAgent,
		title:        fmt.Sprintf("Sleep for %dms", item.DurationMs),
		callStatus:   "in_progress",
		resultStatus: "completed",
		rawInput:     map[string]any{"durationMs": item.DurationMs},
	}
}

func imageGenerationTool(item *codextypes.ImageGenerationThreadItem) unifiedToolItem {
	title := "Generate image"
	rawInput := map[string]any{}
	if prompt, present := item.RevisedPrompt.Get(); present {
		title = prompt
		rawInput["revisedPrompt"] = prompt
	}
	if transparent, present := item.TransparentBackground.Get(); present {
		rawInput["transparentBackground"] = transparent
	}
	tool := unifiedToolItem{
		kind:         agent.ToolKindOther,
		name:         "imageGeneration",
		provider:     agent.ToolProviderAgent,
		title:        title,
		callStatus:   toolStatus(item.Status),
		resultStatus: toolStatus(item.Status),
		rawInput:     rawInput,
	}
	if failure, present := item.Failure.Get(); present {
		tool.rawOutput = anyValuePointer(failure)
	} else if result, present := item.Result.Get(); present && result != "" {
		tool.rawOutput = anyValuePointer(result)
	}
	return tool
}

func flattenedToolName(namespace codextypes.Optional[string], name string) string {
	if value, present := namespace.Get(); present && value != "" {
		return value + name
	}
	return name
}

func mcpToolProvider(server string) agent.ToolProvider {
	if server == "" {
		return agent.ToolProviderMCP
	}
	return agent.ToolProvider("mcp:" + server)
}

func optionalFloat(value codextypes.Optional[int64]) *float64 {
	converted, present := value.Get()
	if !present {
		return nil
	}
	result := float64(converted)
	return &result
}

func optionalInt32(value codextypes.Optional[int32]) *int32 {
	result, present := value.Get()
	if !present {
		return nil
	}
	return &result
}

func optionalToolOutput[T any](field codextypes.Optional[T]) *any {
	if value, present := field.Get(); present {
		return anyValuePointer(value)
	}
	if field.IsNull() {
		return anyValuePointer(nil)
	}
	return nil
}

func truncatedOutput(raw []byte) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("true"))
}

func anyValuePointer(value any) *any {
	return new(value)
}

func providedToolOutput() *agent.ToolOutput {
	return &agent.ToolOutput{
		Availability: "provided",
		Completeness: "retained",
	}
}

func unavailableToolOutput() *agent.ToolOutput {
	return &agent.ToolOutput{
		Availability: "unavailable",
		Completeness: "unknown",
	}
}

func nonemptyToolStatus(status string) string {
	if status == "" {
		return "unknown"
	}
	return status
}

func toolStatus(value string) string {
	switch value {
	case "inProgress":
		return "in_progress"
	case "completed", "failed", "declined":
		return value
	default:
		return "unknown"
	}
}
