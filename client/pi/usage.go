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
// valid. Missing, null, malformed, negative, and overflowing values are
// omitted independently.
type StatsSnapshot struct {
	ContextUsage *ContextUsage
	TokensTotal  *int64
	Cost         *json.Number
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

	snapshot := StatsSnapshot{
		ContextUsage: contextUsageSnapshot(data["contextUsage"]),
		TokensTotal:  tokensTotalSnapshot(data["tokens"]),
		Cost:         nonNegativeNumber(data["cost"]),
	}
	return snapshot, nil
}

func contextUsageSnapshot(raw json.RawMessage) *ContextUsage {
	var fields map[string]json.RawMessage
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || json.Unmarshal(raw, &fields) != nil {
		return nil
	}
	usage := &ContextUsage{}
	if tokens, ok := nonNegativeInt64(fields["tokens"]); ok {
		usage.Tokens = tokens
	}
	if window, ok := positiveInt64(fields["contextWindow"]); ok {
		usage.ContextWindow = *window
	}
	if percent, ok := percentage(fields["percent"]); ok {
		usage.Percent = percent
	}
	return usage
}

func tokensTotalSnapshot(raw json.RawMessage) *int64 {
	var fields map[string]json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &fields) != nil {
		return nil
	}
	total, _ := nonNegativeInt64(fields["total"])
	return total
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
