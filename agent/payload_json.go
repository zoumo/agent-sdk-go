package agent

import (
	"bytes"
	"encoding/json"
	"time"
)

func (p *UsageUpdatePayload) UnmarshalJSON(data []byte) error {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(data, &members); err != nil || members == nil {
		return invalidArgument("invalid_usage_update", "usage update must be a JSON object")
	}
	for name, raw := range members {
		switch name {
		case "context", "turn", "totals":
			if isJSONNull(raw) {
				return invalidArgument("invalid_usage_update", "usage block "+name+" must not be null")
			}
		default:
			return invalidArgument("invalid_usage_update", "unsupported usage member "+name)
		}
	}
	var wire struct {
		Context json.RawMessage `json:"context"`
		Turn    json.RawMessage `json:"turn"`
		Totals  json.RawMessage `json:"totals"`
	}
	if err := decodeSingleJSON(data, &wire); err != nil {
		return invalidArgument("invalid_usage_update", err.Error())
	}
	var decoded UsageUpdatePayload
	if len(wire.Context) > 0 {
		var context ContextUsagePayload
		if err := context.UnmarshalJSON(wire.Context); err != nil {
			return err
		}
		decoded.Context = &context
	}
	if len(wire.Turn) > 0 {
		var turn TurnUsagePayload
		if err := turn.UnmarshalJSON(wire.Turn); err != nil {
			return err
		}
		decoded.Turn = &turn
	}
	if len(wire.Totals) > 0 {
		var totals TotalsPayload
		if err := totals.UnmarshalJSON(wire.Totals); err != nil {
			return err
		}
		decoded.Totals = &totals
	}
	if err := validatePayload(decoded); err != nil {
		return err
	}
	*p = decoded
	return nil
}

func (p UsageUpdatePayload) MarshalJSON() ([]byte, error) {
	if err := validatePayload(p); err != nil {
		return nil, err
	}
	type wire UsageUpdatePayload
	return json.Marshal(wire(p))
}

func (p *ContextUsagePayload) UnmarshalJSON(data []byte) error {
	if err := rejectNullMembers(data, "context"); err != nil {
		return err
	}
	var wire struct {
		State        ContextUsageState `json:"state"`
		ObservedAt   time.Time         `json:"observedAt"`
		UsedTokens   *int64            `json:"usedTokens"`
		WindowTokens *int64            `json:"windowTokens"`
		UsedPercent  *float64          `json:"usedPercent"`
		Model        *string           `json:"model"`
	}
	if err := decodeSingleJSON(data, &wire); err != nil {
		return invalidArgument("invalid_context_usage", err.Error())
	}
	decoded := ContextUsagePayload{
		State:        wire.State,
		ObservedAt:   wire.ObservedAt,
		UsedTokens:   wire.UsedTokens,
		WindowTokens: wire.WindowTokens,
		UsedPercent:  wire.UsedPercent,
		Model:        wire.Model,
	}
	if err := validateContextUsage(decoded); err != nil {
		return err
	}
	*p = decoded
	return nil
}

func (p *TurnUsagePayload) UnmarshalJSON(data []byte) error {
	if err := rejectNullMembers(data, "turn"); err != nil {
		return err
	}
	var wire struct {
		TurnID           string        `json:"turnId"`
		TotalTokens      *int64        `json:"totalTokens"`
		CacheReadTokens  *int64        `json:"cacheReadTokens"`
		CacheWriteTokens *int64        `json:"cacheWriteTokens"`
		Coverage         UsageCoverage `json:"coverage"`
	}
	if err := decodeSingleJSON(data, &wire); err != nil {
		return invalidArgument("invalid_turn_usage", err.Error())
	}
	if wire.TotalTokens == nil {
		return invalidArgument("missing_turn_tokens", "turn totalTokens is required")
	}
	decoded := TurnUsagePayload{
		TurnID:           wire.TurnID,
		TotalTokens:      *wire.TotalTokens,
		CacheReadTokens:  wire.CacheReadTokens,
		CacheWriteTokens: wire.CacheWriteTokens,
		Coverage:         wire.Coverage,
	}
	if err := validateTurnUsage(decoded); err != nil {
		return err
	}
	*p = decoded
	return nil
}

func (p *TotalsPayload) UnmarshalJSON(data []byte) error {
	if err := rejectNullMembers(data, "totals"); err != nil {
		return err
	}
	var wire struct {
		Scope            UsageScope    `json:"scope"`
		Coverage         UsageCoverage `json:"coverage"`
		TotalTokens      *int64        `json:"totalTokens"`
		CacheReadTokens  *int64        `json:"cacheReadTokens"`
		CacheWriteTokens *int64        `json:"cacheWriteTokens"`
		Cost             *UsageCost    `json:"cost"`
	}
	if err := decodeSingleJSON(data, &wire); err != nil {
		return invalidArgument("invalid_totals_usage", err.Error())
	}
	decoded := TotalsPayload{
		Scope:            wire.Scope,
		Coverage:         wire.Coverage,
		TotalTokens:      wire.TotalTokens,
		CacheReadTokens:  wire.CacheReadTokens,
		CacheWriteTokens: wire.CacheWriteTokens,
		Cost:             wire.Cost,
	}
	if err := validateTotalsUsage(decoded); err != nil {
		return err
	}
	*p = decoded
	return nil
}

func rejectNullMembers(data []byte, block string) error {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(data, &members); err != nil || members == nil {
		return invalidArgument("invalid_"+block+"_usage", block+" usage must be a JSON object")
	}
	for name, raw := range members {
		if isJSONNull(raw) {
			return invalidArgument("invalid_"+block+"_usage", block+" member "+name+" must not be null")
		}
	}
	return nil
}

func (o *ConfigOption) UnmarshalJSON(data []byte) error {
	var wire struct {
		ID           string          `json:"id"`
		Name         string          `json:"name"`
		Description  string          `json:"description"`
		Category     string          `json:"category"`
		Type         string          `json:"type"`
		CurrentValue json.RawMessage `json:"currentValue"`
		Options      json.RawMessage `json:"options"`
	}
	if err := decodeSingleJSON(data, &wire); err != nil {
		return invalidArgument("invalid_config_option_json", err.Error())
	}

	var currentValue any
	if wire.CurrentValue != nil {
		if err := decodeSingleJSON(wire.CurrentValue, &currentValue); err != nil {
			return invalidArgument("invalid_config_value", err.Error())
		}
	}
	options, err := unmarshalConfigOptions(wire.Options)
	if err != nil {
		return err
	}

	*o = ConfigOption{
		ID:           wire.ID,
		Name:         wire.Name,
		Description:  wire.Description,
		Category:     wire.Category,
		Type:         wire.Type,
		CurrentValue: currentValue,
		Options:      options,
	}
	return validateConfigOption(*o)
}

func (o *ConfigOptionValue) UnmarshalJSON(data []byte) error {
	if err := rejectJSONMembers(data, "group", "options"); err != nil {
		return err
	}
	type wire ConfigOptionValue
	return json.Unmarshal(data, (*wire)(o))
}

func (o *ConfigOptionGroup) UnmarshalJSON(data []byte) error {
	if err := rejectJSONMembers(data, "value", "description"); err != nil {
		return err
	}
	type wire ConfigOptionGroup
	return json.Unmarshal(data, (*wire)(o))
}

func unmarshalConfigOptions(data json.RawMessage) (any, error) {
	if len(data) == 0 || bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return nil, nil
	}
	var values []ConfigOptionValue
	if err := decodeSingleJSON(data, &values); err == nil {
		return values, nil
	}
	var groups []ConfigOptionGroup
	if err := decodeSingleJSON(data, &groups); err == nil {
		return groups, nil
	}
	return nil, invalidArgument("invalid_config_options", "config options branch is invalid")
}
