package pi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"strconv"
)

// StatsSnapshot contains only the session usage fields that Pi reported as
// valid. Missing, malformed, negative, and overflowing values are omitted
// independently. ContextUsage is non-nil only when it contains a valid token
// count; ContextUnknown is set only when Pi explicitly reports an unknown
// context. Both fields remain unset when Pi provides no context update.
type StatsSnapshot struct {
	ContextUsage     *ContextUsage
	ContextUnknown   bool
	TokensTotal      *int64
	CacheReadTokens  *int64
	CacheWriteTokens *int64
	Cost             *json.Number
}

// StatsSnapshot reads Pi's current session statistics for passive
// observation. A changed native identity fails this read but does not close
// the attachment; callers decide whether the identity is still usable.
func (s *Session) StatsSnapshot(ctx context.Context) (StatsSnapshot, error) {
	raw, err := s.request(ctx, "get_session_stats", nil)
	if err != nil {
		return StatsSnapshot{}, err
	}
	var data map[string]json.RawMessage
	if err := json.Unmarshal(raw, &data); err != nil || data == nil {
		return StatsSnapshot{}, malformedData("get_session_stats", errors.New("expected an object"))
	}
	var sessionID string
	if err := json.Unmarshal(data["sessionId"], &sessionID); err != nil || sessionID == "" {
		return StatsSnapshot{}, &DispatchError{Sent: true, Err: errors.New("pi: missing or changed native session ID")}
	}
	if s.id != "" && s.id != sessionID {
		return StatsSnapshot{}, &DispatchError{Sent: true, Err: errors.New("pi: missing or changed native session ID")}
	}

	contextUsage, contextUnknown := contextUsageSnapshot(data["contextUsage"])
	snapshot := StatsSnapshot{
		ContextUsage:   contextUsage,
		ContextUnknown: contextUnknown,
		Cost:           nonNegativeNumber(data["cost"]),
	}
	var tokens map[string]json.RawMessage
	if json.Unmarshal(data["tokens"], &tokens) == nil {
		snapshot.TokensTotal, _ = nonNegativeInt64(tokens["total"])
		if snapshot.TokensTotal != nil {
			snapshot.CacheReadTokens, _ = nonNegativeInt64(tokens["cacheRead"])
			snapshot.CacheWriteTokens, _ = nonNegativeInt64(tokens["cacheWrite"])
		}
	}
	return snapshot, nil
}

func contextUsageSnapshot(raw json.RawMessage) (*ContextUsage, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	if isJSONNull(raw) {
		return nil, true
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, false
	}
	rawTokens, ok := fields["tokens"]
	if !ok {
		return nil, false
	}
	if isJSONNull(rawTokens) {
		return nil, true
	}
	tokens, ok := nonNegativeInt64(rawTokens)
	if !ok {
		return nil, false
	}
	usage := &ContextUsage{Tokens: tokens}
	if window, ok := positiveInt64(fields["contextWindow"]); ok {
		usage.ContextWindow = *window
	}
	if percent, ok := percentage(fields["percent"]); ok {
		usage.Percent = percent
	}
	return usage, false
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func nonNegativeInt64(raw json.RawMessage) (*int64, bool) {
	number, ok := jsonNumber(raw)
	if !ok {
		return nil, false
	}
	value, err := strconv.ParseInt(number.String(), 10, 64)
	if err != nil || value < 0 {
		return nil, false
	}
	return &value, true
}

func positiveInt64(raw json.RawMessage) (*int64, bool) {
	value, ok := nonNegativeInt64(raw)
	if !ok || *value == 0 {
		return nil, false
	}
	return value, true
}

func percentage(raw json.RawMessage) (*float64, bool) {
	number, ok := jsonNumber(raw)
	if !ok {
		return nil, false
	}
	value, err := strconv.ParseFloat(number.String(), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || value > 100 {
		return nil, false
	}
	return &value, true
}

func nonNegativeNumber(raw json.RawMessage) *json.Number {
	number, ok := jsonNumber(raw)
	if !ok {
		return nil
	}
	value, err := strconv.ParseFloat(number.String(), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return nil
	}
	return number
}

func jsonNumber(raw json.RawMessage) (*json.Number, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, false
	}
	number, ok := value.(json.Number)
	return &number, ok
}
