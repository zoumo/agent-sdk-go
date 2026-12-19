package agentclaude

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventenvelope"
	"github.com/zoumo/agent-sdk-go/agent/internal/interactionledger"
	"github.com/zoumo/agent-sdk-go/agent/internal/telemetry"
	"github.com/zoumo/agent-sdk-go/client/claude"
)

const (
	permissionAllowOnce  = "allow-once"
	permissionRejectOnce = "reject-once"
	permissionCancel     = "cancel"
)

type pendingInteraction struct {
	requested     agent.Event
	admitted      bool // Protected by session.mu.
	ref           agent.InteractionRef
	kind          agent.InteractionKind
	requestID     string
	request       claude.IncomingRequest
	received      claude.Received
	questions     map[string]claude.Question
	questionInput claude.AskUserQuestionInput
	slot          interactionledger.Slot
	sequence      uint64
	startedAt     time.Time
	elicitation   elicitationKey
	acceptedURL   bool
	urlAnswerDone chan struct{}
}

func (s *session) convertRequest(received claude.Received) ([]agent.Event, error) {
	if received.Request == nil {
		return nil, nil
	}
	request := *received.Request
	if request.ID() == "" {
		return s.rejectUnsupportedRequest(
			received,
			"native_request_identity_missing",
			"Claude control request has no identity",
			"Permission request has no identity",
		)
	}
	if request.Method() != "can_use_tool" && request.Method() != "elicitation" {
		return s.rejectUnsupportedRequest(
			received,
			"native_request_unsupported",
			"Claude control request is not supported by this adapter",
			"Unsupported by the unified agent adapter",
		)
	}
	handle := request.Handle()
	if handle == nil {
		return s.gap(
			received,
			"native_request_invalid",
			"Claude permission request has no native answer handle",
			map[string]any{"requestId": request.ID()},
		)
	}
	s.mu.Lock()
	attributed := !s.closed && (s.submitting || s.workActive)
	s.mu.Unlock()
	if !attributed {
		return s.rejectUnsupportedRequest(
			received,
			"interaction_attribution_unknown",
			"Claude interaction cannot be attributed to current session work",
			"Permission request is not attributable to current session work",
		)
	}
	if request.Method() == "elicitation" {
		return s.elicitationInteraction(received, request)
	}
	metadata, err := handle.Metadata()
	if err != nil {
		return s.rejectUnsupportedRequest(
			received,
			"native_request_invalid",
			"Claude permission request cannot be decoded",
			"Invalid Claude permission request",
		)
	}
	if metadata.ToolName == "AskUserQuestion" {
		return s.questionInteraction(received, request, metadata)
	}
	return s.permissionInteraction(received, request, metadata)
}

func (s *session) permissionInteraction(
	received claude.Received,
	request claude.IncomingRequest,
	metadata claude.PermissionMetadata,
) ([]agent.Event, error) {
	title := metadata.Title
	if title == "" {
		title = metadata.DisplayName
	}
	if title == "" {
		title = "Approve " + metadata.ToolName
	}
	interaction := &pendingInteraction{
		kind:      agent.InteractionPermission,
		requestID: request.ID(),
		request:   request,
		received:  received,
		startedAt: nativeEventTime(request.Raw()),
	}
	unified := agent.InteractionRequest{
		Kind:       agent.InteractionPermission,
		ToolCallID: metadata.ToolUseID,
		Title:      title,
		Content: []agent.ContentBlock{
			{Text: &agent.ContentBlockText{Text: string(request.Params())}},
		},
		Options: []agent.PermissionOption{
			{
				OptionID: permissionAllowOnce,
				Name:     "Allow once",
				Kind:     agent.PermissionAllow,
				Scope:    agent.PermissionScopeOnce,
			},
			{
				OptionID: permissionRejectOnce,
				Name:     "Reject once",
				Kind:     agent.PermissionReject,
				Scope:    agent.PermissionScopeOnce,
			},
			{OptionID: permissionCancel, Name: "Cancel", Kind: agent.PermissionCancel},
		},
	}
	return s.registerInteraction(interaction, unified)
}

func (s *session) questionInteraction(
	received claude.Received,
	request claude.IncomingRequest,
	metadata claude.PermissionMetadata,
) ([]agent.Event, error) {
	if metadata.ToolUseID == "" {
		return s.rejectUnsupportedRequest(
			received,
			"permission_tool_identity_missing",
			"Claude permission request has no tool-use identity",
			"Permission request has no tool-use identity",
		)
	}
	if !s.tools.Elicitation {
		return s.rejectUnsupportedRequest(
			received,
			agent.ErrorReasonElicitationToolDisabled,
			"Claude questions are disabled for this session",
			"AskUserQuestion is disabled for this session",
		)
	}
	var input claude.AskUserQuestionInput
	if err := json.Unmarshal(metadata.Input, &input); err != nil || len(input.Questions) == 0 {
		return s.rejectUnsupportedRequest(
			received,
			"questions_input_invalid",
			"Claude AskUserQuestion input has no valid questions",
			"Invalid AskUserQuestion input",
		)
	}
	questions := make(map[string]claude.Question, len(input.Questions))
	for _, question := range input.Questions {
		questions[question.Question] = question
	}
	interaction := &pendingInteraction{
		kind:          agent.InteractionForm,
		requestID:     request.ID(),
		request:       request,
		received:      received,
		questions:     questions,
		questionInput: input,
		startedAt:     nativeEventTime(request.Raw()),
	}
	unified := agent.InteractionRequest{
		Kind:            agent.InteractionForm,
		Message:         "Answer native Claude questions",
		RequestedSchema: claudeFormRequestedSchema(input),
	}
	return s.registerInteraction(interaction, unified)
}

func claudeFormRequestedSchema(input claude.AskUserQuestionInput) map[string]any {
	questions := make(map[string]any, len(input.Questions))
	for _, question := range input.Questions {
		answer := any(map[string]any{"type": "string"})
		if question.MultiSelect {
			answer = map[string]any{
				"anyOf": []any{
					map[string]any{"type": "string"},
					map[string]any{
						"type":  "array",
						"items": map[string]any{"type": "string"},
					},
				},
			}
		}
		questions[question.Question] = answer
	}
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"answers": map[string]any{
				"type":                 "object",
				"properties":           questions,
				"additionalProperties": false,
			},
		},
		"required":             []any{"answers"},
		"additionalProperties": false,
		"x-claude-questions":   cloneClaudeQuestions(input.Questions),
	}
}

func copyInteractionRequested(event agent.Event) agent.Event {
	copied := eventenvelope.CopyInteractionRequested(event)
	payload := copied.Payload.(agent.InteractionRequestedPayload)
	if questions, ok := payload.Request.RequestedSchema["x-claude-questions"].([]claude.Question); ok {
		payload.Request.RequestedSchema["x-claude-questions"] = cloneClaudeQuestions(questions)
	}
	return copied
}

func cloneClaudeQuestions(questions []claude.Question) []claude.Question {
	cloned := slices.Clone(questions)
	for i := range cloned {
		q := &cloned[i]
		q.Raw = slices.Clone(q.Raw)
		q.Fields = maps.Clone(q.Fields)
		q.Options = slices.Clone(q.Options)
		for j := range q.Options {
			option := &q.Options[j]
			option.Raw = slices.Clone(option.Raw)
			option.Fields = maps.Clone(option.Fields)
			if option.Preview != nil {
				option.Preview = new(*option.Preview)
			}
		}
	}
	return cloned
}

func (s *session) rejectUnsupportedRequest(
	received claude.Received,
	reason string,
	message string,
	denial string,
) ([]agent.Event, error) {
	rejected := false
	if received.Request != nil {
		ctx := received.Request.Context()
		if ctx == nil {
			ctx = context.Background()
		}
		if received.Request.Method() == "elicitation" {
			rejected = received.Request.ReplyElicitation(ctx, "decline", nil) == nil
		} else {
			rejected = received.Request.Deny(ctx, claude.DenialOptions{Message: denial}) == nil
		}
	}
	event, err := s.newEvent(
		received,
		"",
		agent.SessionErrorPayload{Message: message, Reason: reason},
		time.Now().UTC(),
		map[string]any{"requestRejected": rejected},
	)
	if err != nil {
		return nil, err
	}
	return []agent.Event{event}, nil
}

func (s *session) registerInteraction(
	interaction *pendingInteraction,
	request agent.InteractionRequest,
) ([]agent.Event, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, nil
	}
	if s.interactions == nil {
		s.interactions = make(map[agent.InteractionRef]*pendingInteraction)
	}
	if s.interactionRefs == nil {
		s.interactionRefs = make(map[string]agent.InteractionRef)
	}
	if existing := s.interactionRefs[interaction.requestID]; existing != "" {
		current := s.interactions[existing]
		s.mu.Unlock()
		return s.gap(
			interaction.received,
			"duplicate_native_request",
			"Claude repeated a permission request identifier",
			map[string]any{
				"requestId":    interaction.requestID,
				"previousLive": current != nil,
			},
		)
	}
	ref, sequence, err := s.interactionLedger.Allocate()
	if err != nil {
		s.mu.Unlock()
		return nil, adapterError(
			agent.ErrorUnavailable,
			agent.ErrorReasonInteractionRefFailed,
			"create interaction reference",
			err,
		)
	}
	interaction.ref = ref
	interaction.sequence = sequence

	var stateEvent *agent.Event
	if s.state == nil || *s.state != agent.StateRequiresAction {
		previous := eventenvelope.PreviousState(s.state)
		requiresAction := agent.StateRequiresAction
		event, stateErr := s.newEvent(
			interaction.received,
			"",
			agent.StateUpdatePayload{
				PreviousState: previous,
				SessionStatus: s.background.Snapshot(requiresAction),
			},
			interaction.startedAt,
			map[string]any{"nativeState": string(agent.StateRequiresAction)},
		)
		if stateErr != nil {
			s.mu.Unlock()
			return nil, stateErr
		}
		stateEvent = &event
		s.state = &requiresAction
		s.stateVersion++
	}
	s.workActive = true
	requestedEvent, requestErr := s.newEvent(
		interaction.received,
		"",
		agent.InteractionRequestedPayload{
			Interaction: interaction.ref,
			Request:     request,
			Blocking:    true,
		},
		interaction.startedAt,
		nil,
	)
	if requestErr != nil {
		s.mu.Unlock()
		return nil, requestErr
	}
	interaction.requested = requestedEvent
	s.interactions[interaction.ref] = interaction
	s.interactionRefs[interaction.requestID] = interaction.ref
	if interaction.elicitation.id != "" {
		delete(s.completedURLs, interaction.elicitation)
	}
	s.mu.Unlock()
	requestedEvent = copyInteractionRequested(requestedEvent)
	if stateEvent == nil {
		return []agent.Event{requestedEvent}, nil
	}
	return []agent.Event{*stateEvent, requestedEvent}, nil
}

func (s *session) PendingInteractions() ([]agent.Event, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, adapterError(agent.ErrorClosed, agent.ErrorReasonSessionClosed, "session is closed", nil)
	}
	var pending []*pendingInteraction
	for _, interaction := range s.interactions {
		if interaction.admitted && interaction.slot.MayReturnToPending() && interaction.request.Handle().CanRetry() {
			pending = append(pending, interaction)
		}
	}
	s.mu.Unlock()
	sort.Slice(pending, func(left, right int) bool {
		return pending[left].sequence < pending[right].sequence
	})
	var events []agent.Event
	for _, interaction := range pending {
		events = append(events, copyInteractionRequested(interaction.requested))
	}
	return events, nil
}

func (s *session) Answer(
	ctx context.Context,
	ref agent.InteractionRef,
	answer agent.Answer,
) (receipt agent.InteractionReceipt, err error) {
	ctx, observation := s.provider.telemetry.Begin(ctx, telemetry.Answer)
	defer func() { observation.EndAcceptance(receipt.Acceptance, err) }()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return agent.InteractionReceipt{}, adapterError(
			agent.ErrorClosed,
			agent.ErrorReasonSessionClosed,
			"session is closed",
			nil,
		)
	}
	interaction := s.interactions[ref]
	if interaction == nil || !interaction.admitted {
		s.mu.Unlock()
		return agent.InteractionReceipt{}, adapterError(
			agent.ErrorInvalidArgument,
			agent.ErrorReasonInvalidInteractionRef,
			"interaction reference is not live in this session",
			nil,
		)
	}
	if interaction.request.Method() == "can_use_tool" && interaction.kind == agent.InteractionForm && !s.tools.Elicitation {
		s.mu.Unlock()
		return agent.InteractionReceipt{}, adapterError(
			agent.ErrorUnsupported,
			agent.ErrorReasonElicitationToolDisabled,
			"Claude questions are disabled for this session",
			nil,
		)
	}
	if interaction.slot.State() != interactionledger.Pending {
		s.mu.Unlock()
		return agent.InteractionReceipt{}, adapterError(
			agent.ErrorFailedPrecondition,
			agent.ErrorReasonInteractionNotPending,
			"interaction is no longer pending",
			nil,
		)
	}
	if cause := context.Cause(interaction.request.Context()); cause != nil { //nolint:contextcheck // Inspects native inbound request context, not a new context.
		outcome, reason := answerTerminalOutcome(interaction.request.Context(), cause) //nolint:contextcheck // Inspects native inbound request context, not a new context.
		interaction.slot.CompleteTerminal(outcome, reason)
		s.deleteInteractionLocked(interaction)
		s.mu.Unlock()
		events, eventErr := s.closedInteractionEvents(
			[]*pendingInteraction{interaction},
			agent.InteractionCancelled,
			reason,
			reason,
			time.Now().UTC(),
		)
		if eventErr != nil {
			return agent.InteractionReceipt{}, eventErr
		}
		if pushErr := s.pushEvents(events); pushErr != nil {
			return agent.InteractionReceipt{}, adapterError(
				agent.ErrorUnavailable,
				agent.ErrorReasonEventDeliveryFailed,
				"deliver Claude interaction closure",
				pushErr,
			)
		}
		sent := false
		return agent.InteractionReceipt{
				Interaction: ref,
				Acceptance:  agent.Acceptance{Sent: &sent},
			},
			interactionAnswerError(reason, cause)
	}
	matched, err := agent.MatchAnswer(interaction.kind, answer)
	if err != nil {
		s.mu.Unlock()
		return agent.InteractionReceipt{}, err
	}
	reply, outcome, validationErr := interactionReply(interaction, matched)
	if validationErr != nil {
		s.mu.Unlock()
		return agent.InteractionReceipt{}, validationErr
	}
	if !interaction.slot.Claim() {
		s.mu.Unlock()
		return agent.InteractionReceipt{}, adapterError(
			agent.ErrorFailedPrecondition,
			agent.ErrorReasonInteractionNotPending,
			"interaction is no longer pending",
			nil,
		)
	}
	if url, ok := matched.(agent.URLAnswer); ok && url.Outcome == agent.URLAccept {
		interaction.urlAnswerDone = make(chan struct{})
	}
	s.mu.Unlock()

	answerErr := reply(ctx)

	s.mu.Lock()
	owned := s.interactions[ref] == interaction
	if interaction.urlAnswerDone != nil {
		interaction.acceptedURL = answerErr == nil
		close(interaction.urlAnswerDone)
		interaction.urlAnswerDone = nil
	}
	if answerErr == nil {
		interaction.slot.CompleteSent(outcome)
		s.mu.Unlock()
		sent := true
		return agent.InteractionReceipt{
			Interaction: ref,
			Acceptance:  agent.Acceptance{Sent: &sent},
		}, nil
	}
	if answerNotSent(answerErr) {
		if context.Cause(interaction.request.Context()) == nil { //nolint:contextcheck // Inspects native inbound request context, not a new context.
			interaction.slot.ReleaseNotSent()
			s.mu.Unlock()
			sent := false
			return agent.InteractionReceipt{
					Interaction: ref,
					Acceptance:  agent.Acceptance{Sent: &sent},
				},
				nativeOperationError("answer", answerErr)
		}
	}
	outcome, reason := answerTerminalOutcome( //nolint:contextcheck // Inspects native inbound request context, not a new context.
		interaction.request.Context(),
		answerErr,
	)
	interaction.slot.CompleteTerminal(outcome, reason)
	if owned {
		s.deleteInteractionLocked(interaction)
	}
	s.mu.Unlock()

	if owned {
		settled, settleErr := s.closedInteractionEvents(
			[]*pendingInteraction{interaction},
			agent.InteractionCancelled,
			reason,
			reason,
			time.Now().UTC(),
		)
		if settleErr != nil {
			return agent.InteractionReceipt{}, settleErr
		}
		if pushErr := s.pushEvents(settled); pushErr != nil {
			return agent.InteractionReceipt{}, adapterError(
				agent.ErrorUnavailable,
				agent.ErrorReasonEventDeliveryFailed,
				"deliver Claude interaction closure",
				pushErr,
			)
		}
	}
	var sent *bool
	if answerNotSent(answerErr) {
		sent = new(false)
	}
	return agent.InteractionReceipt{
			Interaction: ref,
			Acceptance:  agent.Acceptance{Sent: sent},
		},
		interactionAnswerError(reason, answerErr)
}

func answerTerminalOutcome(
	requestContext context.Context,
	err error,
) (agent.InteractionOutcome, string) {
	cause := context.Cause(requestContext)
	switch {
	case errors.Is(cause, claude.ErrUnknownOutcome),
		errors.Is(err, claude.ErrUnknownOutcome):
		return agent.InteractionFailed, agent.ErrorReasonAnswerOutcomeUnknown
	case errors.Is(cause, claude.ErrPermissionUsed),
		errors.Is(cause, claude.ErrPermissionStale),
		errors.Is(err, claude.ErrPermissionUsed),
		errors.Is(err, claude.ErrPermissionStale):
		return agent.InteractionExpired, agent.ErrorReasonNativeRequestEnded
	case errors.Is(cause, claude.ErrPermissionCancelled):
		return agent.InteractionCancelled, agent.ErrorReasonNativeRequestEnded
	case errors.Is(err, claude.ErrPermissionCancelled):
		return agent.InteractionCancelled, agent.ErrorReasonNativeRequestEnded
	case errors.Is(cause, claude.ErrClosed),
		errors.Is(err, claude.ErrClosed):
		return agent.InteractionCancelled, agent.ErrorReasonSessionClosed
	default:
		return agent.InteractionFailed, answerFailureReason(err)
	}
}

func interactionReply(
	interaction *pendingInteraction,
	answer agent.Answer,
) (func(context.Context) error, agent.InteractionOutcome, error) {
	switch value := answer.(type) {
	case agent.PermissionAnswer:
		if value.Outcome == agent.PermissionCancelled || value.OptionID == permissionCancel {
			return func(ctx context.Context) error {
				return interaction.request.Deny(ctx, claude.DenialOptions{
					Message: "User canceled the request",
				})
			}, agent.InteractionCancelled, nil
		}
		switch value.OptionID {
		case permissionAllowOnce:
			return func(ctx context.Context) error {
				return interaction.request.Approve(ctx, claude.ApprovalOptions{})
			}, agent.InteractionAnswered, nil
		case permissionRejectOnce:
			return func(ctx context.Context) error {
				return interaction.request.Deny(ctx, claude.DenialOptions{
					Message: "User denied the request",
				})
			}, agent.InteractionAnswered, nil
		default:
			return nil, "", adapterError(
				agent.ErrorInvalidArgument,
				agent.ErrorReasonPermissionOptionNotOffered,
				"permission option was not offered by the native request",
				nil,
			)
		}
	case agent.URLAnswer:
		return elicitationReply(interaction.request, string(value.Outcome), nil)
	case agent.FormAnswer:
		if interaction.request.Method() == "elicitation" {
			return elicitationReply(interaction.request, string(value.Outcome), value.Content)
		}
		switch value.Outcome {
		case agent.FormAccept:
			answers, answerErr := formAnswers(value.Content, interaction.questions)
			if answerErr != nil {
				return nil, "", answerErr
			}
			updated, updateErr := interaction.questionInput.WithAnswers(answers)
			if updateErr != nil {
				return nil, "", adapterError(
					agent.ErrorInvalidArgument,
					agent.ErrorReasonInvalidFormAnswer,
					"form answer does not match the native question input",
					updateErr,
				)
			}
			return func(ctx context.Context) error {
				return interaction.request.Approve(
					ctx,
					claude.ApprovalOptions{UpdatedInput: updated},
				)
			}, agent.InteractionAnswered, nil
		case agent.FormDecline:
			return func(ctx context.Context) error {
				return interaction.request.Deny(ctx, claude.DenialOptions{
					Message: "User declined the questions",
				})
			}, agent.InteractionCompleted, nil
		case agent.FormCancel:
			return func(ctx context.Context) error {
				return interaction.request.Deny(ctx, claude.DenialOptions{
					Message: "User canceled the questions",
				})
			}, agent.InteractionCancelled, nil
		default:
			return nil, "", adapterError(
				agent.ErrorInvalidArgument,
				agent.ErrorReasonInvalidFormOutcome,
				"form answer outcome is not supported",
				nil,
			)
		}
	default:
		return nil, "", adapterError(
			agent.ErrorUnsupported,
			agent.ErrorReasonAnswerKindUnsupported,
			"answer kind is not supported for this Claude interaction",
			nil,
		)
	}
}

func formAnswers(
	content map[string]any,
	questions map[string]claude.Question,
) (map[string]claude.QuestionAnswer, error) {
	raw, present := content["answers"]
	if len(content) != 1 || !present {
		return nil, adapterError(
			agent.ErrorInvalidArgument,
			agent.ErrorReasonInvalidFormAnswer,
			"form answer must contain only a native answers object",
			nil,
		)
	}
	answers := make(map[string]claude.QuestionAnswer)
	switch value := raw.(type) {
	case map[string]string:
		for key, answer := range value {
			answers[key] = claude.QuestionAnswer{Text: &answer}
		}
	case map[string]any:
		for key, item := range value {
			question, known := questions[key]
			if !known {
				return nil, adapterError(
					agent.ErrorInvalidArgument,
					agent.ErrorReasonUnknownFormQuestion,
					"form answer uses a question not present in the native request",
					nil,
				)
			}
			answer, answerErr := claudeQuestionAnswer(item, question.MultiSelect)
			if answerErr != nil {
				return nil, answerErr
			}
			answers[key] = answer
		}
	default:
		return nil, adapterError(
			agent.ErrorInvalidArgument,
			agent.ErrorReasonInvalidFormAnswer,
			"form answer does not contain a native answers object",
			nil,
		)
	}
	for key := range answers {
		if _, known := questions[key]; !known {
			return nil, adapterError(
				agent.ErrorInvalidArgument,
				agent.ErrorReasonUnknownFormQuestion,
				"form answer uses a question not present in the native request",
				nil,
			)
		}
	}
	return answers, nil
}

func claudeQuestionAnswer(
	value any,
	multiSelect bool,
) (claude.QuestionAnswer, error) {
	switch answer := value.(type) {
	case string:
		return claude.QuestionAnswer{Text: &answer}, nil
	case []string:
		if !multiSelect {
			return claude.QuestionAnswer{}, singleSelectArrayError()
		}
		return joinedQuestionAnswer(answer), nil
	case []any:
		if !multiSelect {
			return claude.QuestionAnswer{}, singleSelectArrayError()
		}
		labels := make([]string, len(answer))
		for index, item := range answer {
			label, ok := item.(string)
			if !ok {
				return claude.QuestionAnswer{}, adapterError(
					agent.ErrorInvalidArgument,
					agent.ErrorReasonInvalidFormAnswer,
					"multi-select form answers must contain only strings",
					nil,
				)
			}
			labels[index] = label
		}
		return joinedQuestionAnswer(labels), nil
	default:
		return claude.QuestionAnswer{}, adapterError(
			agent.ErrorInvalidArgument,
			agent.ErrorReasonInvalidFormAnswer,
			"form answers must be strings or string arrays",
			nil,
		)
	}
}

func joinedQuestionAnswer(labels []string) claude.QuestionAnswer {
	joined := strings.Join(labels, ", ")
	return claude.QuestionAnswer{Text: &joined}
}

func singleSelectArrayError() error {
	return adapterError(
		agent.ErrorInvalidArgument,
		agent.ErrorReasonInvalidFormAnswer,
		"array form answers require a multi-select question",
		nil,
	)
}

func (s *session) deleteInteractionLocked(interaction *pendingInteraction) {
	delete(s.interactions, interaction.ref)
	if s.interactionRefs[interaction.requestID] == interaction.ref {
		delete(s.interactionRefs, interaction.requestID)
	}
}

func (s *session) interactionClosedEvent(
	received claude.Received,
	interaction *pendingInteraction,
	outcome agent.InteractionOutcome,
	reason string,
	at time.Time,
) (agent.Event, error) {
	return s.newEvent(
		received,
		"",
		agent.InteractionClosedPayload{
			Interaction: interaction.ref,
			Outcome:     outcome,
			Reason:      reason,
		},
		at,
		map[string]any{"requestId": interaction.requestID},
	)
}

func (s *session) applyStateObservation(state agent.SessionState) (*agent.StateUpdatePayload, []*pendingInteraction, string) {
	for {
		s.mu.Lock()
		pending := s.activeSubmit != "" && (s.foreground.ambiguous || s.foreground.indexOf(s.activeSubmit) >= 0)
		if s.closed || (state == agent.StateIdle && s.state != nil && *s.state == agent.StateIdle &&
			(s.submitting || pending) && s.interrupt == nil) {
			// A duplicate, unscoped Idle cannot settle a newly admitted input.
			s.mu.Unlock()
			return nil, nil, ""
		}
		var settled []*pendingInteraction
		if state != agent.StateRequiresAction {
			var answering <-chan struct{}
			for _, interaction := range s.interactions {
				if interaction.urlAnswerDone != nil {
					answering = interaction.urlAnswerDone
					break
				}
			}
			if answering != nil {
				s.mu.Unlock()
				<-answering
				continue
			}
			for _, interaction := range s.interactions {
				if !interaction.acceptedURL {
					s.deleteInteractionLocked(interaction)
					settled = append(settled, interaction)
				}
			}
		}
		previous, cleared := s.updateStateLocked(state)
		payload := &agent.StateUpdatePayload{
			PreviousState: eventenvelope.PreviousState(previous),
			SessionStatus: s.background.Snapshot(state),
		}
		s.mu.Unlock()
		return payload, settled, cleared
	}
}

func (s *session) closeInteractionEvents(
	interactions []*pendingInteraction,
	at time.Time,
) ([]agent.Event, error) {
	return s.closedInteractionEvents(
		interactions,
		agent.InteractionCancelled,
		agent.ErrorReasonSessionClosed,
		agent.ErrorReasonSessionClosed,
		at,
	)
}

func (s *session) closedInteractionEvents(
	interactions []*pendingInteraction,
	fallbackOutcome agent.InteractionOutcome,
	fallbackReason string,
	answeredReason string,
	at time.Time,
) ([]agent.Event, error) {
	sort.Slice(interactions, func(left, right int) bool {
		return interactions[left].sequence < interactions[right].sequence
	})
	events := make([]agent.Event, 0, len(interactions))
	for _, interaction := range interactions {
		result := interaction.slot.Resolve(
			interactionledger.Result{
				Outcome: fallbackOutcome,
				Reason:  fallbackReason,
			},
			answeredReason,
		)
		s.mu.Lock()
		acceptedURL := interaction.acceptedURL
		s.mu.Unlock()
		if acceptedURL && result.Outcome == agent.InteractionAnswered {
			result = interactionledger.Result{Outcome: fallbackOutcome, Reason: fallbackReason}
			if fallbackReason == agent.ErrorReasonSessionClosed {
				result.Outcome = agent.InteractionExpired
			}
		}
		event, err := s.interactionClosedEvent(
			interaction.received,
			interaction,
			result.Outcome,
			result.Reason,
			at,
		)
		if err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, nil
}

func (s *session) cancelInteraction(
	received claude.Received,
) ([]agent.Event, error) {
	cancel := received.Event.Cancel
	if cancel == nil {
		return nil, nil
	}
	s.mu.Lock()
	ref := s.interactionRefs[cancel.RequestID]
	interaction := s.interactions[ref]
	if interaction == nil {
		s.mu.Unlock()
		return s.gap(
			received,
			"interaction_cancel_unknown",
			"Claude canceled an interaction that is not live in this session",
			map[string]any{"requestId": cancel.RequestID},
		)
	}
	s.deleteInteractionLocked(interaction)
	s.mu.Unlock()
	return s.closedInteractionEvents(
		[]*pendingInteraction{interaction},
		agent.InteractionCancelled,
		"native_cancel",
		"native_cancel",
		nativeEventTime(received.Raw),
	)
}

func answerNotSent(err error) bool {
	var dispatch *claude.DispatchError
	if errors.As(err, &dispatch) {
		return dispatch.State == claude.NotSent
	}
	return false
}

func answerFailureReason(err error) string {
	switch {
	case errors.Is(err, claude.ErrUnknownOutcome):
		return agent.ErrorReasonAnswerOutcomeUnknown
	case errors.Is(err, claude.ErrPermissionCancelled),
		errors.Is(err, claude.ErrPermissionStale),
		errors.Is(err, claude.ErrPermissionUsed):
		return agent.ErrorReasonNativeRequestEnded
	case errors.Is(err, claude.ErrClosed):
		return agent.ErrorReasonSessionClosed
	default:
		return ErrorReasonAnswerFailed
	}
}

func interactionAnswerError(reason string, cause error) error {
	switch reason {
	case agent.ErrorReasonSessionClosed:
		return adapterError(
			agent.ErrorClosed,
			reason,
			"Claude session closed before the interaction could be answered",
			cause,
		)
	case agent.ErrorReasonAnswerOutcomeUnknown:
		return adapterError(
			agent.ErrorOutcomeUnknown,
			reason,
			"Claude interaction answer outcome is unknown; do not retry",
			cause,
		)
	case agent.ErrorReasonNativeRequestEnded:
		return adapterError(
			agent.ErrorFailedPrecondition,
			reason,
			"Claude interaction is no longer answerable",
			cause,
		)
	default:
		return nativeOperationError("answer", cause)
	}
}
