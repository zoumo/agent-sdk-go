package agent

import (
	"context"
	"errors"
	"fmt"
	"unicode/utf8"
)

// ValidateHistoryMessage checks that m uses an allowlisted role
// (HistoryRoleUser or HistoryRoleAssistant) and carries a single non-empty,
// unannotated, valid UTF-8 text ContentBlock.
func ValidateHistoryMessage(m HistoryMessage) error {
	switch m.Role {
	case HistoryRoleUser, HistoryRoleAssistant:
	default:
		return invalidArgument(
			"invalid_history_role",
			fmt.Sprintf("history message role %q is not allowed", m.Role),
		)
	}
	if m.Content.Text == nil ||
		m.Content.Image != nil ||
		m.Content.Audio != nil ||
		m.Content.EmbeddedResource != nil ||
		m.Content.ResourceLink != nil {
		return invalidArgument(
			"invalid_history_content",
			"history message must contain a single text content block",
		)
	}
	if m.Content.Text.Annotations != nil {
		return &Error{
			Code:    ErrorUnsupported,
			Reason:  ErrorReasonTextAnnotationsUnsupported,
			Message: "history message text does not support annotations",
		}
	}
	if m.Content.Text.Text == "" {
		return invalidArgument(
			"empty_history_text",
			"history message text must be non-empty",
		)
	}
	if !utf8.ValidString(m.Content.Text.Text) {
		return invalidArgument(
			"invalid_history_utf8",
			"history message text must be valid UTF-8",
		)
	}
	return nil
}

// ValidateHistoryMessages rejects empty batches or any invalid message.
func ValidateHistoryMessages(messages []HistoryMessage) error {
	if len(messages) == 0 {
		return invalidArgument(
			"empty_history_batch",
			"history injection requires at least one message",
		)
	}
	for i, message := range messages {
		if err := ValidateHistoryMessage(message); err != nil {
			var agentErr *Error
			if !errors.As(err, &agentErr) || agentErr == nil {
				return fmt.Errorf("history message[%d]: %w", i, err)
			}
			return &Error{
				Code:    agentErr.Code,
				Reason:  agentErr.Reason,
				Message: fmt.Sprintf("history message[%d]: %s", i, agentErr.Message),
			}
		}
	}
	return nil
}

// HistoryInjector is an optional Session operation that submits an ordered
// batch of user/assistant text messages to native model-visible history in a
// single provider call without starting a model turn.
//
// Success reports observed acceptance only. It does NOT claim persistence,
// model consumption, or that a remote service supports retaining mixed roles
// beyond what the native receipt confirms. Callers must serialize with other
// input operations and must never replay on ErrorOutcomeUnknown.
type HistoryInjector interface {
	InjectHistory(ctx context.Context, messages []HistoryMessage) (InjectReceipt, error)
}

// InjectReadinessStatus classifies whether the current live session attachment
// can accept native history injection. Callers must not treat not_ready or
// unknown as unsupported, and must not issue write probes to discover it.
type InjectReadinessStatus string

const (
	InjectReadinessSupported   InjectReadinessStatus = "supported"
	InjectReadinessNotReady    InjectReadinessStatus = "not_ready"
	InjectReadinessUnsupported InjectReadinessStatus = "unsupported"
	InjectReadinessUnknown     InjectReadinessStatus = "unknown"
)

// InjectChannel identifies the native injection channel reported by readiness.
type InjectChannel string

const (
	InjectChannelNone   InjectChannel = "none"
	InjectChannelSingle InjectChannel = "single_user"
	InjectChannelBatch  InjectChannel = "batch_history"
)

// InjectReadinessInfo is a read-only snapshot for the current live attachment.
// Reading it performs no network or process I/O and emits no probe writes.
type InjectReadinessInfo struct {
	Status                    InjectReadinessStatus
	Channel                   InjectChannel
	Reason                    string
	RequiresFirstInputForInit bool
	// MixedRolesVerified is always false unless the SDK has authoritative
	// native proof that mixed user/assistant history is accepted, retained,
	// and usable by the target service.
	MixedRolesVerified bool
}

// InjectReadinessReader is an optional Session interface reporting the current
// live attachment's read-only injection readiness.
type InjectReadinessReader interface {
	InjectReadiness() InjectReadinessInfo
}

// InjectEncodingMeasurement reports exact UTF-8 byte counts for the actual
// encoded outbound injection payload and the connection's frame limit.
// These counts are wire bytes, NOT model token counts.
type InjectEncodingMeasurement struct {
	PayloadBytes  int
	EnvelopeBytes int
	MaxFrameBytes int
	// Conservative is true when EnvelopeBytes is a strict upper bound because
	// an outbound framing field (such as a dynamic RPC request ID) is not
	// assigned until send time.
	Conservative bool
}

// FitsFrame reports whether the measured outbound frame fits within
// MaxFrameBytes. It returns false when MaxFrameBytes is unknown (<= 0).
func (m InjectEncodingMeasurement) FitsFrame() bool {
	return m.MaxFrameBytes > 0 && m.EnvelopeBytes <= m.MaxFrameBytes
}

// InjectHistoryMeasurer is an optional Session interface that measures the
// actual outbound encoding of InjectHistory without sending any bytes.
type InjectHistoryMeasurer interface {
	MeasureInjectHistory(messages []HistoryMessage) (InjectEncodingMeasurement, error)
}

// InjectMeasurer is an optional Session interface that measures the actual
// outbound encoding of single-message Inject without sending any bytes.
type InjectMeasurer interface {
	MeasureInject(input Input) (InjectEncodingMeasurement, error)
}
