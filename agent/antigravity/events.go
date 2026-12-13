package antigravity

import (
	"bytes"
	"crypto/rand"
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

func (s *session) publishNativePayload(raw json.RawMessage, payload agent.Payload) error {
	event, err := s.event(payload)
	if err != nil {
		return err
	}
	return s.publishNative(raw, []agent.Event{event})
}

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
	case event.Prompt != nil:
		return s.projectPrompt(event.Prompt, raw)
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
		return s.unmapped(raw)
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

func (s *session) projectUpdate(update *native.SessionUpdate, raw json.RawMessage) error {
	if s.messageKind != update.Kind {
		s.messageKind = ""
	}
	var payload agent.Payload
	var item string
	switch update.Kind {
	case "agent_message_chunk", "agent_thought_chunk":
		var block projectedBlock
		if err := block.UnmarshalJSON(update.Content); err == nil {
			if s.messageKind == "" {
				s.messageID = rand.Text()
				s.messageKind = update.Kind
			}
			item = s.messageID
			message := agent.MessagePayload{MessageID: item, Content: []agent.ContentBlock{block.ContentBlock}}
			if update.Kind == "agent_message_chunk" {
				payload = agent.MessageChunk(message)
			} else {
				payload = agent.ThinkingChunk(message)
			}
		}
	case "tool_call", "tool_call_update":
		item, payload = s.projectTool(update)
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
		event, err := s.envelope.Event(item, payload, time.Time{}, map[string]any{"antigravity": nativeMeta})
		if err == nil {
			return s.publishNative(raw, []agent.Event{event})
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
	if usedRaw, ok := usage["used"]; ok {
		if used, valid := nonnegativeInt64(usedRaw); valid && (used > 0 || s.contextSeen) {
			context := &agent.ContextUsagePayload{
				State:      agent.ContextUsageAvailable,
				ObservedAt: time.Now().UTC(),
				UsedTokens: &used,
			}
			if windowRaw, ok := usage["size"]; ok {
				if window, valid := nonnegativeInt64(windowRaw); valid && window > 0 {
					context.WindowTokens = &window
				}
			}
			payload.Context = context
			if used > 0 {
				s.contextSeen = true
			}
		}
	}
	if raw, ok := usage["cost"]; ok {
		var cost agent.UsageCost
		if json.Unmarshal(raw, &cost) == nil && validUsageCost(cost) {
			payload.Totals = &agent.TotalsPayload{
				Scope:    agent.UsageScopeSession,
				Coverage: agent.UsageCoverageNative,
				Cost:     &cost,
			}
		}
	}
	if payload.Context == nil && payload.Totals == nil {
		return s.publishNative(raw, nil)
	}
	return s.publishNativePayload(raw, payload)
}

func (s *session) projectPrompt(completion *native.PromptCompletion, raw json.RawMessage) error {
	s.mu.Lock()
	prompt := s.prompts[completion.ID]
	delete(s.prompts, completion.ID)
	idle := len(s.prompts) == 0
	if writing := s.writing; len(s.prompts) == 1 && writing != nil && s.prompts[writing.id] != nil {
		idle = !writing.state.Attempted()
	}
	if idle {
		s.workID = ""
	}
	s.mu.Unlock()
	if prompt == nil {
		return s.unmapped(raw)
	}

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
	}

	turn := promptTurn(completion, prompt)
	if !idle {
		if observed != nil {
			return s.publishNativePayload(raw, agent.SessionErrorPayload{Message: observed.Message, Reason: "prompt_failed"})
		}
		// An earlier prompt can finish while a steered prompt is still active.
		// Its completion has no unified state transition.
		if turn != nil {
			return s.publishNativePayload(raw, agent.UsageUpdatePayload{Turn: turn})
		}
		return s.unmapped(raw)
	}

	var events []agent.Event
	if turn != nil {
		event, err := s.event(agent.UsageUpdatePayload{Turn: turn})
		if err != nil {
			return err
		}
		events = append(events, event)
	}

	clear(s.tools)
	s.messageKind = ""
	if err := s.expireInteractions("work_ended"); err != nil {
		return err
	}
	event, err := s.event(agent.StateUpdatePayload{
		PreviousState: agent.StateUnknown,
		State:         new(agent.StateIdle),
		StopReason:    completion.Response.StopReason,
		Error:         observed,
	})
	if err != nil {
		return err
	}
	events = append(events, event)
	return s.publishNative(raw, events)
}

func promptTurn(completion *native.PromptCompletion, prompt *antigravitycontrol.PromptWriteState) *agent.TurnUsagePayload {
	if completion.Err != nil || !completion.Response.Sent || prompt.Ambiguous() {
		return nil
	}
	switch completion.Response.StopReason {
	case "cancelled", "canceled": //nolint:misspell // ACP uses the double-l spelling.
		return nil
	}
	usage := completion.Response.Usage
	if usage == nil || !usage.HasTotalTokens() || usage.TotalTokens > math.MaxInt64 {
		return nil
	}
	return &agent.TurnUsagePayload{
		TurnID:      completion.ID,
		TotalTokens: int64(usage.TotalTokens),
		Coverage:    agent.UsageCoverageNative,
	}
}

type toolIdentity struct {
	item     string
	name     string
	provider agent.ToolProvider
	kind     agent.ToolKind
	title    string
}

func (s *session) projectTool(update *native.SessionUpdate) (string, agent.Payload) {
	id := update.ToolCallID
	if id == "" {
		return "", nil
	}
	rawInput := update.RawInput
	if len(rawInput) == 0 {
		rawInput = update.Args
	}
	identity, known := s.tools[id]
	if !known {
		if update.Kind == "tool_call_update" && update.Name == "" {
			return "", nil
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
			Type    string         `json:"type"`
			Content projectedBlock `json:"content"`
		} `json:"content"`
	}
	var content []agent.ContentBlock
	if json.Unmarshal(update.Payload, &details) == nil {
		if output == nil {
			output = dynamicValue(details.Error)
		}
		for _, block := range details.Content {
			if block.Type == "content" && block.Content.Validate() == nil {
				content = append(content, block.Content.ContentBlock)
			}
		}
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
		}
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
	}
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
