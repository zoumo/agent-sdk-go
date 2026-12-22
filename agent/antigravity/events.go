package antigravity

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventenvelope"
	native "github.com/zoumo/agent-sdk-go/client/antigravity"
	"github.com/zoumo/agent-sdk-go/internal/antigravitycontrol"
)

func (s *session) event(payload agent.Payload) (agent.Event, error) {
	return s.envelope.Event("", payload, time.Time{}, nil)
}

func (s *session) unmapped(raw json.RawMessage) error {
	return s.publishNative(raw, []agent.Event{eventenvelope.NativeGap(time.Time{}, nil)})
}

func (s *session) publishNative(raw json.RawMessage, events []agent.Event) error {
	batch, err := s.nativeEvents.Batch(raw, events)
	if err != nil {
		return err
	}
	return s.stream.Publish(batch)
}

func (s *session) project(event native.Event) error {
	raw := event.Raw
	switch {
	case event.Permission != nil:
		return s.projectPermission(event.Permission, raw)
	case event.Elicitation != nil:
		return s.projectForm(event.Elicitation, raw)
	case event.Update != nil:
		if event.Update.SessionID != s.ID() {
			return nil
		}
		return s.projectUpdate(event.Update, raw)
	default:
		// Unknown messages and matched or unmatched replies can identify another session.
		// Non-object params or results carry no readable session ID.
		type scope struct {
			SessionID string `json:"sessionId"`
		}
		var frame struct {
			Method string `json:"method"`
			Params scope  `json:"params"`
			Result scope  `json:"result"`
		}
		_ = json.Unmarshal(raw, &frame)
		id := frame.Params.SessionID
		if frame.Method == "" {
			id = frame.Result.SessionID
		}
		if id != "" && id != s.ID() {
			raw = nil
		}
		if event.Prompt != nil {
			// A matched reply still settles its prompt even if its raw frame
			// belongs to another session.
			return s.projectPrompt(event.Prompt, raw)
		}
		if raw == nil {
			return nil
		}
		if event.InvalidResponse {
			return s.unmapped(raw)
		}
		switch frame.Method {
		case "", "$/cancel_request", "auth/status_update", "elicitation/complete":
			return s.publishNative(raw, nil)
		default:
			return s.unmapped(raw)
		}
	}
}

// projectedBlock decodes plain text once. Every other shape, including
// annotations and extensions, goes through the full ContentBlock codec.
type projectedBlock struct{ agent.ContentBlock }

func (b *projectedBlock) UnmarshalJSON(data []byte) error {
	var text struct {
		Type string  `json:"type"`
		Text *string `json:"text"`
	}
	if err := jsonv2.Unmarshal(data, &text, jsonv2.RejectUnknownMembers(true)); err == nil && text.Type == "text" && text.Text != nil {
		b.ContentBlock = agent.ContentBlock{Text: &agent.ContentBlockText{Text: *text.Text}}
		return b.Validate()
	}
	return b.ContentBlock.UnmarshalJSON(data)
}

// ACP chunk message IDs are optional and do not identify prompts. Only the
// trailing segment can be confirmed by end_turn. Metadata does not split it.
type messagePreview struct {
	kind         string
	id           string
	messageID    string // Native ID of the immediately preceding chunk.
	prompt       *antigravitycontrol.PromptWriteState
	content      []agent.ContentBlock
	attributable bool
	invalid      bool
}

func (s *session) messagePrompt() *antigravitycontrol.PromptWriteState {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, prompt := range s.prompts {
		if prompt.Attempted() && !prompt.Ambiguous() {
			return prompt
		}
	}
	return nil
}

// startFromProgress attributes unscoped ACP progress only while a single
// main prompt can own it. Native progress and its derived state share a batch.
func (s *session) startFromProgress(raw json.RawMessage, progress agent.Event) (agent.Event, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.interrupting || s.startedPrompt != nil {
		return agent.Event{}, false
	}
	prompt := s.progressPromptLocked()
	if prompt == nil || !mainProgressFrame(raw, s.ID()) {
		return agent.Event{}, false
	}
	previous := s.state
	if previous == "" {
		previous = agent.StateUnknown
	}
	event, err := s.envelope.Event("", agent.StateUpdatePayload{
		PreviousState: previous,
		SessionStatus: s.background.Snapshot(agent.StateRunning),
	}, progress.Time, progress.Meta)
	if err != nil {
		return eventenvelope.NativeGap(progress.Time, progress.Meta), true
	}
	s.startedPrompt = prompt
	return event, true
}

func (s *session) progressPromptLocked() *antigravitycontrol.PromptWriteState {
	var current *antigravitycontrol.PromptWriteState
	for _, prompt := range s.prompts {
		if !prompt.Attempted() {
			continue
		}
		if current != nil || prompt.Ambiguous() {
			return nil
		}
		current = prompt
	}
	return current
}

// ACP progress is session-scoped and carries no prompt ID. Reject unfamiliar
// fields on its routing envelopes for start attribution. Agy's messageId
// identifies a response segment, and neither it nor the tool ID identifies a turn.
func mainProgressFrame(raw json.RawMessage, sessionID string) bool {
	var frame struct {
		Version string `json:"jsonrpc"`
		Method  string `json:"method"`
		Params  struct {
			SessionID string `json:"sessionId"`
			Update    struct {
				native.SessionUpdate
				MessageID string          `json:"messageId"`
				Locations json.RawMessage `json:"locations"`
			} `json:"update"`
		} `json:"params"`
	}
	if jsonv2.Unmarshal(raw, &frame, jsonv2.RejectUnknownMembers(true)) != nil ||
		frame.Version != "2.0" || frame.Method != "session/update" || frame.Params.SessionID != sessionID {
		return false
	}
	// Uninterpreted metadata can contain a child or another execution scope.
	meta := bytes.TrimSpace(frame.Params.Update.Meta)
	var fields map[string]json.RawMessage
	return len(meta) == 0 || json.Unmarshal(meta, &fields) == nil && len(fields) == 0
}

// Agy can reuse messageId across prompts. Match the complete identified
// frame, including routing fields, within the attachment that saw it replayed.
type resumeChunkKey = [sha256.Size]byte

func (s *session) rememberResumeChunk(update *native.SessionUpdate, raw json.RawMessage) {
	if update == nil || update.SessionID != s.ID() ||
		(update.Kind != "agent_message_chunk" && update.Kind != "agent_thought_chunk") {
		return
	}
	messageID := chunkMessageID(update.Payload)
	if messageID == "" {
		return
	}
	key := sha256.Sum256(raw)
	if s.resumeChunks == nil {
		s.resumeChunks = make(map[resumeChunkKey]string)
	}
	if _, exists := s.resumeChunks[key]; !exists {
		s.resumeChunks[key] = s.preview.id
	}
}

func chunkMessageID(payload json.RawMessage) string {
	var identity struct {
		MessageID string `json:"messageId"`
	}
	if json.Unmarshal(payload, &identity) != nil || strings.TrimSpace(identity.MessageID) == "" {
		return ""
	}
	return identity.MessageID
}

func (s *session) previewForChunk(
	kind, messageID string, raw json.RawMessage,
) (*messagePreview, bool) {
	if len(s.resumeChunks) != 0 {
		if id, ok := s.resumeChunks[sha256.Sum256(raw)]; ok {
			// Deliver the historical chunk without changing the active preview.
			return &messagePreview{id: id}, true
		}
	}
	var prompt *antigravitycontrol.PromptWriteState
	if kind == "agent_message_chunk" {
		prompt = s.messagePrompt()
	}
	attributable := kind == "agent_message_chunk" && mainProgressFrame(raw, s.ID())
	changedMessage := s.preview.messageID != "" && messageID != "" && s.preview.messageID != messageID
	if s.preview.kind != kind || s.preview.prompt != prompt || changedMessage {
		s.preview = messagePreview{
			kind: kind, id: rand.Text(), messageID: messageID, prompt: prompt, attributable: attributable,
		}
	} else {
		// Segment boundaries compare directly adjacent chunks. A missing ID
		// still becomes the adjacent state, without starting a new segment.
		s.preview.messageID = messageID
		if !attributable {
			// An unattributed chunk makes the whole segment unavailable as a
			// complete main response, including later chunks with the same ID.
			s.preview.attributable = false
			s.preview.content = nil
		}
	}
	return &s.preview, false
}

func (s *session) projectUpdate(update *native.SessionUpdate, raw json.RawMessage) error {
	var payload agent.Payload
	var item string
	var partial, startsExecution bool
	switch update.Kind {
	case "agent_message_chunk", "agent_thought_chunk":
		preview, replayed := s.previewForChunk(update.Kind, chunkMessageID(update.Payload), raw)
		var block projectedBlock
		if err := block.UnmarshalJSON(update.Content); err == nil {
			startsExecution = !replayed && (block.Text == nil || block.Text.Text != "")
			item = preview.id
			if preview.prompt != nil && preview.attributable && !preview.invalid {
				preview.content = append(preview.content, eventenvelope.CopyContentBlock(block.ContentBlock))
			}
			message := agent.MessagePayload{MessageID: item, Content: []agent.ContentBlock{block.ContentBlock}}
			if update.Kind == "agent_message_chunk" {
				payload = agent.MessageChunk(message)
			} else {
				payload = agent.ThinkingChunk(message)
			}
		} else {
			// A missing block invalidates the whole segment, including later chunks.
			preview.invalid = true
			preview.content = nil
		}
	case "tool_call", "tool_call_update":
		s.preview = messagePreview{}
		item, payload, partial = s.projectTool(update)
		call, ok := payload.(agent.ToolCallPayload)
		startsExecution = update.Kind == "tool_call" && ok && call.Status != "unknown"
	case "user_message_chunk":
		s.preview = messagePreview{}
		return s.publishNative(raw, nil)
	case "usage_update":
		return s.projectUsage(raw, update.Payload)
	case "config_option_update":
		var config agent.ConfigOptionUpdatePayload
		if decodeJSON(update.Payload, &config) == nil {
			payload = config
		}
	case "available_commands_update":
		var commands agent.AvailableCommandsUpdatePayload
		if json.Unmarshal(update.Payload, &commands) == nil {
			payload = commands
		}
	case "session_info_update":
		var info agent.InfoUpdatePayload
		if json.Unmarshal(update.Payload, &info) == nil {
			payload = info
		}
	}
	if payload != nil {
		nativeMeta := map[string]any{"sessionUpdate": update.Kind}
		if update.ToolCallID != "" {
			nativeMeta["toolCallId"] = update.ToolCallID
		}
		meta := map[string]any{"antigravity": nativeMeta}
		event, err := s.envelope.Event(item, payload, time.Time{}, meta)
		if err == nil {
			events := []agent.Event{event}
			if startsExecution {
				if running, ok := s.startFromProgress(raw, event); ok {
					events = append([]agent.Event{running}, events...)
				}
			}
			if partial {
				events = append(events, eventenvelope.NativeGap(time.Time{}, nil))
			}
			return s.publishNative(raw, events)
		}
	}
	return s.unmapped(raw)
}

func (s *session) projectUsage(raw, payloadJSON json.RawMessage) error {
	var usage map[string]json.RawMessage
	if decodeJSON(payloadJSON, &usage) != nil || usage == nil {
		return s.unmapped(raw)
	}
	var payload agent.UsageUpdatePayload
	var gap bool
	if usedRaw, ok := usage["used"]; ok {
		if used, valid := nonnegativeInt64(usedRaw); !valid {
			gap = true
		} else if used > 0 || s.contextSeen {
			context := &agent.ContextUsagePayload{
				State:      agent.ContextUsageAvailable,
				ObservedAt: time.Now().UTC(),
				UsedTokens: &used,
			}
			if windowRaw, ok := usage["size"]; ok {
				if window, valid := nonnegativeInt64(windowRaw); !valid {
					gap = true
				} else if window > 0 {
					context.WindowTokens = &window
				}
			}
			payload.Context = context
			if used > 0 {
				s.contextSeen = true
			}
		}
	}
	if costRaw, ok := usage["cost"]; ok {
		var cost agent.UsageCost
		if json.Unmarshal(costRaw, &cost) == nil && validUsageCost(cost) {
			payload.Totals = &agent.TotalsPayload{
				Scope:    agent.UsageScopeSession,
				Coverage: agent.UsageCoverageNative,
				Cost:     &cost,
			}
		} else {
			gap = true
		}
	}
	var events []agent.Event
	if gap {
		events = append(events, eventenvelope.NativeGap(time.Time{}, nil))
	}
	if payload.Context != nil || payload.Totals != nil {
		event, err := s.event(payload)
		if err != nil {
			return s.unmapped(raw)
		}
		events = append(events, event)
	}
	return s.publishNative(raw, events)
}

func (s *session) projectPrompt(completion *native.PromptCompletion, raw json.RawMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	prompt := s.prompts[completion.ID]
	if prompt == nil {
		return s.publishNative(raw, nil)
	}
	previous := s.foregroundStateLocked()
	if s.startedPrompt == prompt {
		s.startedPrompt = nil
	}
	delete(s.prompts, completion.ID)
	idle := len(s.prompts) == 0
	if writing := s.writing; len(s.prompts) == 1 && writing != nil && s.prompts[writing.id] != nil {
		idle = !writing.state.Attempted()
	}
	if idle {
		s.workID = ""
	}

	var events []agent.Event
	var observed *agent.ObservedError
	if completion.Err != nil {
		var rejection *native.RPCError
		observed = &agent.ObservedError{Message: "Antigravity prompt failed"}
		if errors.As(completion.Err, &rejection) {
			observed.Code = json.Number(strconv.Itoa(rejection.Code))
			if rejection.Message != "" {
				observed.Message = rejection.Message
			}
		}
		if errors.Is(completion.Err, native.ErrProtocol) {
			events = append(events, eventenvelope.NativeGap(time.Time{}, nil))
		}
	}
	if idle {
		clear(s.tools)
		events = s.expireInteractionEventsLocked(events, "work_ended")
	}
	var payloads []agent.Payload
	preview := s.preview
	s.preview = messagePreview{}
	if preview.prompt == prompt && preview.attributable && len(preview.content) > 0 && !prompt.Ambiguous() &&
		raw != nil && completion.Err == nil && completion.Response.Sent && completion.Response.StopReason == "end_turn" {
		message := agent.AgentMessage{MessageID: preview.id, Content: preview.content}
		event, err := s.envelope.Event(rand.Text(), message, time.Time{}, nil)
		if err != nil {
			event = eventenvelope.NativeGap(time.Time{}, nil)
		}
		events = append(events, event)
	}
	turn, gap := promptTurn(completion, prompt)
	if gap {
		events = append(events, eventenvelope.NativeGap(time.Time{}, nil))
	}
	if turn != nil {
		payloads = append(payloads, agent.UsageUpdatePayload{Turn: turn})
	}
	if idle {
		s.state = agent.StateIdle
		payloads = append(payloads, agent.StateUpdatePayload{
			PreviousState: previous,
			SessionStatus: s.background.Snapshot(s.foregroundStateLocked()),
			StopReason:    completion.Response.StopReason,
			Error:         observed,
		})
	} else if observed != nil {
		payloads = append(payloads, agent.SessionErrorPayload{Message: observed.Message, Reason: "prompt_failed"})
	}
	for _, payload := range payloads {
		event, err := s.event(payload)
		if err != nil {
			events = append(events, eventenvelope.NativeGap(time.Time{}, nil))
			continue
		}
		events = append(events, event)
	}
	return s.publishNative(raw, events)
}

func cacheTokenCount(value *uint64) *int64 {
	if value == nil || *value > math.MaxInt64 {
		return nil
	}
	return new(int64(*value))
}

func promptTurn(completion *native.PromptCompletion, prompt *antigravitycontrol.PromptWriteState) (*agent.TurnUsagePayload, bool) {
	if completion.Err != nil || !completion.Response.Sent || prompt.Ambiguous() {
		return nil, false
	}
	switch completion.Response.StopReason {
	case "cancelled", "canceled": //nolint:misspell // ACP uses the double-l spelling.
		return nil, false
	}
	usage := completion.Response.Usage
	if usage == nil || !usage.HasTotalTokens() {
		return nil, false
	}
	if usage.TotalTokens > math.MaxInt64 {
		return nil, true
	}
	return &agent.TurnUsagePayload{
		TurnID:           completion.ID,
		TotalTokens:      int64(usage.TotalTokens),
		CacheReadTokens:  cacheTokenCount(usage.CachedReadTokens),
		CacheWriteTokens: cacheTokenCount(usage.CachedWriteTokens),
		Coverage:         agent.UsageCoverageNative,
	}, false
}

type toolIdentity struct {
	item     string
	name     string
	provider agent.ToolProvider
	kind     agent.ToolKind
	title    string
}

// toolContentBlock leaves an invalid block empty so its siblings can be decoded.
type toolContentBlock struct{ agent.ContentBlock }

func (b *toolContentBlock) UnmarshalJSON(raw []byte) error {
	var block projectedBlock
	if block.UnmarshalJSON(raw) == nil {
		b.ContentBlock = block.ContentBlock
	}
	return nil
}

func (s *session) projectTool(update *native.SessionUpdate) (string, agent.Payload, bool) {
	id := update.ToolCallID
	if id == "" {
		return "", nil, true
	}
	rawInput := update.RawInput
	if len(rawInput) == 0 {
		rawInput = update.Args
	}
	identity, known := s.tools[id]
	if !known {
		if update.Kind == "tool_call_update" && update.Name == "" {
			return "", nil, true
		}
		identity = toolIdentity{rand.Text(), update.Name, toolProvider(update.Name, rawInput), toolKind(update.ToolKind), update.Title}
		if identity.name == "" {
			identity.name = update.Kind
		}
		s.tools[id] = identity
	}
	input := dynamicValue(rawInput)
	output := dynamicValue(update.RawOutput)
	var details struct {
		Error   json.RawMessage `json:"error"`
		Content []struct {
			Type    string           `json:"type"`
			Content toolContentBlock `json:"content"`
		} `json:"content"`
	}
	var content []agent.ContentBlock
	partial := json.Unmarshal(update.Payload, &details) != nil
	if output == nil {
		output = dynamicValue(details.Error)
	}
	for _, block := range details.Content {
		if block.Type != "content" || block.Content.Validate() != nil {
			partial = true
			continue
		}
		content = append(content, block.Content.ContentBlock)
	}
	title := update.Title
	if title == "" {
		title = identity.title
	}
	status := update.Status
	switch status {
	case "completed", "failed", "declined":
		delete(s.tools, id)
		return identity.item, agent.ToolResultPayload{
			ToolCallID: id, Kind: identity.kind, ToolName: identity.name, Provider: identity.provider,
			Title: title, Status: status, RawInput: input, RawOutput: output, Content: content,
		}, partial
	case "", "pending", "in_progress":
	default:
		status = "unknown"
	}
	var callInput any
	if input != nil {
		callInput = *input
	}
	return identity.item, agent.ToolCallPayload{
		ToolCallID: id, Kind: identity.kind, ToolName: identity.name, Provider: identity.provider,
		Title: title, Status: status, RawInput: callInput, RawOutput: output, Content: content,
	}, partial
}

func toolKind(kind string) agent.ToolKind {
	switch agent.ToolKind(kind) {
	case agent.ToolKindRead, agent.ToolKindEdit, agent.ToolKindDelete, agent.ToolKindMove,
		agent.ToolKindSearch, agent.ToolKindExecute, agent.ToolKindThink, agent.ToolKindFetch, agent.ToolKindSwitchMode:
		return agent.ToolKind(kind)
	default:
		return agent.ToolKindOther
	}
}

func toolProvider(name string, rawInput json.RawMessage) agent.ToolProvider {
	if name == "call_mcp_tool" {
		var args struct {
			ServerName string
			ToolName   string
		}
		if json.Unmarshal(rawInput, &args) == nil && args.ServerName != "" && args.ToolName != "" {
			return agent.ToolProvider("mcp:" + args.ServerName)
		}
	}
	suffix, ok := strings.CutPrefix(name, "mcp__")
	if !ok {
		return agent.ToolProviderAgent
	}
	if server, tool, found := strings.Cut(suffix, "__"); found && server != "" && tool != "" && !strings.Contains(tool, "__") {
		return agent.ToolProvider("mcp:" + server)
	}
	return agent.ToolProviderMCP
}

func dynamicValue(raw json.RawMessage) *any {
	var value any
	if len(raw) == 0 || decodeJSON(raw, &value) != nil {
		return nil
	}
	return &value
}

func decodeJSON(raw json.RawMessage, value any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	return decoder.Decode(value)
}

func nonnegativeInt64(raw json.RawMessage) (int64, bool) {
	var number json.Number
	if json.Unmarshal(raw, &number) != nil {
		return 0, false
	}
	value, err := strconv.ParseInt(number.String(), 10, 64)
	if err != nil || value < 0 {
		return 0, false
	}
	return value, true
}

func validUsageCost(cost agent.UsageCost) bool {
	if cost.Amount == "" || cost.Currency == "" {
		return false
	}
	amount, err := strconv.ParseFloat(cost.Amount.String(), 64)
	return err == nil && amount >= 0 && !math.IsInf(amount, 0) && !math.IsNaN(amount)
}
