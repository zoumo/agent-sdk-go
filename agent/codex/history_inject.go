package agentcodex

import (
	"context"
	"encoding/json"
	"errors"
	"math"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/telemetry"
	"github.com/zoumo/agent-sdk-go/client/codex"
	codextypes "github.com/zoumo/agent-sdk-go/client/codex/types"
	"github.com/zoumo/agent-sdk-go/internal/codexbridge"
)

// injectAttachmentState records observed thread/inject_items outcomes keyed to
// a single native attachment pointer so recovery resets readiness cleanly.
type injectAttachmentState struct {
	native  *codex.Session
	status  agent.InjectReadinessStatus
	channel agent.InjectChannel
	reason  string
}

func (s *session) InjectReadiness() agent.InjectReadinessInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return agent.InjectReadinessInfo{
			Status:  agent.InjectReadinessUnknown,
			Channel: agent.InjectChannelNone,
			Reason:  "session_closed",
		}
	}
	if s.recoveringLocked() {
		return agent.InjectReadinessInfo{
			Status:  agent.InjectReadinessNotReady,
			Channel: agent.InjectChannelBatch,
			Reason:  "session_recovering",
		}
	}
	if s.injectState.native == s.native && s.injectState.status != "" {
		return agent.InjectReadinessInfo{
			Status:             s.injectState.status,
			Channel:            s.injectState.channel,
			Reason:             s.injectState.reason,
			MixedRolesVerified: false,
		}
	}
	return agent.InjectReadinessInfo{
		Status:             agent.InjectReadinessUnknown,
		Channel:            agent.InjectChannelBatch,
		Reason:             "no_authoritative_capability_query",
		MixedRolesVerified: false,
	}
}

func (s *session) recordInjectOutcomeLocked(native *codex.Session, outcome rpcOutcome, batch bool) {
	if native == nil || native != s.native {
		return
	}
	if outcome.rejection != nil && outcome.rejection.Code == -32601 {
		s.injectState = injectAttachmentState{
			native:  native,
			status:  agent.InjectReadinessUnsupported,
			channel: agent.InjectChannelNone,
			reason:  "native_method_not_found",
		}
		return
	}
	if outcome.acceptance.NativeAccepted != nil && *outcome.acceptance.NativeAccepted {
		if batch {
			s.injectState = injectAttachmentState{
				native:  native,
				status:  agent.InjectReadinessSupported,
				channel: agent.InjectChannelBatch,
				reason:  "batch_inject_accepted_persistence_and_adoption_unverified",
			}
		} else if s.injectState.native != native || s.injectState.channel != agent.InjectChannelBatch || s.injectState.status != agent.InjectReadinessSupported {
			s.injectState = injectAttachmentState{
				native:  native,
				status:  agent.InjectReadinessSupported,
				channel: agent.InjectChannelSingle,
				reason:  "single_inject_accepted_unverified_persistence",
			}
		}
	}
	// Do NOT downgrade readiness on -32602, transport errors, or outcome unknown.
}

func (s *session) MeasureInjectHistory(messages []agent.HistoryMessage) (agent.InjectEncodingMeasurement, error) {
	items, _, err := encodeHistoryItems(messages)
	if err != nil {
		return agent.InjectEncodingMeasurement{}, err
	}
	return s.measureInjectItems(items)
}

func (s *session) MeasureInject(input agent.Input) (agent.InjectEncodingMeasurement, error) {
	nativeInput, err := encodeInput(input)
	if err != nil {
		return agent.InjectEncodingMeasurement{}, err
	}
	item, err := injectMessage(nativeInput.Input)
	if err != nil {
		return agent.InjectEncodingMeasurement{}, err
	}
	return s.measureInjectItems([]json.RawMessage{item})
}

func (s *session) measureInjectItems(items []json.RawMessage) (agent.InjectEncodingMeasurement, error) {
	paramsBytes, err := json.Marshal(codextypes.ThreadInjectItemsParams{
		ThreadID: s.id,
		Items:    items,
	})
	if err != nil {
		return agent.InjectEncodingMeasurement{}, nativeOperationError("inject_history", err)
	}
	maxEnvelope, err := marshalCodexRPCEnvelope(codex.IntegerID(math.MaxInt64), "thread/inject_items", paramsBytes)
	if err != nil {
		return agent.InjectEncodingMeasurement{}, nativeOperationError("inject_history", err)
	}
	maxFrame := 0
	s.mu.Lock()
	native := s.native
	s.mu.Unlock()
	if native != nil {
		maxFrame = native.MaxFrameBytes()
	}
	return agent.InjectEncodingMeasurement{
		PayloadBytes:  len(paramsBytes),
		EnvelopeBytes: len(maxEnvelope),
		MaxFrameBytes: maxFrame,
		Conservative:  true,
	}, nil
}

func (s *session) minInjectEnvelopeBytes(items []json.RawMessage) (int, error) {
	paramsBytes, err := json.Marshal(codextypes.ThreadInjectItemsParams{
		ThreadID: s.id,
		Items:    items,
	})
	if err != nil {
		return 0, nativeOperationError("inject_history", err)
	}
	minEnvelope, err := marshalCodexRPCEnvelope(codex.IntegerID(1), "thread/inject_items", paramsBytes)
	if err != nil {
		return 0, nativeOperationError("inject_history", err)
	}
	return len(minEnvelope), nil
}

func marshalCodexRPCEnvelope(id codex.ID, method string, params json.RawMessage) ([]byte, error) {
	return json.Marshal(struct {
		ID     codex.ID        `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params,omitempty"`
	}{
		ID:     id,
		Method: method,
		Params: params,
	})
}

func (s *session) InjectHistory(ctx context.Context, messages []agent.HistoryMessage) (receipt agent.InjectReceipt, err error) {
	ctx, observation := s.provider.telemetry.Begin(ctx, telemetry.Inject)
	defer func() { observation.EndAcceptance(receipt.Acceptance, err) }()
	receipt = agent.InjectReceipt{Acceptance: notSentAcceptance()}

	if ctx == nil {
		return receipt, adapterError(
			agent.ErrorInvalidArgument,
			agent.ErrorReasonForCode("inject_history", agent.ErrorInvalidArgument),
			"inject_history context is required",
			nil,
		)
	}
	items, _, err := encodeHistoryItems(messages)
	if err != nil {
		return receipt, err
	}
	minEnvelopeBytes, err := s.minInjectEnvelopeBytes(items)
	if err != nil {
		return receipt, err
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return receipt, adapterError(
			agent.ErrorClosed, agent.ErrorReasonSessionClosed, "session is closed", nil,
		)
	}
	if s.recoveringLocked() {
		s.mu.Unlock()
		return receipt, recoveringError()
	}
	native := s.native
	if maxFrame := native.MaxFrameBytes(); maxFrame > 0 && minEnvelopeBytes > maxFrame {
		s.mu.Unlock()
		return receipt, adapterError(
			agent.ErrorResourceExhausted,
			agent.ErrorReasonForCode("inject_history", agent.ErrorResourceExhausted),
			"inject_history exceeded outbound frame limit",
			codex.ErrFrameTooLarge,
		)
	}
	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		return receipt, adapterError(
			agent.ErrorUnavailable,
			agent.ErrorReasonForOperation("inject_history", agent.ErrorReasonSuffixFailed),
			"inject_history canceled before write",
			err,
		)
	}
	if !s.mainTurn.beginInject() {
		s.mu.Unlock()
		return receipt, adapterError(
			agent.ErrorFailedPrecondition, agent.ErrorReasonForCode("inject_history", agent.ErrorFailedPrecondition),
			"another input is in flight", nil,
		)
	}
	s.mu.Unlock()

	var write codexbridge.InputWrite
	ctx = codexbridge.TrackInput(ctx, &write)
	injectErr := native.Inject(ctx, items)
	outcome := mapRPCOutcome(injectErr)

	s.mu.Lock()
	if native == s.native {
		s.mainTurn.writeDone = write.Done
		s.mainTurn.endInject()
		s.recordInjectOutcomeLocked(native, outcome, true)
	}
	s.mu.Unlock()

	receipt.Acceptance = outcome.acceptance
	if outcome.rejection != nil && outcome.rejection.Code == -32601 {
		return receipt, adapterError(
			agent.ErrorUnsupported, agent.ErrorReasonForCode("inject_history", agent.ErrorUnsupported),
			"Codex does not support thread/inject_items", injectErr,
		)
	}
	return receipt, mapHistoryInjectError(injectErr)
}

func encodeHistoryItems(messages []agent.HistoryMessage) ([]json.RawMessage, bool, error) {
	if err := agent.ValidateHistoryMessages(messages); err != nil {
		return nil, false, err
	}
	items := make([]json.RawMessage, 0, len(messages))
	hasAssistant := false
	for _, msg := range messages {
		var (
			role    string
			content []codextypes.ContentItem
		)
		switch msg.Role {
		case agent.HistoryRoleUser:
			role = "user"
			content = []codextypes.ContentItem{{
				InputText: &codextypes.InputTextContentItem{
					Type: codextypes.InputTextContentItemTypeInputText,
					Text: msg.Content.Text.Text,
				},
			}}
		case agent.HistoryRoleAssistant:
			role = "assistant"
			hasAssistant = true
			content = []codextypes.ContentItem{{
				OutputText: &codextypes.OutputTextContentItem{
					Type: codextypes.OutputTextContentItemTypeOutputText,
					Text: msg.Content.Text.Text,
				},
			}}
		default:
			return nil, false, adapterError(
				agent.ErrorInvalidArgument,
				"invalid_history_role",
				"unsupported history message role",
				nil,
			)
		}
		raw, err := json.Marshal(codextypes.MessageResponseItem{
			Type:    codextypes.MessageResponseItemTypeMessage,
			Role:    role,
			Content: content,
		})
		if err != nil {
			return nil, false, nativeOperationError("inject_history", err)
		}
		items = append(items, raw)
	}
	return items, hasAssistant, nil
}

func mapHistoryInjectError(err error) error {
	if err == nil {
		return nil
	}
	if agent.CodeOf(err) != "" {
		return err
	}
	var callErr *codex.CallError
	if errors.As(err, &callErr) {
		switch callErr.Dispatch {
		case codex.OutcomeUnknown:
			return adapterError(
				agent.ErrorOutcomeUnknown,
				agent.ErrorReasonForCode("inject_history", agent.ErrorOutcomeUnknown),
				"inject_history result is unknown; do not retry",
				err,
			)
		case codex.NotSent:
			switch {
			case errors.Is(callErr.Cause, codex.ErrFrameTooLarge):
				return adapterError(
					agent.ErrorResourceExhausted,
					agent.ErrorReasonForCode("inject_history", agent.ErrorResourceExhausted),
					"inject_history exceeded outbound frame limit",
					err,
				)
			case errors.Is(callErr.Cause, codex.ErrLimit):
				return adapterError(
					agent.ErrorResourceExhausted,
					agent.ErrorReasonForCode("inject_history", agent.ErrorResourceExhausted),
					"inject_history exceeded connection limit",
					err,
				)
			case errors.Is(callErr.Cause, codex.ErrInputClosed):
				return adapterError(
					agent.ErrorClosed,
					agent.ErrorReasonSessionClosed,
					"session input is closed",
					err,
				)
			}
		}
	}
	return nativeOperationError("inject_history", err)
}
