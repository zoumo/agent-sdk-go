package agentpi

import (
	"crypto/rand"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventenvelope"
	"github.com/zoumo/agent-sdk-go/client/pi"
	"github.com/zoumo/agent-sdk-go/internal/pirpc"
)

// project runs on the single native reader. Every receive gets one batch,
// including frames that only update adapter state.
func (s *session) project(native pi.Event, f *pirpc.Fields) ([]agent.Event, error) {
	var occurred time.Time
	var item string
	var nativeRequestID string
	var blockIndex int
	var payloads []agent.Payload
	var gap bool
	var projectionErr error
	switch {
	case native.Type == "extension_ui_request":
		payloads, item, nativeRequestID, gap, projectionErr = s.registerUI(native)
	case f == nil:
		gap = true
	default:
		switch native.Type {
		case "agent_start", "agent_settled":
			if native.Type == "agent_settled" {
				payloads = append(payloads, s.settleInteractions("", agent.ErrorReasonNativeRequestEnded, false, false)...)
			}
			var payload agent.StateUpdatePayload
			payload, projectionErr = s.changeState(native.Type == "agent_start", f.Aborted)
			if projectionErr == nil {
				payloads = append(payloads, payload)
			}
		case "agent_end", "turn_start", "turn_end", "queue_update", "thinking_level_changed",
			"entry_appended", "session_info_changed", "compaction_start", "auto_retry_start", "auto_retry_end",
			"summarization_retry_scheduled", "summarization_retry_attempt_start", "summarization_retry_finished",
			"tool_execution_update", "bash_execution_update":
			// Control and progress frames do not change the unified projection.
		case "compaction_end":
			if s.usage != nil && compactionSucceeded(f.Result) && s.usage.invalidate() {
				payloads = append(payloads, agent.UsageUpdatePayload{Context: &agent.ContextUsagePayload{
					State:      agent.ContextUsageUnknown,
					ObservedAt: time.Now().UTC(),
				}})
			}
		case "message_start":
			s.messageID = rand.Text()
		case "message_update":
			if f.Update.ContentIndex != nil {
				blockIndex = *f.Update.ContentIndex
			}
			switch f.Update.Type {
			case "text_delta", "thinking_delta":
				if s.messageID == "" || blockIndex < 0 || f.Update.Delta == nil {
					gap = true
					break
				}
				// Keep the existing block-zero projection when Pi omits the index.
				gap = f.Update.ContentIndex == nil
				if *f.Update.Delta == "" {
					break
				}
				item = blockID(s.messageID, blockIndex)
				content := textContent(*f.Update.Delta)
				if f.Update.Type == "text_delta" {
					payloads = append(payloads, agent.MessageChunk{MessageID: item, Content: content})
				} else {
					payloads = append(payloads, agent.ThinkingChunk{MessageID: item, Content: content})
				}
			case "start", "done", "error", "text_start", "text_end", "thinking_start", "thinking_end",
				"toolcall_start", "toolcall_delta", "toolcall_end":
				// Message completion and tool execution have their own frames.
			default:
				gap = true
			}
		case "message_end":
			item = s.messageID
			if item == "" {
				item = rand.Text()
			}
			s.messageID = ""
			if f.Message.Timestamp > 0 {
				occurred = time.UnixMilli(f.Message.Timestamp).UTC()
			}
			var complete bool
			payloads, complete = messagePayloads(f.Message.Role, item, f.Message.Content)
			gap = !complete
			if f.Message.Role == "assistant" {
				s.stopReason = f.Message.StopReason
				s.runError = nil
				if s.stopReason == "error" {
					message := f.Message.ErrorMessage
					if message == "" {
						message = "Pi reported an assistant error"
					}
					s.runError = &agent.ObservedError{Message: message}
					payloads = append(payloads, agent.SessionErrorPayload{Message: message, Reason: "assistant_error"})
				}
			}
		case "extension_error":
			gap = true
			if !s.core.config.EnableInject {
				break
			}
			var failure struct {
				Path  string `json:"extensionPath"`
				Event string `json:"event"`
			}
			if json.Unmarshal(native.Raw, &failure) != nil {
				break
			}
			switch {
			case failure.Path == "command:"+sessionInjectCommand:
				payloads = append(payloads, agent.SessionErrorPayload{
					Reason: "pi_inject_extension_failed", Message: "Pi reported an error in the injection command",
				})
			case failure.Event == "send_message":
				// Runtime errors omit the command and cannot be tied to an Inject receipt.
				payloads = append(payloads, agent.SessionErrorPayload{
					Reason: "pi_extension_send_message_failed", Message: "Pi failed to append an extension message",
				})
			}
		case "tool_execution_start", "tool_execution_end":
			if native.Type == "tool_execution_end" {
				payloads = append(payloads, s.toolInteractionClosure(f.ToolCallID, f.ToolName, f.Result, f.IsError, f.DurationMs)...)
			}
			kind, provider, known := piToolIdentity(f.ToolName)
			if !known || f.ToolCallID == "" {
				gap = true
				break
			}
			item = f.ToolCallID
			switch {
			case native.Type == "tool_execution_start" && f.Args != nil:
				payloads = append(payloads, agent.ToolCallPayload{ToolCallID: item, Kind: kind, ToolName: f.ToolName, Provider: provider, RawInput: f.Args, Status: "in_progress"})
			case native.Type == "tool_execution_end" && f.Result != nil:
				var raw any = f.Result
				status := "completed"
				if f.IsError {
					status = "failed"
				}
				payloads = append(payloads, agent.ToolResultPayload{ToolCallID: item, Kind: kind, ToolName: f.ToolName, Provider: provider, RawOutput: &raw, DurationMs: f.DurationMs, Status: status})
			default:
				gap = true
			}
		default:
			gap = true
		}
	}
	nativeMeta := func() map[string]any {
		piMeta := map[string]any{"nativeType": native.Type}
		switch native.Type {
		case "message_update":
			if f != nil && blockIndex >= 0 {
				piMeta["blockIndex"] = blockIndex
			}
		case "tool_execution_start", "tool_execution_end", "extension_ui_request":
			if item != "" {
				piMeta["toolCallId"] = item
			}
		}
		if nativeRequestID != "" {
			piMeta["nativeRequestId"] = nativeRequestID
		}
		return map[string]any{"pi": piMeta}
	}
	events := make([]agent.Event, 0, len(payloads))
	for _, payload := range payloads {
		var payloadItem string
		switch payload.(type) {
		case agent.UserMessage, agent.AgentMessage, agent.AgentThinking, agent.ToolCallPayload, agent.ToolResultPayload:
			payloadItem = rand.Text()
		}
		event, err := s.nativeEvents.Event(payloadItem, payload, occurred, nativeMeta())
		if err != nil {
			if projectionErr == nil {
				projectionErr = err
			}
			continue
		}
		events = append(events, event)
	}
	if gap || projectionErr != nil {
		// An out-of-range message timestamp may itself have caused validation
		// to fail. The original object still has a valid receive envelope.
		if occurred.Year() > 9999 {
			occurred = time.Time{}
		}
		events = append(events, eventenvelope.NativeGap(occurred, nativeMeta()))
	}
	events, err := s.nativeEvents.Batch(native.Raw, events)
	if err != nil {
		return nil, err
	}
	if len(events) == 1 && events[0].Type() == agent.EventSessionNativeEvent && events[0].Meta == nil {
		// Keep the native type coordinate on consumed frames.
		events[0].Meta = nativeMeta()
	}
	return events, projectionErr
}

func compactionSucceeded(result json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(result))
	return trimmed != "" && trimmed != "null"
}

// Pi uses these names to classify MCP tools when filtering its tool set.
func isMCPTool(name string) bool {
	return strings.HasPrefix(name, "mcp__") || name == "list_mcp_resources" ||
		name == "list_mcp_resource_templates" || name == "read_mcp_resource"
}

func (s *session) changeState(running, aborted bool) (agent.StateUpdatePayload, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.state
	if previous == "" {
		previous = agent.StateUnknown
	}
	next := agent.StateIdle
	var reason string
	var observedError *agent.ObservedError
	if running {
		if err := s.submission.agentStarted(); err != nil {
			return agent.StateUpdatePayload{}, err
		}
		next = agent.StateRunning
		s.stopReason = ""
		s.runError = nil
	} else {
		s.submission.agentSettled()
		reason, observedError = s.stopReason, s.runError
		if aborted {
			reason = "aborted"
		}
		s.stopReason = ""
		s.runError = nil
	}
	s.state = next
	return agent.StateUpdatePayload{SessionStatus: s.background.Snapshot(next), PreviousState: previous, StopReason: reason, Error: observedError}, nil
}

func textContent(text string) []agent.ContentBlock {
	return []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: text}}}
}

func blockID(id string, index int) string { return id + ":" + strconv.Itoa(index) }

func messagePayloads(role, id string, raw json.RawMessage) ([]agent.Payload, bool) {
	if role != "assistant" && role != "user" {
		return nil, false
	}
	var scalar string
	if len(raw) > 0 && raw[0] == '"' && json.Unmarshal(raw, &scalar) == nil && role == "user" {
		return []agent.Payload{agent.UserMessage{MessageID: id, Content: textContent(scalar)}}, true
	}
	var blocks []json.RawMessage
	if json.Unmarshal(raw, &blocks) != nil || blocks == nil {
		return nil, false
	}
	complete := true
	var result []agent.Payload
	var userContent []agent.ContentBlock
	for i, rawBlock := range blocks {
		var b struct {
			Type     string  `json:"type"`
			Text     *string `json:"text"`
			Thinking *string `json:"thinking"`
			Data     string  `json:"data"`
			MIMEType string  `json:"mimeType"`
		}
		if json.Unmarshal(rawBlock, &b) != nil {
			complete = false
			continue
		}
		switch {
		case role == "assistant" && b.Type == "thinking" && b.Thinking != nil:
			result = append(result, agent.AgentThinking{MessageID: blockID(id, i), Content: textContent(*b.Thinking)})
		case role == "assistant" && b.Type == "text" && b.Text != nil:
			result = append(result, agent.AgentMessage{MessageID: blockID(id, i), Content: textContent(*b.Text)})
		case role == "user" && b.Type == "text" && b.Text != nil:
			userContent = append(userContent, textContent(*b.Text)...)
		case role == "user" && b.Type == "image":
			block := agent.ContentBlock{Image: &agent.ContentBlockImage{MIMEType: b.MIMEType, Data: b.Data}}
			if block.Validate() != nil {
				complete = false
				continue
			}
			userContent = append(userContent, block)
		default:
			complete = false
		}
	}
	if len(userContent) != 0 {
		result = append(result, agent.UserMessage{MessageID: id, Content: userContent})
	}
	return result, complete
}

func piToolIdentity(name string) (agent.ToolKind, agent.ToolProvider, bool) {
	if isMCPTool(name) {
		return agent.ToolKindOther, agent.ToolProviderMCP, true
	}
	kind, known := toolKind(name)
	return kind, agent.ToolProviderAgent, known
}

// Pi's built-in tool names have known actions. Extension and MCP tools
// require positive provider evidence for unified tool identity.
func toolKind(name string) (agent.ToolKind, bool) {
	switch name {
	case "read", "ls":
		return agent.ToolKindRead, true
	case "bash", "powershell":
		return agent.ToolKindExecute, true
	case "write", "edit":
		return agent.ToolKindEdit, true
	case "find", "grep":
		return agent.ToolKindSearch, true
	case sdkQuestionTool:
		return agent.ToolKindOther, true
	default:
		return "", false
	}
}
