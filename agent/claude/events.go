package agentclaude

import (
	"bytes"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventenvelope"
	"github.com/zoumo/agent-sdk-go/client/claude"
)

type claudeStreamFrame struct {
	Type         string          `json:"type"`
	ID           string          `json:"id"`
	Index        *int            `json:"index"`
	ContentBlock json.RawMessage `json:"content_block"`
	Delta        struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		Thinking    string `json:"thinking"`
		PartialJSON string `json:"partial_json"`
	} `json:"delta"`
	Message struct {
		ID    string `json:"id"`
		Model string `json:"model"`
	} `json:"message"`
}

type claudeCoordinateState uint8

const (
	coordinateMissing claudeCoordinateState = iota
	coordinateValid
	coordinateInvalid
)

var errNonTextToolResult = errors.New("claude tool result contains a non-text block")

func (s *session) convertReceived(received claude.Received) ([]agent.Event, error) {
	switch received.Kind {
	case claude.ReceivedNative:
		return s.convertEvent(received)
	case claude.ReceivedRequest:
		return s.convertRequest(received)
	case claude.ReceivedObservation:
		return s.observationGap(received)
	default:
		return nil, nil
	}
}

func (s *session) convertEvent(received claude.Received) ([]agent.Event, error) {
	event := received.Event
	if event == nil || event.IsReplay != nil && *event.IsReplay {
		return nil, nil
	}

	var (
		events []agent.Event
		err    error
	)
	switch {
	case event.Type == "system" && event.Subtype == "init":
		if event.System != nil {
			s.mu.Lock()
			s.injectSupported = supportsInject(event.System.ClaudeCodeVersion)
			s.mu.Unlock()
			if len(event.System.SlashCommands) != 0 {
				return s.initialCommandsEvent(*event)
			}
		}
		return nil, nil
	case event.Stream != nil:
		events, err = s.streamEvent(received)
	case event.Assistant != nil:
		events, err = s.assistantEvent(received)
	case event.Type == "user":
		events, err = s.userEvent(received)
	case event.Type == "system" && event.Subtype == "session_state_changed":
		events, err = s.stateEvent(received)
	case event.Type == "system" && event.Subtype == "commands_changed":
		events, err = s.commandsChangedEvent(received)
	case event.Type == "system" && event.Subtype == "elicitation_complete":
		events, err = s.completeElicitation(received)
	case event.Result != nil:
		events, err = s.resultEvent(received)
	case event.Cancel != nil:
		events, err = s.cancelInteraction(received)
	case protocolControlEvent(event):
		return nil, nil
	default:
		events, err = s.unsupportedNativeEvent(
			received,
			event.Type,
			event.Subtype,
			map[string]any{"eventType": event.Type, "eventSubtype": event.Subtype},
		)
	}
	if err != nil {
		return nil, err
	}
	if event.Error != nil && *event.Error != "" &&
		(event.Result == nil || !event.Result.IsError) {
		errorEvents, errorErr := s.envelopeErrorEvent(received)
		if errorErr != nil {
			return nil, errorErr
		}
		events = append(events, errorEvents...)
	}
	return events, nil
}

func protocolControlEvent(event *claude.Event) bool {
	return event.Response != nil
}

func (s *session) streamEvent(received claude.Received) ([]agent.Event, error) {
	var frame claudeStreamFrame
	if err := json.Unmarshal(received.Event.Stream.Event, &frame); err != nil {
		return s.gap(
			received,
			"stream_event_invalid",
			"Claude stream event cannot be decoded",
			nil,
		)
	}
	parent := claudeParent(received)
	switch frame.Type {
	case "message_start":
		response := frame.Message.ID
		if response == "" {
			response = frame.ID
		}
		if response == "" {
			return s.gap(
				received,
				"stream_response_identity_missing",
				"Claude message_start has no response identity",
				nil,
			)
		}
		if err := s.beginResponse(parent, response); err != nil {
			return nil, err
		}
		if parent == "" && frame.Message.Model != "" {
			s.usageModel = frame.Message.Model
		}
		return nil, nil
	case "content_block_start":
		if frame.Index == nil || *frame.Index < 0 {
			return s.gap(
				received,
				"stream_block_coordinate_missing",
				"Claude content_block_start has no valid block index",
				nil,
			)
		}
		if s.response(parent) == "" {
			return s.gap(
				received,
				"stream_response_missing",
				"Claude content block started before a response identity was observed",
				nil,
			)
		}
		var block struct {
			Type string `json:"type"`
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if len(frame.ContentBlock) != 0 {
			if err := json.Unmarshal(frame.ContentBlock, &block); err != nil {
				return s.gap(
					received,
					"stream_content_block_invalid",
					"Claude content block start cannot be decoded",
					nil,
				)
			}
		}
		if block.Type == "" {
			return s.gap(
				received,
				"stream_content_block_type_missing",
				"Claude content block start has no block type",
				nil,
			)
		}
		if err := s.noteBlockStart(
			parent,
			*frame.Index,
			block.Type,
			block.ID,
			block.Name,
		); err != nil {
			return nil, err
		}
		return nil, nil
	case "content_block_delta":
		return s.streamDelta(received, parent, &frame)
	case "content_block_stop":
		if frame.Index != nil && *frame.Index >= 0 {
			s.noteBlockStop(parent, *frame.Index)
		}
		return nil, nil
	case "message_delta", "message_stop":
		return nil, nil
	default:
		return s.unsupportedNativeEvent(
			received,
			frame.Type,
			"",
			map[string]any{"streamType": frame.Type},
		)
	}
}

func (s *session) streamDelta(
	received claude.Received,
	parent string,
	frame *claudeStreamFrame,
) ([]agent.Event, error) {
	if frame.Delta.Type == "signature_delta" {
		return nil, nil
	}
	response := s.response(parent)
	if frame.ID != "" && response != "" && frame.ID != response {
		return s.gap(
			received,
			"stream_response_identity_conflict",
			"Claude stream delta response identity conflicts with the active response",
			map[string]any{"eventResponseId": frame.ID, "activeResponseId": response},
		)
	}
	if response == "" {
		return s.gap(
			received,
			"stream_response_missing",
			"Claude content delta arrived before a response identity was observed",
			nil,
		)
	}
	if frame.Index == nil || *frame.Index < 0 {
		return s.gap(
			received,
			"stream_block_coordinate_missing",
			"Claude content delta has no valid block index",
			nil,
		)
	}
	key := claudeBlockKey{parent: parent, response: response, index: *frame.Index}
	var kind string
	switch frame.Delta.Type {
	case "thinking_delta":
		kind = "thinking"
	case "text_delta":
		kind = "text"
	case "input_json_delta":
		kind = "tool_use"
	default:
		return s.unsupportedNativeEvent(
			received,
			frame.Type,
			frame.Delta.Type,
			map[string]any{"deltaType": frame.Delta.Type},
		)
	}
	block, ok, err := s.deltaBlock(key, kind)
	if err != nil {
		return nil, err
	}
	if !ok {
		return s.gap(
			received,
			"stream_block_type_conflict",
			"Claude content delta does not match the started block type",
			map[string]any{"deltaType": frame.Delta.Type, "blockType": block.kind},
		)
	}
	if block.completed {
		return nil, nil
	}
	meta := key.meta()
	switch kind {
	case "text":
		event, eventErr := s.newEvent(
			received,
			key.itemID(),
			agent.MessageChunk{
				MessageID: key.itemID(),
				Content: []agent.ContentBlock{
					{Text: &agent.ContentBlockText{Text: frame.Delta.Text}},
				},
			},
			nativeEventTime(received.Raw),
			meta,
		)
		if eventErr != nil {
			return nil, eventErr
		}
		return []agent.Event{event}, nil
	case "thinking":
		event, eventErr := s.newEvent(
			received,
			key.itemID(),
			agent.ThinkingChunk{
				MessageID: key.itemID(),
				Content: []agent.ContentBlock{
					{Text: &agent.ContentBlockText{Text: frame.Delta.Thinking}},
				},
			},
			nativeEventTime(received.Raw),
			meta,
		)
		if eventErr != nil {
			return nil, eventErr
		}
		return []agent.Event{event}, nil
	default:
		if block.toolUseID == "" {
			return s.gap(
				received,
				"tool_chunk_identity_missing",
				"Claude tool input delta has no proven tool-use identity",
				meta,
			)
		}
		event, eventErr := s.newEvent(
			received,
			block.toolUseID,
			agent.ToolChunkPayload{
				ID: block.toolUseID,
				Content: []agent.ContentBlock{
					{Text: &agent.ContentBlockText{Text: frame.Delta.PartialJSON}},
				},
			},
			nativeEventTime(received.Raw),
			meta,
		)
		if eventErr != nil {
			return nil, eventErr
		}
		return []agent.Event{event}, nil
	}
}

func (s *session) assistantEvent(received claude.Received) ([]agent.Event, error) {
	message := received.Event.Assistant
	if message == nil {
		return s.gap(
			received,
			"invalid_assistant_event",
			"Claude assistant event has no message",
			nil,
		)
	}
	parent := claudeParent(received)
	response := message.ID
	if response == "" {
		response = s.response(parent)
	}
	if response != "" {
		if err := s.beginResponse(parent, response); err != nil {
			return nil, err
		}
	}
	if assistantAborted(received.Event.Raw) {
		return s.gap(
			received,
			"assistant_aborted",
			"Claude assistant frame was aborted and is not a complete message",
			map[string]any{"uuid": received.Event.UUID},
		)
	}
	if response == "" {
		return s.gap(
			received,
			"assistant_response_identity_missing",
			"Claude assistant message has no response identity",
			map[string]any{"uuid": received.Event.UUID},
		)
	}
	if parent == "" && message.Model != "" {
		s.usageModel = message.Model
	}

	blocks, err := assistantBlocks(message.Content)
	if err != nil {
		return s.gap(
			received,
			"assistant_content_invalid",
			"Claude assistant content cannot be decoded",
			nil,
		)
	}
	eventIndex, eventIndexState := assistantEventBlockIndex(received.Raw)
	visible := make([]map[string]json.RawMessage, 0, len(blocks))
	for _, block := range blocks {
		switch rawString(block, "type") {
		case "text", "thinking":
			visible = append(visible, block)
		}
	}

	var events []agent.Event
	for _, block := range blocks {
		kind, text, valid := visibleBlockText(block)
		if kind != "" {
			if !valid {
				extras := map[string]any{"blockType": kind}
				switch index, coordinate := blockCoordinate(block); coordinate {
				case coordinateValid:
					extras["blockIndex"] = index
				case coordinateMissing:
					extras["blockIndexAbsent"] = true
				case coordinateInvalid:
					extras["blockIndexInvalid"] = true
				}
				gapEvents, gapErr := s.gap(
					received,
					"assistant_block_content_invalid",
					"Claude assistant block content is missing or has the wrong type",
					extras,
				)
				if gapErr != nil {
					return nil, gapErr
				}
				events = append(events, gapEvents...)
				continue
			}
			key, coordinateErr := s.assistantBlockKey(
				parent,
				response,
				kind,
				block,
				len(visible),
				eventIndex,
				eventIndexState,
			)
			if coordinateErr != nil {
				gapEvents, gapErr := s.gap(
					received,
					"assistant_block_coordinate_missing",
					"Claude assistant block identity cannot be proven",
					map[string]any{"blockType": kind},
				)
				if gapErr != nil {
					return nil, gapErr
				}
				events = append(events, gapEvents...)
				continue
			}
			state, stateErr := s.trackedBlock(key, kind)
			if stateErr != nil {
				return nil, stateErr
			}
			if state.kind != kind {
				gapEvents, gapErr := s.gap(
					received,
					"assistant_block_type_conflict",
					"Claude assistant block type conflicts with streamed block state",
					map[string]any{"blockType": kind, "streamedType": state.kind},
				)
				if gapErr != nil {
					return nil, gapErr
				}
				events = append(events, gapEvents...)
				continue
			}
			if state.completed {
				if state.completedText != text {
					gapEvents, gapErr := s.gap(
						received,
						"assistant_block_reopened",
						"Claude assistant block changed after its complete content was delivered",
						map[string]any{"blockType": kind},
					)
					if gapErr != nil {
						return nil, gapErr
					}
					events = append(events, gapEvents...)
				}
				continue
			}
			if text == "" {
				state.completed = true
				state.completedText = text
				continue
			}
			var payload agent.Payload = agent.AgentMessage{
				MessageID: key.itemID(),
				Content: []agent.ContentBlock{
					{Text: &agent.ContentBlockText{Text: text}},
				},
			}
			if kind == "thinking" {
				payload = agent.AgentThinking{
					MessageID: key.itemID(),
					Content: []agent.ContentBlock{
						{Text: &agent.ContentBlockText{Text: text}},
					},
				}
			}
			event, eventErr := s.newEvent(
				received,
				key.itemID(),
				payload,
				nativeEventTime(received.Raw),
				key.meta(),
			)
			if eventErr != nil {
				return nil, eventErr
			}
			state.completed = true
			state.completedText = text
			events = append(events, event)
			continue
		}

		switch rawString(block, "type") {
		case "tool_use":
			toolEvents, toolErr := s.assistantToolUse(received, parent, response, block)
			if toolErr != nil {
				return nil, toolErr
			}
			events = append(events, toolEvents...)
		case "redacted_thinking":
			index, coordinate := blockCoordinate(block)
			if coordinate == coordinateValid {
				key := claudeBlockKey{parent: parent, response: response, index: index}
				state, stateErr := s.trackedBlock(key, "redacted_thinking")
				if stateErr != nil {
					return nil, stateErr
				}
				state.completed = true
			}
		default:
			blockType := rawString(block, "type")
			gapEvents, gapErr := s.unsupportedNativeEvent(
				received,
				received.Event.Type,
				blockType,
				map[string]any{"blockType": blockType},
			)
			if gapErr != nil {
				return nil, gapErr
			}
			events = append(events, gapEvents...)
		}
	}
	return events, nil
}

func (s *session) assistantBlockKey(
	parent string,
	response string,
	kind string,
	block map[string]json.RawMessage,
	visibleCount int,
	eventIndex int,
	eventIndexState claudeCoordinateState,
) (claudeBlockKey, error) {
	index, coordinate := blockCoordinate(block)
	switch coordinate {
	case coordinateInvalid:
		return claudeBlockKey{}, claudeProtocolError(ErrorReasonAssistantBlockCoordinateInvalid)
	case coordinateMissing:
		if visibleCount == 1 && eventIndexState == coordinateValid {
			index = eventIndex
			coordinate = coordinateValid
		}
	}
	if coordinate == coordinateMissing {
		if visibleCount != 1 {
			return claudeBlockKey{}, claudeProtocolError(ErrorReasonAssistantBlockCoordinateMissing)
		}
		unique, ok := s.uniqueBlock(parent, response, kind)
		if !ok {
			return claudeBlockKey{}, claudeProtocolError(ErrorReasonAssistantBlockCoordinateMissing)
		}
		index = unique
	}
	return claudeBlockKey{parent: parent, response: response, index: index}, nil
}

func (s *session) assistantToolUse(
	received claude.Received,
	parent string,
	response string,
	block map[string]json.RawMessage,
) ([]agent.Event, error) {
	toolID := rawString(block, "id")
	toolName := rawString(block, "name")
	if toolID == "" || toolName == "" {
		return s.gap(
			received,
			"tool_call_identity_missing",
			"Claude tool_use block has no tool identity",
			nil,
		)
	}
	if _, observed := s.toolCall(toolID); observed {
		return nil, nil
	}
	input, err := decodeJSON(block["input"])
	if err != nil {
		return s.gap(
			received,
			"tool_call_input_invalid",
			"Claude tool_use input cannot be decoded",
			map[string]any{"toolUseId": toolID},
		)
	}
	meta := map[string]any{"responseId": response, "toolUseId": toolID}
	if index, ok := s.blockIndexForTool(parent, response, toolID); ok {
		meta["blockIndex"] = index
	}
	identity := identifyClaudeTool(toolName)
	event, eventErr := s.newEvent(
		received,
		toolID,
		agent.ToolCallPayload{
			ID:       toolID,
			Kind:     identity.kind,
			ToolName: identity.toolName,
			Provider: identity.provider,
			RawInput: input,
		},
		nativeEventTime(received.Raw),
		meta,
	)
	if eventErr != nil {
		return nil, eventErr
	}
	if observeErr := s.observeToolCall(toolID, identity); observeErr != nil {
		return nil, observeErr
	}
	return []agent.Event{event}, nil
}

func (s *session) userEvent(received claude.Received) ([]agent.Event, error) {
	message := received.Event.User
	if message == nil {
		return s.gap(
			received,
			"invalid_user_event",
			"Claude user event has no message",
			nil,
		)
	}
	if message.Content.Text != nil {
		if len(message.Content.Blocks) != 0 {
			return s.gap(
				received,
				"user_message_content_ambiguous",
				"Claude user message contains both text and block content",
				nil,
			)
		}
		return s.userMessageEvent(
			received,
			message,
			[]agent.ContentBlock{
				{Text: &agent.ContentBlockText{Text: *message.Content.Text}},
			},
		)
	}
	if len(message.Content.Blocks) == 0 {
		return s.gap(
			received,
			"user_message_content_missing",
			"Claude user message has no content",
			nil,
		)
	}
	hasText := false
	hasToolResult := false
	for _, block := range message.Content.Blocks {
		switch block.Type {
		case "text":
			hasText = true
		case "tool_result":
			hasToolResult = true
		}
	}
	if hasText && hasToolResult {
		for index, block := range message.Content.Blocks {
			switch block.Type {
			case "text":
				if !validUserTextBlock(block.Text) {
					return s.gap(
						received,
						"user_text_block_missing",
						"Claude user text block cannot be decoded",
						map[string]any{"blockIndex": index},
					)
				}
			case "tool_result":
				if block.ToolResult == nil {
					return s.gap(
						received,
						"tool_result_block_missing",
						"Claude tool_result block cannot be decoded",
						map[string]any{"blockIndex": index},
					)
				}
				if block.ToolResult.ToolUseID == "" {
					return s.gap(
						received,
						"tool_result_identity_missing",
						"Claude tool_result block has no tool-use identity",
						map[string]any{"blockIndex": index},
					)
				}
				if _, _, err := toolResultContent(block.ToolResult.Content); err != nil && !errors.Is(err, errNonTextToolResult) {
					return s.toolResultContentGap(received, block.ToolResult.ToolUseID)
				}
			}
		}
		return s.unsupportedNativeEvent(
			received,
			received.Event.Type,
			"mixed_content",
			map[string]any{"blockCount": len(message.Content.Blocks)},
		)
	}

	var events []agent.Event
	var textContent []agent.ContentBlock
	flushText := func() error {
		if len(textContent) == 0 {
			return nil
		}
		messageEvents, err := s.userMessageEvent(
			received,
			message,
			textContent,
		)
		if err != nil {
			return err
		}
		events = append(events, messageEvents...)
		textContent = nil
		return nil
	}
	appendGap := func(reason, messageText string, extras map[string]any) error {
		if err := flushText(); err != nil {
			return err
		}
		gapEvents, gapErr := s.gap(received, reason, messageText, extras)
		if gapErr != nil {
			return gapErr
		}
		events = append(events, gapEvents...)
		return nil
	}

	for index, block := range message.Content.Blocks {
		switch block.Type {
		case "text":
			if !validUserTextBlock(block.Text) {
				if err := appendGap(
					"user_text_block_missing",
					"Claude user text block cannot be decoded",
					map[string]any{"blockIndex": index},
				); err != nil {
					return nil, err
				}
				continue
			}
			textContent = append(
				textContent,
				agent.ContentBlock{
					Text: &agent.ContentBlockText{Text: block.Text.Text},
				},
			)
		case "tool_result":
			if err := flushText(); err != nil {
				return nil, err
			}
			if block.ToolResult == nil {
				if err := appendGap(
					"tool_result_block_missing",
					"Claude tool_result block cannot be decoded",
					map[string]any{"blockIndex": index},
				); err != nil {
					return nil, err
				}
				continue
			}
			resultEvents, err := s.toolResultEvent(received, block.ToolResult)
			if err != nil {
				return nil, err
			}
			events = append(events, resultEvents...)
		default:
			if err := flushText(); err != nil {
				return nil, err
			}
			gapEvents, gapErr := s.unsupportedNativeEvent(
				received,
				received.Event.Type,
				block.Type,
				map[string]any{"blockType": block.Type, "blockIndex": index},
			)
			if gapErr != nil {
				return nil, gapErr
			}
			events = append(events, gapEvents...)
		}
	}
	if err := flushText(); err != nil {
		return nil, err
	}
	if len(events) == 0 {
		return s.gap(
			received,
			"user_message_content_missing",
			"Claude user message has no representable content",
			nil,
		)
	}
	return events, nil
}

func validUserTextBlock(block *claude.TextBlock) bool {
	if block == nil {
		return false
	}
	if len(block.Raw) == 0 {
		return true
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(block.Raw, &fields) != nil {
		return false
	}
	_, ok := visibleString(fields["text"])
	return ok
}

func (s *session) userMessageEvent(
	received claude.Received,
	message *claude.Message,
	content []agent.ContentBlock,
) ([]agent.Event, error) {
	messageID := claudeUserMessageID(received.Event, message)
	if messageID == "" {
		return s.gap(
			received,
			"user_message_identity_missing",
			"Claude user message has no stable native identity",
			nil,
		)
	}
	event, err := s.newEvent(
		received,
		messageID,
		agent.UserMessage{
			MessageID: messageID,
			Content:   content,
		},
		nativeEventTime(received.Raw),
		map[string]any{"blockCount": len(content)},
	)
	if err != nil {
		return nil, err
	}
	return []agent.Event{event}, nil
}

func claudeUserMessageID(event *claude.Event, message *claude.Message) string {
	if message != nil && message.ID != "" {
		return message.ID
	}
	if event == nil {
		return ""
	}
	if event.UserMessageUUID != nil && *event.UserMessageUUID != "" {
		return *event.UserMessageUUID
	}
	return event.UUID
}

func (s *session) observationGap(
	received claude.Received,
) ([]agent.Event, error) {
	observation := received.Observation
	if observation == nil {
		return s.gap(
			received,
			"native_observation_missing",
			"Claude relationship observation has no evidence",
			nil,
		)
	}
	if confirmedRelationship(observation.Reason) {
		return nil, nil
	}
	extras := map[string]any{
		"observationReason": observation.Reason,
		"evidence":          observation.Evidence,
		"source":            subagentIdentityMeta(observation.Source),
	}
	if observation.Parent != nil {
		extras["parent"] = subagentIdentityMeta(*observation.Parent)
	}
	return s.gap(
		received,
		"native_relationship_gap",
		"Claude relationship evidence cannot be represented as a unified normal event",
		extras,
	)
}

func confirmedRelationship(reason string) bool {
	return reason == "member-confirmed" || reason == "parent-confirmed"
}

func subagentIdentityMeta(identity claude.SubagentIdentity) map[string]any {
	meta := map[string]any{}
	if identity.AssociationID != "" {
		meta["associationId"] = identity.AssociationID
	}
	if identity.RunID != "" {
		meta["runId"] = identity.RunID
	}
	if identity.SessionID != "" {
		meta["sessionId"] = identity.SessionID
	}
	if identity.AgentID != "" {
		meta["agentId"] = identity.AgentID
	}
	if identity.TaskID != "" {
		meta["taskId"] = identity.TaskID
	}
	if identity.ToolUseID != "" {
		meta["toolUseId"] = identity.ToolUseID
	}
	return meta
}

func (s *session) toolResultEvent(
	received claude.Received,
	block *claude.ToolResultBlock,
) ([]agent.Event, error) {
	if block.ToolUseID == "" {
		return s.gap(
			received,
			"tool_result_identity_missing",
			"Claude tool_result block has no tool-use identity",
			nil,
		)
	}
	call, ok := s.toolCall(block.ToolUseID)
	if !ok {
		return s.gap(
			received,
			"tool_result_without_call",
			"Claude tool result has no previously observed tool call",
			map[string]any{"toolUseId": block.ToolUseID},
		)
	}
	content, provided, err := toolResultContent(block.Content)
	if err != nil {
		if errors.Is(err, errNonTextToolResult) {
			return s.unsupportedNativeEvent(
				received,
				received.Event.Type,
				"tool_result",
				map[string]any{"toolUseId": block.ToolUseID},
			)
		}
		return s.toolResultContentGap(received, block.ToolUseID)
	}
	var rawOutput any
	rawOutputPresent := false
	if len(received.Event.ToolUseResult) != 0 &&
		!bytes.Equal(bytes.TrimSpace(received.Event.ToolUseResult), []byte("null")) {
		rawOutput, err = decodeJSON(received.Event.ToolUseResult)
		if err != nil {
			return s.gap(
				received,
				"tool_result_output_invalid",
				"Claude tool_use_result cannot be decoded",
				map[string]any{"toolUseId": block.ToolUseID},
			)
		}
		rawOutputPresent = true
	} else if len(block.Content) != 0 &&
		!bytes.Equal(bytes.TrimSpace(block.Content), []byte("null")) {
		rawOutput, err = decodeJSON(block.Content)
		if err != nil {
			return s.gap(
				received,
				"tool_result_output_invalid",
				"Claude tool result content cannot be decoded",
				map[string]any{"toolUseId": block.ToolUseID},
			)
		}
		rawOutputPresent = true
	}
	status := "completed"
	if block.IsError {
		status = "failed"
	}
	output := &agent.ToolOutput{
		Availability: "unavailable",
		Completeness: "unknown",
	}
	if provided {
		output = &agent.ToolOutput{
			Availability: "provided",
			Completeness: "retained",
		}
	}
	var pointer *any
	if rawOutputPresent {
		pointer = &rawOutput
	}
	event, eventErr := s.newEvent(
		received,
		block.ToolUseID,
		agent.ToolResultPayload{
			ID:        block.ToolUseID,
			Kind:      call.identity.kind,
			ToolName:  call.identity.toolName,
			Provider:  call.identity.provider,
			RawOutput: pointer,
			Content:   content,
			Output:    output,
			Status:    status,
		},
		nativeEventTime(received.Raw),
		map[string]any{
			"toolUseId": block.ToolUseID,
			"isError":   block.IsError,
		},
	)
	if eventErr != nil {
		return nil, eventErr
	}
	s.forgetToolCall(block.ToolUseID)
	return []agent.Event{event}, nil
}

func (s *session) toolResultContentGap(received claude.Received, toolUseID string) ([]agent.Event, error) {
	return s.gap(
		received,
		"tool_result_content_unsupported",
		"Claude tool result content cannot be represented as unified content",
		map[string]any{"toolUseId": toolUseID},
	)
}

func (s *session) stateEvent(received claude.Received) ([]agent.Event, error) {
	event := received.Event
	if event.System == nil || event.System.State == nil || *event.System.State == "" {
		return s.gap(
			received,
			"session_state_missing",
			"Claude session state event has no state",
			nil,
		)
	}

	var state agent.SessionState
	switch *event.System.State {
	case string(agent.StateIdle):
		state = agent.StateIdle
	case string(agent.StateRunning):
		state = agent.StateRunning
	case string(agent.StateRequiresAction):
		state = agent.StateRequiresAction
	default:
		previous := s.markUnknownState()
		return s.gap(
			received,
			"session_state_unsupported",
			"Claude session state is not in the unified state set",
			map[string]any{
				"nativeState":   *event.System.State,
				"previousState": stringOrNil(previous),
			},
		)
	}

	at := nativeEventTime(received.Raw)
	settled := s.settleInteractionsForState(state)
	closed, err := s.closedInteractionEvents(
		settled,
		agent.InteractionExpired,
		"native_state_advanced",
		"native_state_advanced",
		at,
	)
	if err != nil {
		return nil, err
	}
	previous := s.updateState(state)
	next := state
	unified, err := s.newEvent(
		received,
		"",
		agent.StateUpdatePayload{
			PreviousState: eventenvelope.PreviousState(previous),
			State:         &next,
		},
		at,
		map[string]any{"nativeState": *event.System.State},
	)
	if err != nil {
		return nil, err
	}
	return append(closed, unified), nil
}

func (s *session) commandsChangedEvent(
	received claude.Received,
) ([]agent.Event, error) {
	var raw struct {
		Commands []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"commands"`
	}
	if err := json.Unmarshal(received.Event.Raw, &raw); err != nil {
		return s.gap(
			received,
			"commands_changed_invalid",
			"Claude commands_changed event cannot be decoded",
			nil,
		)
	}
	commands := make([]agent.AvailableCommand, 0, len(raw.Commands))
	for _, command := range raw.Commands {
		if command.Name == "" {
			return s.gap(
				received,
				"available_command_identity_missing",
				"Claude available command has no name",
				nil,
			)
		}
		commands = append(commands, agent.AvailableCommand{
			Name:        command.Name,
			Description: command.Description,
		})
	}
	event, err := s.newEvent(
		received,
		"",
		agent.AvailableCommandsUpdatePayload{AvailableCommands: commands},
		nativeEventTime(received.Raw),
		map[string]any{"commands": append(json.RawMessage(nil), received.Event.Raw...)},
	)
	if err != nil {
		return nil, err
	}
	return []agent.Event{event}, nil
}

func (s *session) initialCommandsEvent(init claude.Event) ([]agent.Event, error) {
	if init.System == nil {
		return nil, nil
	}
	commands := make([]agent.AvailableCommand, 0, len(init.System.SlashCommands))
	for _, name := range init.System.SlashCommands {
		if name == "" {
			return s.gap(
				claude.Received{Event: &init, Raw: init.Raw},
				"available_command_identity_missing",
				"Claude init available command has no name",
				nil,
			)
		}
		commands = append(commands, agent.AvailableCommand{Name: name})
	}
	event, err := s.newEvent(
		claude.Received{Event: &init, Raw: init.Raw},
		"",
		agent.AvailableCommandsUpdatePayload{AvailableCommands: commands},
		nativeEventTime(init.Raw),
		nil,
	)
	if err != nil {
		return nil, err
	}
	return []agent.Event{event}, nil
}

func (s *session) resultEvent(received claude.Received) ([]agent.Event, error) {
	result := received.Event.Result
	if result == nil {
		return nil, nil
	}
	events, err := s.usageEvents(received)
	if err != nil {
		return nil, err
	}
	if !result.IsError {
		return events, nil
	}
	message := strings.TrimSpace(result.Result)
	if message == "" && len(result.Errors) != 0 {
		message = strings.Join(result.Errors, "; ")
	}
	if message == "" {
		message = "Claude returned an error result"
	}
	unified, err := s.newEvent(
		received,
		"",
		agent.SessionErrorPayload{
			Message: message,
			Reason:  "native_result_error",
		},
		nativeEventTime(received.Raw),
		map[string]any{
			"resultSubtype":  result.Subtype,
			"terminalReason": result.TerminalReason,
		},
	)
	if err != nil {
		return nil, err
	}
	return append(events, unified), nil
}

func (s *session) usageEvents(received claude.Received) ([]agent.Event, error) {
	result := received.Event.Result
	if result == nil || len(result.ModelUsage) == 0 {
		return nil, nil
	}
	var (
		key   string
		usage claude.ModelUsage
	)
	if len(result.ModelUsage) == 1 {
		for model, value := range result.ModelUsage {
			key, usage = model, value
		}
	} else {
		value, ok := result.ModelUsage[s.usageModel]
		if !ok {
			return s.gap(
				received,
				"usage_model_ambiguous",
				"Claude result usage cannot be attributed to the observed model",
				map[string]any{"model": s.usageModel},
			)
		}
		key, usage = s.usageModel, value
	}
	if usage.ContextWindow < 0 {
		return s.gap(
			received,
			"usage_values_invalid",
			"Claude result contains a negative context-window size",
			map[string]any{"model": key},
		)
	}
	used := usage.InputTokens + usage.OutputTokens +
		usage.CacheReadInputTokens + usage.CacheCreationInputTokens
	if used < 0 {
		return s.gap(
			received,
			"usage_values_invalid",
			"Claude result contains negative token usage",
			map[string]any{"model": key},
		)
	}
	payload := agent.UsageUpdatePayload{
		Used: used,
		Size: usage.ContextWindow,
	}
	cost := modelCostNumber(usage.Raw)
	if cost == "" && result.TotalCostUSD != nil {
		cost = strconv.FormatFloat(*result.TotalCostUSD, 'g', -1, 64)
	}
	if cost != "" {
		payload.Cost = &agent.UsageCost{
			Amount:   json.Number(cost),
			Currency: "USD",
		}
	}
	event, err := s.newEvent(
		received,
		"",
		payload,
		nativeEventTime(received.Raw),
		map[string]any{
			"model":               key,
			"contextWindowAbsent": usage.ContextWindow == 0,
		},
	)
	if err != nil {
		return nil, err
	}
	return []agent.Event{event}, nil
}

func modelCostNumber(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var value struct {
		CostUSD json.RawMessage `json:"costUSD"`
	}
	if json.Unmarshal(raw, &value) != nil || len(value.CostUSD) == 0 {
		return ""
	}
	var number json.Number
	if json.Unmarshal(value.CostUSD, &number) != nil {
		return ""
	}
	return number.String()
}

func (s *session) envelopeErrorEvent(
	received claude.Received,
) ([]agent.Event, error) {
	unified, err := s.newEvent(
		received,
		"",
		agent.SessionErrorPayload{
			Message: *received.Event.Error,
			Reason:  "native_error",
		},
		nativeEventTime(received.Raw),
		nil,
	)
	if err != nil {
		return nil, err
	}
	return []agent.Event{unified}, nil
}

func (s *session) unsupportedNativeEvent(
	received claude.Received,
	nativeType string,
	nativeSubtype string,
	extras map[string]any,
) ([]agent.Event, error) {
	raw := received.Event.Raw
	if len(raw) == 0 {
		raw = received.Raw
	}
	extras["nativeType"] = nativeType
	extras["nativeSubtype"] = nativeSubtype
	event, err := s.newEvent(
		received,
		"",
		agent.UnsupportedNativeEventPayload{
			AgentType: "claude",
			Raw:       append(json.RawMessage(nil), raw...),
		},
		nativeEventTime(received.Raw),
		extras,
	)
	if err != nil {
		return nil, err
	}
	return []agent.Event{event}, nil
}

func (s *session) gap(
	received claude.Received,
	reason string,
	message string,
	extras map[string]any,
) ([]agent.Event, error) {
	event, err := s.newEvent(
		received,
		"",
		agent.SessionErrorPayload{Message: message, Reason: reason},
		nativeEventTime(received.Raw),
		extras,
	)
	if err != nil {
		return nil, err
	}
	return []agent.Event{event}, nil
}

func (s *session) newEvent(
	received claude.Received,
	itemID string,
	payload agent.Payload,
	eventTime time.Time,
	extras map[string]any,
) (agent.Event, error) {
	raw := received.Raw
	eventType := ""
	subtype := ""
	if received.Event != nil {
		raw = received.Event.Raw
		eventType = received.Event.Type
		subtype = received.Event.Subtype
	}
	if received.Request != nil {
		eventType = "control_request"
		subtype = received.Request.Method()
		raw = received.Request.Raw()
	}

	claudeMeta := map[string]any{}
	if _, unsupported := payload.(agent.UnsupportedNativeEventPayload); !unsupported && len(raw) != 0 {
		claudeMeta["raw"] = append(json.RawMessage(nil), raw...)
	}
	if eventType != "" {
		claudeMeta["type"] = eventType
	}
	if subtype != "" {
		claudeMeta["subtype"] = subtype
	}
	if received.Event != nil {
		if received.Event.UUID != "" {
			claudeMeta["uuid"] = received.Event.UUID
		}
		if received.Event.UserMessageUUID != nil {
			claudeMeta["userMessageUuid"] = *received.Event.UserMessageUUID
		}
		if received.Event.AgentID != nil {
			claudeMeta["agentId"] = *received.Event.AgentID
		}
		if received.Event.ParentToolUseID != nil {
			claudeMeta["parentToolUseId"] = *received.Event.ParentToolUseID
		}
	}
	if source := subagentIdentityMeta(received.Source); len(source) != 0 {
		claudeMeta["source"] = source
	}
	if received.Parent != nil {
		if parent := subagentIdentityMeta(*received.Parent); len(parent) != 0 {
			claudeMeta["parent"] = parent
		}
	}
	for key, value := range extras {
		if _, reserved := claudeMeta[key]; !reserved {
			claudeMeta[key] = value
		}
	}

	return (eventenvelope.Envelope{SessionID: s.ID()}).Event(
		itemID,
		payload,
		eventTime,
		map[string]any{"claude": claudeMeta},
	)
}

func nativeEventTime(raw json.RawMessage) time.Time {
	var envelope struct {
		Timestamp json.RawMessage `json:"timestamp"`
	}
	var value string
	if json.Unmarshal(raw, &envelope) == nil &&
		json.Unmarshal(envelope.Timestamp, &value) == nil &&
		value != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, value); err == nil {
			return parsed.UTC()
		}
	}
	return time.Now().UTC()
}

func claudeParent(received claude.Received) string {
	if received.Event != nil && received.Event.ParentToolUseID != nil && *received.Event.ParentToolUseID != "" {
		return *received.Event.ParentToolUseID
	}
	if received.Source.AssociationID != "" {
		if received.Source.ToolUseID != "" {
			return received.Source.ToolUseID
		}
		return received.Source.AssociationID
	}
	return ""
}

func assistantAborted(raw json.RawMessage) bool {
	var envelope struct {
		Aborted bool `json:"aborted"`
	}
	return json.Unmarshal(raw, &envelope) == nil && envelope.Aborted
}

func assistantBlocks(content claude.Content) ([]map[string]json.RawMessage, error) {
	if content.Text != nil {
		raw, err := json.Marshal(map[string]any{
			"type": "text",
			"text": *content.Text,
		})
		if err != nil {
			return nil, err
		}
		var block map[string]json.RawMessage
		if err := json.Unmarshal(raw, &block); err != nil {
			return nil, err
		}
		return []map[string]json.RawMessage{block}, nil
	}
	var blocks []map[string]json.RawMessage
	if err := json.Unmarshal(content.Raw, &blocks); err != nil {
		return nil, err
	}
	return blocks, nil
}

func claudeDecodeError(err error) *claude.Error {
	var nativeErr *claude.Error
	if !errors.As(err, &nativeErr) ||
		nativeErr.Op != "decode" ||
		len(nativeErr.Raw) == 0 {
		return nil
	}
	return nativeErr
}

func assistantDecodeFailure(
	raw json.RawMessage,
) (string, []map[string]json.RawMessage, bool) {
	var frame struct {
		Type    string `json:"type"`
		Message struct {
			ID      string          `json:"id"`
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(raw, &frame) != nil ||
		frame.Type != "assistant" ||
		len(frame.Message.Content) == 0 {
		return "", nil, false
	}
	var blocks []map[string]json.RawMessage
	if json.Unmarshal(frame.Message.Content, &blocks) != nil {
		return "", nil, false
	}
	return frame.Message.ID, blocks, true
}

func (s *session) assistantDecodeGap(
	nativeErr *claude.Error,
) ([]agent.Event, error) {
	responseID, blocks, ok := assistantDecodeFailure(nativeErr.Raw)
	if !ok {
		return []agent.Event{}, nil
	}
	for contentIndex, block := range blocks {
		kind, _, valid := visibleBlockText(block)
		if kind == "" || valid {
			continue
		}
		extras := map[string]any{
			"blockType":     kind,
			"contentIndex":  contentIndex,
			"decodeFailure": true,
			"responseId":    responseID,
		}
		switch index, coordinate := blockCoordinate(block); coordinate {
		case coordinateValid:
			extras["blockIndex"] = index
		case coordinateMissing:
			extras["blockIndexAbsent"] = true
		case coordinateInvalid:
			extras["blockIndexInvalid"] = true
		}
		event, eventErr := s.newEvent(
			claude.Received{Raw: nativeErr.Raw},
			"",
			agent.SessionErrorPayload{
				Message: "Claude assistant block content cannot be decoded",
				Reason:  "assistant_block_content_invalid",
			},
			nativeEventTime(nativeErr.Raw),
			extras,
		)
		if eventErr != nil {
			return nil, eventErr
		}
		return []agent.Event{event}, nil
	}
	return []agent.Event{}, nil
}

func visibleBlockText(block map[string]json.RawMessage) (string, string, bool) {
	switch rawString(block, "type") {
	case "text":
		text, ok := visibleString(block["text"])
		if !ok {
			return "text", "", false
		}
		return "text", text, true
	case "thinking":
		text, ok := visibleString(block["thinking"])
		if !ok {
			return "thinking", "", false
		}
		return "thinking", text, true
	default:
		return "", "", false
	}
}

func visibleString(raw json.RawMessage) (string, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return "", false
	}
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return "", false
	}
	return value, true
}

func rawString(block map[string]json.RawMessage, name string) string {
	var value string
	_ = json.Unmarshal(block[name], &value)
	return value
}

func blockCoordinate(block map[string]json.RawMessage) (int, claudeCoordinateState) {
	index := -1
	for _, name := range []string{"apiBlockIndex", "index"} {
		raw, present := block[name]
		if !present {
			continue
		}
		var number *json.Number
		if err := json.Unmarshal(raw, &number); err != nil || number == nil {
			return 0, coordinateInvalid
		}
		parsed, ok := nonNegativeIndex(*number)
		if !ok || index >= 0 && parsed != index {
			return 0, coordinateInvalid
		}
		index = parsed
	}
	if index < 0 {
		return 0, coordinateMissing
	}
	return index, coordinateValid
}

func assistantEventBlockIndex(
	raw json.RawMessage,
) (int, claudeCoordinateState) {
	var envelope struct {
		APIBlockIndex json.RawMessage `json:"apiBlockIndex"`
	}
	if json.Unmarshal(raw, &envelope) != nil || len(envelope.APIBlockIndex) == 0 {
		return 0, coordinateMissing
	}
	var number *json.Number
	if json.Unmarshal(envelope.APIBlockIndex, &number) != nil || number == nil {
		return 0, coordinateInvalid
	}
	index, ok := nonNegativeIndex(*number)
	if !ok {
		return 0, coordinateInvalid
	}
	return index, coordinateValid
}

func nonNegativeIndex(number json.Number) (int, bool) {
	index, err := strconv.Atoi(number.String())
	if err != nil || index < 0 {
		return 0, false
	}
	return index, true
}

func toolResultContent(
	raw json.RawMessage,
) ([]agent.ContentBlock, bool, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, false, nil
	}
	if len(trimmed) == 0 {
		return nil, false, claudeProtocolError(ErrorReasonToolResultContentUnsupported)
	}
	switch trimmed[0] {
	case '"':
		var text string
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return nil, false, err
		}
		return []agent.ContentBlock{
			{Text: &agent.ContentBlockText{Text: text}},
		}, true, nil
	case '[':
		var blocks []map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &blocks); err != nil {
			return nil, false, err
		}
		content := make([]agent.ContentBlock, 0, len(blocks))
		hasNonText := false
		for _, block := range blocks {
			kind := rawString(block, "type")
			if kind == "" {
				return nil, false, claudeProtocolError(ErrorReasonToolResultContentUnsupported)
			}
			if kind != "text" {
				hasNonText = true
				continue
			}
			var text *string
			if json.Unmarshal(block["text"], &text) != nil || text == nil {
				return nil, false, claudeProtocolError(ErrorReasonToolResultTextInvalid)
			}
			content = append(content, agent.ContentBlock{
				Text: &agent.ContentBlockText{Text: *text},
			})
		}
		if hasNonText {
			return nil, false, adapterError(
				agent.ErrorUnavailable,
				ErrorReasonToolResultContentUnsupported,
				"Claude protocol identity is inconsistent",
				errNonTextToolResult,
			)
		}
		return content, true, nil
	default:
		return nil, false, claudeProtocolError(ErrorReasonToolResultContentUnsupported)
	}
}

func stringOrNil(value *agent.SessionState) any {
	if value == nil {
		return nil
	}
	return string(*value)
}
