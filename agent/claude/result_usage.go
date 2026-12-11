package agentclaude

import (
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/claude"
)

type foregroundUsage struct {
	pending   []foregroundSubmission
	ambiguous bool
}

type foregroundSubmission struct {
	id          string
	interrupted bool
}

func (f *foregroundUsage) add(id string) {
	if f.ambiguous {
		return
	}
	const maxPending = 256
	if len(f.pending) == maxPending {
		f.pending = nil
		f.ambiguous = true
		return
	}
	f.pending = append(f.pending, foregroundSubmission{id: id})
}

func (f *foregroundUsage) indexOf(id string) int {
	return slices.IndexFunc(f.pending, func(submission foregroundSubmission) bool {
		return submission.id == id
	})
}

func (s *session) rejectForegroundWrite(id string, uncertain bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.foreground.indexOf(id)
	if index < 0 {
		return
	}
	if uncertain {
		s.foreground.ambiguous = true
	} else {
		s.foreground.pending = slices.Delete(s.foreground.pending, index, index+1)
	}
}

func (s *session) markInterruptWrite(target string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	index := s.foreground.indexOf(target)
	if index < 0 {
		return
	}
	s.foreground.pending[index].interrupted = true
	if s.activeSubmit == target {
		s.discardContextSampleLocked()
	}
}

func (s *session) isMainUsageFrame(received claude.Received) bool {
	event := received.Event
	return event != nil &&
		(event.SessionID == "" || event.SessionID == s.id) &&
		(event.AgentID == nil || *event.AgentID == "") &&
		(received.Source.SessionID == "" || received.Source.SessionID == s.id) &&
		received.Source.AgentID == "" && received.Source.TaskID == "" &&
		claudeParent(received) == ""
}

func (s *session) resultUsageEvents(received claude.Received) ([]agent.Event, error) {
	if !s.isMainUsageFrame(received) || received.Event.Result == nil {
		return nil, nil
	}
	result := received.Event.Result
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(result.Raw, &fields)
	if fields == nil {
		return nil, nil
	}
	index := nonnegativeInt(fields["result_index"])
	if index != nil && s.resultIndex != nil && *index <= *s.resultIndex ||
		result.UUID != "" && result.UUID == s.lastResultID {
		return nil, nil
	}
	missingResult := index != nil && s.resultIndex != nil && *index-*s.resultIndex > 1
	if index != nil {
		s.resultIndex = index
	}
	s.lastResultID = result.UUID

	var turnID string
	if result.Origin == nil || result.Origin.Kind == "human" {
		turnID = s.settleForegroundUsage(received.Event.UserMessageUUID, fields["user_message_uuids"],
			missingResult || fields["resume_reason"] != nil && string(fields["resume_reason"]) != "null")
	}
	var payload agent.UsageUpdatePayload
	success := !result.IsError && result.Subtype == "success" &&
		(result.TerminalReason == "" || result.TerminalReason == "completed")
	if success && turnID != "" {
		if tokens := tokenSum(result.Usage, "input_tokens", "output_tokens",
			"cache_read_input_tokens", "cache_creation_input_tokens"); tokens != nil {
			payload.Turn = &agent.TurnUsagePayload{
				TurnID: turnID, TotalTokens: *tokens, Coverage: agent.UsageCoverageMain,
			}
		}
	}
	if success || result.Subtype == "error_max_budget_usd" || result.Subtype == "error_max_turns" {
		payload.Totals = s.cumulativeUsage(fields)
	}
	if payload.Turn == nil && payload.Totals == nil {
		return nil, nil
	}
	event, err := s.newEvent(received, "", payload, nativeEventTime(received.Raw), nil)
	if err != nil {
		return nil, err
	}
	return []agent.Event{event}, nil
}

func (s *session) settleForegroundUsage(userMessageID *string, rawIDs json.RawMessage, noFallback bool) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	turn := &s.foreground
	if len(turn.pending) == 0 && !turn.ambiguous {
		return ""
	}
	if turn.ambiguous {
		s.requestContextSampleLocked()
		return ""
	}
	var ids []string
	if len(rawIDs) != 0 && json.Unmarshal(rawIDs, &ids) != nil {
		turn.ambiguous = true
		return ""
	}
	if len(ids) == 0 && userMessageID != nil && *userMessageID != "" {
		ids = []string{*userMessageID}
	}
	if len(ids) == 0 {
		if noFallback || len(turn.pending) != 1 {
			if !noFallback {
				turn.ambiguous = true
				s.requestContextSampleLocked()
			}
			return ""
		}
		ids = []string{turn.pending[0].id}
	}
	if len(ids) > len(turn.pending) {
		return ""
	}
	var interrupted bool
	for index, id := range ids {
		submission := turn.pending[index]
		if submission.id != id {
			return ""
		}
		interrupted = interrupted || submission.interrupted
	}
	s.requestContextSampleLocked()
	turn.pending = slices.Delete(turn.pending, 0, len(ids))
	if interrupted {
		return ""
	}
	return ids[0]
}

func (s *session) cumulativeUsage(fields map[string]json.RawMessage) *agent.TotalsPayload {
	scope := agent.UsageScopeAttachment
	if s.resume != nil {
		switch s.usageVersion {
		// Session-wide usage was measured for these native versions.
		case "2.1.293", "2.1.341":
			scope = agent.UsageScopeSession
		default:
			return nil
		}
	}
	var models map[string]json.RawMessage
	_ = json.Unmarshal(fields["modelUsage"], &models)
	totals := &agent.TotalsPayload{Scope: scope, Coverage: agent.UsageCoverageNative}
	totals.TotalTokens = modelTokenSum(models)
	totals.Cost = cumulativeCost(fields["total_cost_usd"], models)
	if totals.TotalTokens == nil && totals.Cost == nil {
		return nil
	}
	return totals
}

func modelTokenSum(models map[string]json.RawMessage) *int64 {
	if len(models) == 0 {
		return nil
	}
	var total int64
	for _, model := range models {
		count := tokenSum(model, "inputTokens", "outputTokens", "cacheReadInputTokens", "cacheCreationInputTokens")
		if count == nil || *count > math.MaxInt64-total {
			return nil
		}
		total += *count
	}
	return &total
}

func cumulativeCost(raw json.RawMessage, models map[string]json.RawMessage) *agent.UsageCost {
	if amount, ok := nonnegativeNumber(raw); ok {
		return &agent.UsageCost{Amount: amount, Currency: "USD"}
	}
	if len(models) == 0 {
		return nil
	}
	names := make([]string, 0, len(models))
	for name := range models {
		names = append(names, name)
	}
	slices.Sort(names)
	var total float64
	for _, name := range names {
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(models[name], &fields)
		amount, ok := nonnegativeNumber(fields["costUSD"])
		if !ok {
			return nil
		}
		if len(names) == 1 {
			return &agent.UsageCost{Amount: amount, Currency: "USD"}
		}
		value, _ := amount.Float64()
		total += value
		if math.IsInf(total, 0) {
			return nil
		}
	}
	return &agent.UsageCost{Amount: json.Number(strconv.FormatFloat(total, 'g', -1, 64)), Currency: "USD"}
}

func tokenSum(raw json.RawMessage, keys ...string) *int64 {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return nil
	}
	var total int64
	for _, key := range keys {
		part := nonnegativeInt(fields[key])
		if part == nil || *part > math.MaxInt64-total {
			return nil
		}
		total += *part
	}
	return &total
}

func nonnegativeInt(raw json.RawMessage) *int64 {
	var value *int64
	if json.Unmarshal(raw, &value) != nil || value == nil || *value < 0 {
		return nil
	}
	return value
}

func nonnegativeNumber(raw json.RawMessage) (json.Number, bool) {
	text := strings.TrimSpace(string(raw))
	if text == "" || text[0] == '"' {
		return "", false
	}
	var number json.Number
	if json.Unmarshal(raw, &number) != nil {
		return "", false
	}
	value, err := number.Float64()
	return number, err == nil && value >= 0 && !math.IsInf(value, 0)
}
