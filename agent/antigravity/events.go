package antigravity

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	native "github.com/zoumo/agent-sdk-go/client/antigravity"
)

func (s *session) publish(payload agent.Payload, raw json.RawMessage) error {
	event, err := s.event("", payload, raw)
	if err != nil {
		return err
	}
	return s.stream.Publish([]agent.Event{event})
}

func (s *session) event(item string, payload agent.Payload, raw json.RawMessage) (agent.Event, error) {
	event, err := s.envelope.Event(item, payload, time.Time{}, nil)
	event.Native = slices.Clone(raw)
	return event, err
}

func (s *session) unmapped(raw json.RawMessage) error {
	return s.publish(agent.UnsupportedNativeEventPayload{
		AgentType: "antigravity", Raw: slices.Clone(raw),
	}, raw)
}

func (s *session) project(event native.Event) error {
	raw := s.redact.frame(event.Raw)
	switch {
	case event.Prompt != nil:
		return s.projectPrompt(event.Prompt, raw)
	case event.Permission != nil:
		return s.projectPermission(event.Permission, raw)
	case event.Elicitation != nil:
		return s.projectForm(event.Elicitation, raw)
	case event.Update != nil:
		if event.Update.SessionID != s.ID() {
			return s.unmapped(raw)
		}
		update := event.Update
		if !bytes.Equal(raw, event.Raw) {
			var frame struct {
				Params struct {
					Update json.RawMessage `json:"update"`
				} `json:"params"`
			}
			var clean native.SessionUpdate
			if json.Unmarshal(raw, &frame) != nil || json.Unmarshal(frame.Params.Update, &clean) != nil {
				return s.unmapped(raw)
			}
			clean.Payload = frame.Params.Update
			update = &clean
		}
		return s.projectUpdate(update, raw)
	default:
		return s.unmapped(raw)
	}
}

func (s *session) projectUpdate(update *native.SessionUpdate, raw json.RawMessage) error {
	if s.messageKind != update.Kind {
		s.messageKind = ""
	}
	var payload agent.Payload
	var item string
	switch update.Kind {
	case "agent_message_chunk", "agent_thought_chunk":
		var block agent.ContentBlock
		if err := json.Unmarshal(update.Content, &block); err == nil {
			if s.messageKind == "" {
				s.messageID = rand.Text()
				s.messageKind = update.Kind
			}
			item = s.messageID
			message := agent.MessagePayload{MessageID: item, Content: []agent.ContentBlock{block}}
			if update.Kind == "agent_message_chunk" {
				payload = agent.MessageChunk(message)
			} else {
				payload = agent.ThinkingChunk(message)
			}
		}
	case "tool_call", "tool_call_update":
		item, payload = s.projectTool(update)
	case "usage_update":
		var usage struct {
			Used *int64           `json:"used"`
			Size int64            `json:"size"`
			Cost *agent.UsageCost `json:"cost"`
		}
		if decodeJSON(update.Payload, &usage) == nil && usage.Used != nil {
			payload = agent.UsageUpdatePayload{Used: *usage.Used, Size: usage.Size, Cost: usage.Cost}
		}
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
		event, err := s.event(item, payload, raw)
		if err == nil {
			return s.stream.Publish([]agent.Event{event})
		}
	}
	return s.unmapped(raw)
}

func (s *session) projectPrompt(completion *native.PromptCompletion, raw json.RawMessage) error {
	s.mu.Lock()
	delete(s.prompts, completion.ID)
	idle := len(s.prompts) == 0 ||
		(len(s.prompts) == 1 && s.writing != "" && !s.prompts[s.writing])
	if idle {
		s.workID = ""
	}
	s.mu.Unlock()

	var observed *agent.ObservedError
	if completion.Err != nil {
		var rejection *native.RPCError
		observed = &agent.ObservedError{Message: "Antigravity prompt failed"}
		if errors.As(completion.Err, &rejection) {
			observed.Code = json.Number(strconv.Itoa(rejection.Code))
			observed.Message = s.redact.text(rejection.Message)
		}
	}

	if usage := completion.Response.Usage; usage != nil && usage.TotalTokens <= math.MaxInt64 {
		if err := s.publish(agent.UsageUpdatePayload{Used: int64(usage.TotalTokens)}, raw); err != nil {
			return err
		}
	}
	if !idle {
		if observed != nil {
			return s.publish(agent.SessionErrorPayload{Message: observed.Message, Reason: "prompt_failed"}, raw)
		}
		// An earlier prompt can finish while a steered prompt is still active.
		// Its completion has no unified state transition.
		return s.unmapped(raw)
	}

	clear(s.tools)
	s.messageKind = ""
	if err := s.expireInteractions("work_ended"); err != nil {
		return err
	}
	return s.publish(agent.StateUpdatePayload{
		State: new(agent.StateIdle), StopReason: s.redact.text(completion.Response.StopReason), Error: observed,
	}, raw)
}

type toolIdentity struct {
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
	identity, known := s.tools[id]
	if !known {
		if update.Kind == "tool_call_update" && update.Name == "" {
			return "", nil
		}
		identity = toolIdentity{update.Name, toolProvider(update.Name), toolKind(update.ToolKind), update.Title}
		if identity.name == "" {
			identity.name = update.Kind
		}
		s.tools[id] = identity
	}
	rawInput := update.RawInput
	if len(rawInput) == 0 {
		rawInput = update.Args
	}
	input := dynamicValue(rawInput)
	output := dynamicValue(update.RawOutput)
	var details struct {
		Error   json.RawMessage `json:"error"`
		Content []struct {
			Type    string             `json:"type"`
			Content agent.ContentBlock `json:"content"`
		} `json:"content"`
	}
	var content []agent.ContentBlock
	if json.Unmarshal(update.Payload, &details) == nil {
		if output == nil {
			output = dynamicValue(details.Error)
		}
		for _, block := range details.Content {
			if block.Type == "content" && block.Content.Validate() == nil {
				content = append(content, block.Content)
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
		return id, agent.ToolResultPayload{
			ID: id, Kind: identity.kind, ToolName: identity.name, Provider: identity.provider,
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
	return id, agent.ToolCallPayload{
		ID: id, Kind: identity.kind, ToolName: identity.name, Provider: identity.provider,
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

func toolProvider(name string) agent.ToolProvider {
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
