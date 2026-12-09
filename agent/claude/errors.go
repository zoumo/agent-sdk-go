package agentclaude

import (
	"errors"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/claude"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func adapterError(
	code agent.ErrorCode,
	reason string,
	message string,
	cause error,
) error {
	return &agent.Error{
		Code:    code,
		Reason:  reason,
		Message: message,
		Cause:   cause,
	}
}

func nativeOperationError(operation string, err error) error {
	if err == nil {
		return nil
	}
	if agent.CodeOf(err) != "" {
		return err
	}
	if validation, ok := errors.AsType[*processenv.ValidationError](err); ok {
		return adapterError(agent.ErrorInvalidArgument, agent.ErrorReasonEnvironmentInvalid, validation.Error(), err)
	}
	var identity *claude.SessionIdentityError
	if errors.As(err, &identity) {
		return sessionTerminationError(err)
	}

	var controlErr *claude.ControlError
	switch {
	case errors.Is(err, claude.ErrInvalidInput):
		return adapterError(
			agent.ErrorInvalidArgument,
			agent.ErrorReasonForCode(operation, agent.ErrorInvalidArgument),
			operation+" has invalid input",
			err,
		)
	case errors.Is(err, claude.ErrUnsupported):
		return adapterError(
			agent.ErrorUnsupported,
			agent.ErrorReasonForCode(operation, agent.ErrorUnsupported),
			operation+" is unsupported",
			err,
		)
	case errors.Is(err, claude.ErrResourceLimit):
		return adapterError(
			agent.ErrorResourceExhausted,
			agent.ErrorReasonForCode(operation, agent.ErrorResourceExhausted),
			operation+" exceeded a resource limit",
			err,
		)
	case errors.Is(err, claude.ErrClosed):
		return adapterError(
			agent.ErrorClosed,
			agent.ErrorReasonForCode(operation, agent.ErrorClosed),
			operation+" used a closed Claude session",
			err,
		)
	case errors.Is(err, claude.ErrUnknownOutcome):
		return adapterError(
			agent.ErrorOutcomeUnknown,
			agent.ErrorReasonForCode(operation, agent.ErrorOutcomeUnknown),
			operation+" result is unknown; do not retry",
			err,
		)
	case errors.As(err, &controlErr):
		return adapterError(
			agent.ErrorNativeRejected,
			agent.ErrorReasonForCode(operation, agent.ErrorNativeRejected),
			operation+" was rejected by Claude",
			err,
		)
	default:
		return adapterError(
			agent.ErrorUnavailable,
			agent.ErrorReasonForOperation(operation, agent.ErrorReasonSuffixFailed),
			operation+" failed",
			err,
		)
	}
}

func sessionTerminationError(cause error) error {
	if cause == nil || agent.CodeOf(cause) != "" {
		return cause
	}
	var identity *claude.SessionIdentityError
	if errors.As(cause, &identity) {
		reason := ErrorReasonSessionIdentityMismatch
		switch identity.Reason {
		case "initialize_replayed":
			reason = ErrorReasonInitializeReplayed
		case "initialize_duplicate":
			reason = ErrorReasonInitializeDuplicate
		case "session_cwd_mismatch":
			reason = ErrorReasonSessionCWDMismatch
		}
		return adapterError(
			agent.ErrorNativeRejected,
			reason,
			"Claude assigned-session identity was rejected",
			cause,
		)
	}
	return adapterError(
		agent.ErrorUnavailable,
		agent.ErrorReasonSessionTerminated,
		"Claude session terminated",
		cause,
	)
}
