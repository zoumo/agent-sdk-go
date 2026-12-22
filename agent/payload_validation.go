package agent

import (
	"encoding/json"
	"math"
	"strconv"
)

func validatePayload(payload Payload) error {
	switch value := payload.(type) {
	case UserMessage:
		return validateMessagePayload(MessagePayload(value))
	case AgentMessage:
		return validateMessagePayload(MessagePayload(value))
	case AgentThinking:
		return validateMessagePayload(MessagePayload(value))
	case MessageChunk:
		return validateMessagePayload(MessagePayload(value))
	case ThinkingChunk:
		return validateMessagePayload(MessagePayload(value))
	case ToolCallPayload:
		if value.ToolCallID == "" ||
			!validToolIdentity(value.Kind, value.ToolName, value.Provider) {
			return invalidArgument(
				"invalid_tool_call",
				"tool call requires toolCallId, kind, toolName, and provider",
			)
		}
		if err := validateToolDetails(
			value.Status,
			value.RawInput,
			value.RawOutput,
			value.Content,
			value.DurationMs,
			value.Output,
		); err != nil {
			return err
		}
	case ToolResultPayload:
		if value.ToolCallID == "" ||
			!validToolIdentity(value.Kind, value.ToolName, value.Provider) ||
			value.Status == "" {
			return invalidArgument(
				"invalid_tool_result",
				"tool result requires toolCallId, kind, toolName, provider, and status",
			)
		}
		if err := validateOptionalJSON(value.RawInput); err != nil {
			return invalidArgument("invalid_tool_input", "tool result input is not JSON encodable")
		}
		if err := validateToolDetails(
			value.Status,
			nil,
			value.RawOutput,
			value.Content,
			value.DurationMs,
			value.Output,
		); err != nil {
			return err
		}
	case ToolChunkPayload:
		if value.ToolCallID == "" || len(value.Content) == 0 {
			return invalidArgument("invalid_tool_chunk", "tool chunk requires toolCallId and content")
		}
		if err := validateOptionalContent(value.Content); err != nil {
			return err
		}
	case StateUpdatePayload:
		if previous := value.PreviousState; previous != "" && previous != StateUnknown && !validSessionState(previous) {
			return invalidArgument("invalid_previous_session_state", "previousState value is not supported")
		}
		if err := value.SessionStatus.validate(); err != nil {
			return err
		}
		if value.Error != nil {
			if value.Error.Code != nil {
				if _, ok := value.Error.Code.(string); !ok {
					if _, ok := value.Error.Code.(json.Number); !ok {
						return invalidArgument(
							"invalid_observed_error",
							"observed error code must be a string or JSON number",
						)
					}
				}
			}
			if err := validateJSONValue(value.Error.Code); err != nil {
				return invalidArgument(
					"invalid_observed_error",
					"observed error code is not JSON encodable",
				)
			}
		}
	case SessionErrorPayload:
		if value.Message == "" {
			return invalidArgument("empty_session_error", "session error message is required")
		}
	case NativeEventPayload:
		switch value.Reason {
		case NativeEventConsumed, NativeEventUnsupported, NativeEventExpanded:
		default:
			return invalidArgument("invalid_native_event_reason", "unknown standalone native event reason")
		}
	case InfoUpdatePayload:
		if value.Title == nil && value.UpdatedAt == nil {
			return invalidArgument("empty_info_update", "info update requires a changed field")
		}
		if value.UpdatedAt != nil {
			if err := validateJSONValue(*value.UpdatedAt); err != nil {
				return invalidArgument(
					"invalid_info_update",
					"info update timestamp is not JSON encodable",
				)
			}
		}
	case ConfigOptionUpdatePayload:
		if value.ConfigOptions == nil {
			return invalidArgument("missing_config_options", "config update requires options")
		}
		for _, option := range value.ConfigOptions {
			if err := validateConfigOption(option); err != nil {
				return err
			}
		}
	case AvailableCommandsUpdatePayload:
		if value.AvailableCommands == nil {
			return invalidArgument("missing_available_commands", "command update requires commands")
		}
		for _, command := range value.AvailableCommands {
			if command.Name == "" {
				return invalidArgument("invalid_available_command", "command name is required")
			}
		}
	case UsageUpdatePayload:
		if value.Context == nil && value.Turn == nil && value.Totals == nil {
			return invalidArgument("empty_usage_update", "usage update requires at least one block")
		}
		if value.Context != nil {
			if err := validateContextUsage(*value.Context); err != nil {
				return err
			}
		}
		if value.Turn != nil {
			if err := validateTurnUsage(*value.Turn); err != nil {
				return err
			}
		}
		if value.Totals != nil {
			if err := validateTotalsUsage(*value.Totals); err != nil {
				return err
			}
		}
	case InteractionRequestedPayload:
		if value.Interaction == "" {
			return invalidArgument("missing_interaction_ref", "interaction reference is required")
		}
		if err := value.Request.Validate(); err != nil {
			return err
		}
	case InteractionClosedPayload:
		if value.Interaction == "" {
			return invalidArgument("missing_interaction_ref", "interaction reference is required")
		}
		if !validInteractionOutcome(value.Outcome) {
			return invalidArgument("invalid_interaction_outcome", "interaction outcome is not supported")
		}
	case ReplayCompletedPayload:
		if value.Verification == "" {
			return invalidArgument("missing_replay_verification", "replay completion requires a verification method")
		}
		if err := validateJSONValue(value.Meta); err != nil {
			return invalidArgument("invalid_replay_completion_meta", "replay completion metadata is not JSON encodable")
		}
	default:
		return invalidArgument("unsupported_payload", "event payload is not supported")
	}
	return nil
}

func validateContextUsage(value ContextUsagePayload) error {
	if value.ObservedAt.IsZero() {
		return invalidArgument("missing_observed_at", "context observedAt is required")
	}
	switch value.State {
	case ContextUsageAvailable:
		if value.UsedTokens == nil {
			return invalidArgument("missing_context_tokens", "available context requires usedTokens")
		}
	case ContextUsageUnknown:
		if value.UsedTokens != nil || value.WindowTokens != nil || value.UsedPercent != nil || value.Model != nil {
			return invalidArgument("invalid_unknown_context", "unknown context must not carry readings")
		}
		return nil
	default:
		return invalidArgument("invalid_context_state", "context state is not supported")
	}
	if *value.UsedTokens < 0 {
		return invalidArgument("invalid_context_tokens", "context usedTokens must not be negative")
	}
	if value.WindowTokens != nil && *value.WindowTokens <= 0 {
		return invalidArgument("invalid_context_window", "context windowTokens must be positive")
	}
	if value.UsedPercent != nil &&
		(math.IsNaN(*value.UsedPercent) || math.IsInf(*value.UsedPercent, 0) ||
			*value.UsedPercent < 0 || *value.UsedPercent > 100) {
		return invalidArgument("invalid_context_percent", "context usedPercent must be between 0 and 100")
	}
	if value.Model != nil && *value.Model == "" {
		return invalidArgument("invalid_context_model", "context model must not be empty")
	}
	return nil
}

func validateCacheUsage(total, read, write *int64) error {
	if total == nil && (read != nil || write != nil) {
		return invalidArgument("missing_total_tokens", "cache counts require totalTokens")
	}
	if read != nil && *read < 0 || write != nil && *write < 0 {
		return invalidArgument("invalid_cache_tokens", "cache counts must not be negative")
	}
	return nil
}

func validateTurnUsage(value TurnUsagePayload) error {
	if value.TurnID == "" {
		return invalidArgument("missing_turn_id", "turn turnId is required")
	}
	if value.TotalTokens < 0 {
		return invalidArgument("invalid_turn_tokens", "turn totalTokens must not be negative")
	}
	if !validUsageCoverage(value.Coverage) {
		return invalidArgument("invalid_usage_coverage", "turn coverage is not supported")
	}
	return validateCacheUsage(&value.TotalTokens, value.CacheReadTokens, value.CacheWriteTokens)
}

func validateTotalsUsage(value TotalsPayload) error {
	switch value.Scope {
	case UsageScopeSession, UsageScopeAttachment:
	default:
		return invalidArgument("invalid_usage_scope", "totals scope is not supported")
	}
	if !validUsageCoverage(value.Coverage) {
		return invalidArgument("invalid_usage_coverage", "totals coverage is not supported")
	}
	if value.TotalTokens == nil && value.Cost == nil {
		return invalidArgument("empty_totals", "totals requires totalTokens or cost")
	}
	if value.TotalTokens != nil && *value.TotalTokens < 0 {
		return invalidArgument("invalid_totals_tokens", "totals totalTokens must not be negative")
	}
	if value.Cost != nil {
		if err := validateUsageCost(*value.Cost); err != nil {
			return err
		}
	}
	return validateCacheUsage(value.TotalTokens, value.CacheReadTokens, value.CacheWriteTokens)
}

func validateUsageCost(value UsageCost) error {
	if value.Amount == "" {
		return invalidArgument("missing_usage_amount", "usage cost amount is required")
	}
	if value.Currency == "" {
		return invalidArgument("missing_usage_currency", "usage cost currency is required")
	}
	if err := validateJSONValue(value.Amount); err != nil {
		return invalidArgument(
			"invalid_usage_amount",
			"usage cost amount is not a JSON number",
		)
	}
	amount, err := strconv.ParseFloat(value.Amount.String(), 64)
	if err != nil || math.IsInf(amount, 0) || math.IsNaN(amount) || amount < 0 {
		return invalidArgument(
			"invalid_usage_amount",
			"usage cost amount must be a finite non-negative JSON number",
		)
	}
	return nil
}

func validUsageCoverage(value UsageCoverage) bool {
	switch value {
	case UsageCoverageMain, UsageCoverageTree, UsageCoverageNative:
		return true
	default:
		return false
	}
}

func validateMessagePayload(payload MessagePayload) error {
	if payload.MessageID == "" || len(payload.Content) == 0 {
		return invalidArgument("invalid_message", "message requires ID and content")
	}
	return validateOptionalContent(payload.Content)
}

func validateToolDetails(
	status string,
	rawInput any,
	rawOutput *any,
	content []ContentBlock,
	durationMs *float64,
	output *ToolOutput,
) error {
	if status != "" && !validToolStatus(status) {
		return invalidArgument("invalid_tool_status", "tool status is not supported")
	}
	if err := validateJSONValue(rawInput); err != nil {
		return invalidArgument("invalid_tool_input", "tool input is not JSON encodable")
	}
	if rawOutput != nil {
		if err := validateJSONValue(*rawOutput); err != nil {
			return invalidArgument("invalid_tool_output", "tool output is not JSON encodable")
		}
	}
	if err := validateOptionalContent(content); err != nil {
		return err
	}
	if durationMs != nil {
		if *durationMs < 0 ||
			math.IsNaN(*durationMs) ||
			math.IsInf(*durationMs, 0) {
			return invalidArgument(
				"invalid_tool_duration",
				"tool duration must be finite and nonnegative",
			)
		}
	}
	return validateToolOutput(output)
}

func validateToolOutput(output *ToolOutput) error {
	if output == nil {
		return nil
	}
	switch output.Availability {
	case "provided", "unavailable":
	default:
		return invalidArgument("invalid_tool_output", "tool output availability is not supported")
	}
	switch output.Completeness {
	case "retained", "truncated", "unknown":
	default:
		return invalidArgument("invalid_tool_output", "tool output completeness is not supported")
	}
	if output.Truncation != nil {
		if output.Truncation.RetainedBytes < 0 {
			return invalidArgument("invalid_tool_truncation", "retained bytes must not be negative")
		}
		if output.Truncation.OmittedBytes != nil && *output.Truncation.OmittedBytes < 0 {
			return invalidArgument("invalid_tool_truncation", "omitted bytes must not be negative")
		}
	}
	return nil
}

func validateConfigOption(option ConfigOption) error {
	if option.ID == "" || option.Name == "" || option.Type == "" {
		return invalidArgument("invalid_config_option", "config option identity is required")
	}
	if err := validateJSONValue(option.CurrentValue); err != nil {
		return invalidArgument(
			"invalid_config_value",
			"config option value is not JSON encodable",
		)
	}
	switch option.Type {
	case "boolean":
		if _, ok := option.CurrentValue.(bool); !ok || option.Options != nil {
			return invalidArgument("invalid_config_option", "boolean config option is invalid")
		}
	case "select":
		if _, ok := option.CurrentValue.(string); !ok {
			return invalidArgument("invalid_config_option", "select config value must be a string")
		}
		switch options := option.Options.(type) {
		case []ConfigOptionValue:
			if options == nil {
				return invalidArgument("invalid_config_option", "select config options are required")
			}
		case []ConfigOptionGroup:
			if options == nil {
				return invalidArgument("invalid_config_option", "select config groups are required")
			}
			for _, group := range options {
				if group.Group == "" || group.Name == "" || group.Options == nil {
					return invalidArgument("invalid_config_option", "config option group is invalid")
				}
			}
		default:
			return invalidArgument("invalid_config_option", "select config options are invalid")
		}
	default:
		return invalidArgument("unsupported_config_option", "config option type is not supported")
	}
	return nil
}

func validSessionState(state SessionState) bool {
	switch state {
	case StateIdle, StateRunning, StateRequiresAction, StateUnknown:
		return true
	default:
		return false
	}
}

func validInteractionOutcome(outcome InteractionOutcome) bool {
	switch outcome {
	case InteractionAnswered,
		InteractionCompleted,
		InteractionCancelled,
		InteractionExpired,
		InteractionFailed:
		return true
	default:
		return false
	}
}

func validToolStatus(status string) bool {
	switch status {
	case "pending", "in_progress", "completed", "failed", "declined", "unknown":
		return true
	default:
		return false
	}
}

func validateOptionalJSON(value any) error {
	if value == nil {
		return nil
	}
	return validateJSONValue(value)
}
