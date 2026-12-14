package agentcodex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strconv"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventenvelope"
	"github.com/zoumo/agent-sdk-go/agent/internal/interactionledger"
	"github.com/zoumo/agent-sdk-go/client/codex"
	codextypes "github.com/zoumo/agent-sdk-go/client/codex/types"
)

const permissionCancel = "cancel"

type pendingInteraction struct {
	requested  agent.Event
	admitted   bool // Protected by session.mu.
	ref        agent.InteractionRef
	kind       agent.InteractionKind
	method     string
	requestKey string
	startedAt  time.Time
	turnID     string
	itemID     string
	threadID   string
	blocking   bool
	request    codex.IncomingRequest
	received   codex.Received
	choices    map[string]func(context.Context) error
	questions  map[string]struct{}
	slot       interactionledger.Slot
	sequence   uint64
}

func (s *session) convertRequest(received codex.Received) ([]agent.Event, error) {
	if received.Request == nil {
		return nil, invalidNativeEvent("")
	}
	request := *received.Request
	threadID := s.interactionThread(received)
	if threadID == "" {
		return s.unsupportedRequest(
			received,
			"foreign_thread_request",
			"Codex requested an interaction outside this session tree",
		)
	}
	if err := request.Handle().Err(); err != nil {
		return s.notificationGap(
			received,
			agent.ErrorReasonNativeRequestEnded,
			"Codex native request ended before it could be exposed",
		)
	}

	switch request.Method() {
	case "item/commandExecution/requestApproval":
		return s.commandInteraction(received, request, threadID)
	case "item/fileChange/requestApproval":
		return s.fileChangeInteraction(received, request, threadID)
	case mcpElicitationMethod:
		return s.mcpElicitation(received, request, threadID)
	case "item/tool/requestUserInput":
		return s.formInteraction(received, request, threadID)
	case "item/permissions/requestApproval":
		return s.permissionsInteraction(received, request, threadID)
	default:
		return s.unsupportedRequest(
			received,
			"native_request_unsupported",
			"Codex native request is not supported by this adapter",
		)
	}
}

func (s *session) commandInteraction(
	received codex.Received,
	request codex.IncomingRequest,
	threadID string,
) ([]agent.Event, error) {
	data, err := request.Data()
	if err != nil {
		return s.unsupportedRequest(
			received,
			"invalid_native_request",
			"Codex command approval cannot be decoded",
		)
	}
	params, ok := data.(*codextypes.CommandExecutionRequestApprovalParams)
	if !ok || params.ItemID == "" || params.TurnID == "" || params.ThreadID != threadID {
		return s.unsupportedRequest(
			received,
			"invalid_native_request",
			"Codex command approval has invalid identity",
		)
	}
	options, choices, supported := commandApprovalChoices(request, params)
	if !supported {
		return s.unsupportedRequest(
			received,
			"permission_option_unsupported",
			"Codex command approval contains unsupported options",
		)
	}
	interaction := &pendingInteraction{
		kind:      agent.InteractionPermission,
		method:    request.Method(),
		startedAt: unixMilliOrNow(params.StartedAtMs),
		turnID:    params.TurnID,
		itemID:    params.ItemID,
		threadID:  params.ThreadID,
		blocking:  true,
		request:   request,
		received:  received,
		choices:   choices,
	}
	unifiedRequest := agent.InteractionRequest{
		Kind:       agent.InteractionPermission,
		ToolCallID: params.ItemID,
		Title:      "Approve command execution",
		Options:    options,
	}
	return s.registerInteraction(interaction, unifiedRequest)
}

func (s *session) fileChangeInteraction(
	received codex.Received,
	request codex.IncomingRequest,
	threadID string,
) ([]agent.Event, error) {
	data, err := request.Data()
	if err != nil {
		return s.unsupportedRequest(
			received,
			"invalid_native_request",
			"Codex file-change approval cannot be decoded",
		)
	}
	params, ok := data.(*codextypes.FileChangeRequestApprovalParams)
	if !ok || params.ItemID == "" || params.TurnID == "" || params.ThreadID != threadID {
		return s.unsupportedRequest(
			received,
			"invalid_native_request",
			"Codex file-change approval has invalid identity",
		)
	}
	options, choices := fileChangeApprovalChoices(request)
	interaction := &pendingInteraction{
		kind:      agent.InteractionPermission,
		method:    request.Method(),
		startedAt: unixMilliOrNow(params.StartedAtMs),
		turnID:    params.TurnID,
		itemID:    params.ItemID,
		threadID:  params.ThreadID,
		blocking:  true,
		request:   request,
		received:  received,
		choices:   choices,
	}
	unifiedRequest := agent.InteractionRequest{
		Kind:       agent.InteractionPermission,
		ToolCallID: params.ItemID,
		Title:      "Approve file changes",
		Options:    options,
	}
	return s.registerInteraction(interaction, unifiedRequest)
}

func (s *session) permissionsInteraction(
	received codex.Received,
	request codex.IncomingRequest,
	threadID string,
) ([]agent.Event, error) {
	data, err := request.Data()
	params, ok := data.(*codextypes.PermissionsRequestApprovalParams)
	if err != nil || !ok || params.ItemID == "" || params.TurnID == "" || params.ThreadID != threadID {
		return s.unsupportedRequest(received, "invalid_native_request", "Codex additional permission request has invalid parameters")
	}

	// The two native profiles have identical fields, including optional states
	// and unknown members. Display the same grant that the answer handle sends.
	grant := codextypes.GrantedPermissionProfile(params.Permissions)
	profileJSON, err := json.Marshal(grant)
	if err != nil {
		return s.unsupportedRequest(received, "invalid_native_request", "Codex additional permissions cannot be represented")
	}
	content := []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: string(profileJSON)}}}
	if reason, present := params.Reason.Get(); present && reason != "" {
		content = append(content, agent.ContentBlock{Text: &agent.ContentBlockText{Text: reason}})
	}

	options := []agent.PermissionOption{
		permissionOption("allow-turn", "Allow for this turn", agent.PermissionAllow, agent.PermissionScopeTurn),
		permissionOption("allow-session", "Allow for this session", agent.PermissionAllow, agent.PermissionScopeSession),
		permissionOption("reject-once", "Reject once", agent.PermissionReject, agent.PermissionScopeOnce),
	}
	choices := make(map[string]func(context.Context) error, len(options))
	for _, option := range options {
		if option.Kind == agent.PermissionReject {
			choices[option.OptionID] = func(ctx context.Context) error {
				return request.Deny(ctx, codex.ApprovalOptions{})
			}
			continue
		}
		scope := codextypes.PermissionGrantScope(option.Scope)
		choices[option.OptionID] = func(ctx context.Context) error {
			response := codextypes.PermissionsRequestApprovalResponse{Permissions: grant, Scope: codextypes.Some(scope)}
			return request.Approve(ctx, codex.ApprovalOptions{Permissions: &response})
		}
	}
	interaction := &pendingInteraction{
		kind:      agent.InteractionPermission,
		method:    request.Method(),
		startedAt: unixMilliOrNow(params.StartedAtMs),
		turnID:    params.TurnID,
		itemID:    params.ItemID,
		threadID:  threadID,
		blocking:  true,
		request:   request,
		received:  received,
		choices:   choices,
	}
	return s.registerInteraction(interaction, agent.InteractionRequest{
		Kind:       agent.InteractionPermission,
		ToolCallID: params.ItemID,
		Title:      "Approve additional sandbox permissions",
		Options:    options,
		Content:    content,
	})
}

func (s *session) formInteraction(
	received codex.Received,
	request codex.IncomingRequest,
	threadID string,
) ([]agent.Event, error) {
	if !s.tools.Elicitation {
		return s.unsupportedRequest(
			received,
			agent.ErrorReasonElicitationToolDisabled,
			"Codex user-input requests are disabled for this session",
		)
	}
	data, err := request.Data()
	if err != nil {
		return s.unsupportedRequest(
			received,
			"invalid_native_request",
			"Codex user-input request cannot be decoded",
		)
	}
	params, ok := data.(*codextypes.ToolRequestUserInputParams)
	if !ok || params.ItemID == "" || params.TurnID == "" || params.ThreadID != threadID {
		return s.unsupportedRequest(
			received,
			"invalid_native_request",
			"Codex user-input request has invalid identity",
		)
	}
	questions := make(map[string]struct{}, len(params.Questions))
	for _, question := range params.Questions {
		if question.ID == "" {
			return s.unsupportedRequest(
				received,
				"invalid_native_request",
				"Codex user-input request contains an empty question ID",
			)
		}
		if _, duplicate := questions[question.ID]; duplicate {
			return s.unsupportedRequest(
				received,
				"invalid_native_request",
				"Codex user-input request contains duplicate question IDs",
			)
		}
		questions[question.ID] = struct{}{}
	}
	if len(questions) == 0 {
		return s.unsupportedRequest(
			received,
			"invalid_native_request",
			"Codex user-input request contains no questions",
		)
	}
	decoder := json.NewDecoder(bytes.NewReader(request.Params()))
	decoder.UseNumber()
	var nativeSchema map[string]any
	if err := decoder.Decode(&nativeSchema); err != nil {
		return s.unsupportedRequest(
			received,
			"invalid_native_request",
			"Codex user-input request cannot be represented",
		)
	}
	interaction := &pendingInteraction{
		kind:      agent.InteractionForm,
		method:    request.Method(),
		startedAt: time.Now().UTC(),
		turnID:    params.TurnID,
		itemID:    params.ItemID,
		threadID:  params.ThreadID,
		blocking:  params.IsBlocking,
		request:   request,
		received:  received,
		questions: questions,
	}
	unifiedRequest := agent.InteractionRequest{
		Kind:            agent.InteractionForm,
		Message:         "Answer native Codex questions",
		RequestedSchema: formRequestedSchema(nativeSchema, params),
	}
	return s.registerInteraction(interaction, unifiedRequest)
}

func (s *session) interactionThread(received codex.Received) string {
	return confirmedInteractionThread(
		s.ID(),
		received.Source.ThreadID,
		s.parentThread,
	)
}

func confirmedInteractionThread(
	sessionID string,
	threadID string,
	parentThread func(string) string,
) string {
	if threadID == "" {
		return ""
	}
	if threadID == sessionID {
		return threadID
	}
	seen := make(map[string]struct{})
	for current := threadID; current != ""; {
		if _, duplicate := seen[current]; duplicate {
			return ""
		}
		seen[current] = struct{}{}
		parent := parentThread(current)
		if parent == sessionID {
			return threadID
		}
		current = parent
	}
	return ""
}

func formRequestedSchema(
	nativeSchema map[string]any,
	params *codextypes.ToolRequestUserInputParams,
) map[string]any {
	answers := make(map[string]any, len(params.Questions))
	for _, question := range params.Questions {
		answers[question.ID] = map[string]any{
			"type": "object",
			"properties": map[string]any{
				"answers": map[string]any{
					"type":  "array",
					"items": map[string]any{"type": "string"},
				},
			},
			"required":             []any{"answers"},
			"additionalProperties": false,
		}
	}
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"answers": map[string]any{
				"type":                 "object",
				"properties":           answers,
				"additionalProperties": false,
			},
		},
		"required":             []any{"answers"},
		"additionalProperties": false,
	}
	if questions, present := nativeSchema["questions"]; present {
		schema["x-codex-questions"] = questions
	}
	return schema
}

func (s *session) registerInteraction(
	interaction *pendingInteraction,
	request agent.InteractionRequest,
) ([]agent.Event, error) {
	interaction.requestKey = requestIDKey(interaction.request.ID())

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, nil
	}
	if existing := s.requestRefs[interaction.requestKey]; existing != "" {
		previous := s.interactions[existing]
		s.mu.Unlock()
		if previous != nil &&
			previous.slot.State() == interactionledger.Sent {
			return s.unsupportedRequest(
				interaction.received,
				"duplicate_native_request",
				"Codex reused an interaction request ID before native settlement",
			)
		}
		return s.notificationGap(
			interaction.received,
			"duplicate_native_request",
			"Codex repeated an interaction request; the original reference remains authoritative",
		)
	}
	if interaction.threadID == s.ID() && interaction.turnID != "" &&
		!s.mainTurn.acceptRequest(interaction.turnID) {
		s.mu.Unlock()
		return s.unsupportedRequest(
			interaction.received,
			"stale_native_request",
			"Codex native request does not belong to the current session work",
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
	if interaction.blocking &&
		(interaction.threadID == s.ID() || s.mainTurn.activeTurnID() != "") {
		previous := eventenvelope.PreviousState(s.state)
		requiresAction := agent.StateRequiresAction
		event, stateErr := s.newEvent(
			interaction.received,
			interaction.method,
			"",
			agent.StateUpdatePayload{
				PreviousState: previous,
				SessionStatus: s.background.Snapshot(requiresAction),
			},
			interaction.startedAt,
			nil,
		)
		if stateErr != nil {
			s.mu.Unlock()
			return nil, stateErr
		}
		stateEvent = &event
		s.state = new(requiresAction)
	}
	requestedEvent, requestErr := s.newEvent(
		interaction.received,
		interaction.method,
		"",
		agent.InteractionRequestedPayload{
			Interaction: interaction.ref,
			Request:     request,
			Blocking:    interaction.blocking,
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
	if interaction.requestKey != "" {
		s.requestRefs[interaction.requestKey] = interaction.ref
	}
	s.mu.Unlock()
	requestedEvent = eventenvelope.CopyInteractionRequested(requestedEvent)
	if stateEvent == nil {
		return []agent.Event{requestedEvent}, nil
	}
	return []agent.Event{*stateEvent, requestedEvent}, nil
}

func (s *session) unsupportedRequest(
	received codex.Received,
	reason string,
	message string,
) ([]agent.Event, error) {
	request := received.Request
	rejected := false
	if request != nil {
		rejected = request.Handle().Reject(request.Context(), &codex.RPCError{
			Code:    -32602,
			Message: "Unsupported by the unified agent adapter",
		}) == nil
	}
	event, err := s.sessionErrorEvent(
		received,
		requestMethod(received),
		reason,
		message,
		map[string]any{"requestRejected": rejected},
	)
	if err != nil {
		return nil, err
	}
	switch reason {
	case "native_request_unsupported", "invalid_native_request", "permission_option_unsupported":
		return []agent.Event{s.nativeGap(received, "", requestMethod(received), reason), event}, nil
	}
	return []agent.Event{event}, nil
}

func (s *session) PendingInteractions() ([]agent.Event, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, adapterError(agent.ErrorClosed, agent.ErrorReasonSessionClosed, "session is closed", nil)
	}
	if s.recoveringLocked() {
		s.mu.Unlock()
		return nil, nil
	}
	var events []agent.Event
	for _, interaction := range sortedInteractions(s.interactions) {
		if interaction.admitted && interaction.slot.MayReturnToPending() && interaction.request.Handle().CanRetry() {
			events = append(events, interaction.requested)
		}
	}
	s.mu.Unlock()
	for index, event := range events {
		events[index] = eventenvelope.CopyInteractionRequested(event)
	}
	return events, nil
}

func (s *session) answerInteraction(
	ctx context.Context,
	ref agent.InteractionRef,
	answer agent.Answer,
) (agent.InteractionReceipt, error) {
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
	if s.recoveringLocked() {
		s.mu.Unlock()
		return agent.InteractionReceipt{Interaction: ref, Acceptance: configNotSent()}, recoveringError()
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
	if interaction.method == "item/tool/requestUserInput" && !s.tools.Elicitation {
		s.mu.Unlock()
		return agent.InteractionReceipt{}, adapterError(
			agent.ErrorUnsupported,
			agent.ErrorReasonElicitationToolDisabled,
			"Codex user-input requests are disabled for this session",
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
	if err := interaction.request.Handle().Err(); err != nil {
		return s.finishTerminalInteractionAndUnlock(interaction, err)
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
	s.mu.Unlock()

	answerErr := reply(ctx)

	s.mu.Lock()
	switch {
	case answerErr == nil:
		interaction.slot.CompleteSent(outcome)
	case answerOutcomeUnknown(answerErr):
		interaction.slot.CompleteTerminal(
			agent.InteractionFailed,
			agent.ErrorReasonAnswerOutcomeUnknown,
		)
	default:
		interaction.slot.ReleaseNotSent()
	}
	current := s.interactions[ref]
	if current != interaction {
		s.mu.Unlock()
		if answerErr != nil {
			return agent.InteractionReceipt{Interaction: ref}, nativeOperationError("answer", answerErr)
		}
		sent := true
		return agent.InteractionReceipt{
			Interaction: ref,
			Acceptance:  agent.Acceptance{Sent: &sent},
		}, nil
	}

	if answerErr != nil {
		if answerOutcomeUnknown(answerErr) {
			s.removeInteractionLocked(interaction)
			statePayload := s.interactionsSettledLocked()
			s.mu.Unlock()
			s.pushInteractionSettlement(
				interaction,
				agent.InteractionFailed,
				agent.ErrorReasonAnswerOutcomeUnknown,
				statePayload,
			)
			return agent.InteractionReceipt{Interaction: ref}, nativeOperationError("answer", answerErr)
		}
		if interactionStillLive(interaction) {
			s.mu.Unlock()
			sent := false
			return agent.InteractionReceipt{
				Interaction: ref,
				Acceptance:  agent.Acceptance{Sent: &sent},
			}, nativeOperationError("answer", answerErr)
		}
		outcome, reason := terminalInteractionOutcome(answerErr)
		if outcome == "" {
			outcome, reason = agent.InteractionExpired, agent.ErrorReasonNativeRequestEnded
		}
		s.removeInteractionLocked(interaction)
		statePayload := s.interactionsSettledLocked()
		s.mu.Unlock()
		s.pushInteractionSettlement(interaction, outcome, reason, statePayload)
		sent := false
		return agent.InteractionReceipt{
			Interaction: ref,
			Acceptance:  agent.Acceptance{Sent: &sent},
		}, nativeOperationError("answer", answerErr)
	}

	s.mu.Unlock()
	sent := true
	return agent.InteractionReceipt{
		Interaction: ref,
		Acceptance:  agent.Acceptance{Sent: &sent},
	}, nil
}

// finishTerminalInteractionAndUnlock requires s.mu held and releases it.
func (s *session) finishTerminalInteractionAndUnlock(
	interaction *pendingInteraction,
	cause error,
) (agent.InteractionReceipt, error) {
	outcome, reason := terminalInteractionOutcome(cause)
	if outcome == "" {
		s.mu.Unlock()
		return agent.InteractionReceipt{}, nativeOperationError("answer", cause)
	}
	interaction.slot.CompleteTerminal(outcome, reason)
	s.removeInteractionLocked(interaction)
	statePayload := s.interactionsSettledLocked()
	s.mu.Unlock()
	s.pushInteractionSettlement(interaction, outcome, reason, statePayload)
	sent := false
	return agent.InteractionReceipt{
		Interaction: interaction.ref,
		Acceptance:  agent.Acceptance{Sent: &sent},
	}, nativeOperationError("answer", cause)
}

func interactionReply(
	interaction *pendingInteraction,
	answer agent.Answer,
) (func(context.Context) error, agent.InteractionOutcome, error) {
	switch concrete := answer.(type) {
	case agent.PermissionAnswer:
		id := concrete.OptionID
		if concrete.Outcome == agent.PermissionCancelled {
			id = permissionCancel
			if interaction.choices[id] == nil {
				return nil, "", adapterError(
					agent.ErrorUnsupported,
					ErrorReasonPermissionCancelUnsupported,
					"this Codex permission request has no proven cancellation",
					nil,
				)
			}
		}
		reply := interaction.choices[id]
		if reply == nil {
			return nil, "", adapterError(
				agent.ErrorInvalidArgument,
				agent.ErrorReasonPermissionOptionNotOffered,
				"permission option was not offered by the native request",
				nil,
			)
		}
		if id == permissionCancel {
			return reply, agent.InteractionCancelled, nil
		}
		return reply, agent.InteractionAnswered, nil
	case agent.URLAnswer:
		return mcpActionReply(interaction.request, string(concrete.Outcome), nil)
	case agent.FormAnswer:
		if interaction.method == mcpElicitationMethod {
			return mcpActionReply(interaction.request, string(concrete.Outcome), concrete.Content)
		}
		if concrete.Outcome != agent.FormAccept {
			return nil, "", adapterError(
				agent.ErrorUnsupported,
				ErrorReasonFormOutcomeUnsupported,
				"Codex user-input decline and cancellation are not proven",
				nil,
			)
		}
		response, err := formResponse(interaction, concrete.Content)
		if err != nil {
			return nil, "", err
		}
		return func(ctx context.Context) error {
			return interaction.request.Answer(ctx, response)
		}, agent.InteractionAnswered, nil
	default:
		return nil, "", adapterError(
			agent.ErrorUnsupported,
			agent.ErrorReasonAnswerKindUnsupported,
			"answer kind is not supported for this Codex interaction",
			nil,
		)
	}
}

func formResponse(
	interaction *pendingInteraction,
	content map[string]any,
) (codextypes.ToolRequestUserInputResponse, error) {
	var response codextypes.ToolRequestUserInputResponse
	if _, present := content["answers"]; len(content) != 1 || !present {
		return response, adapterError(
			agent.ErrorInvalidArgument,
			agent.ErrorReasonInvalidFormAnswer,
			"form answer must contain only a native answers object",
			nil,
		)
	}
	raw, err := json.Marshal(content)
	if err != nil {
		return response, adapterError(
			agent.ErrorInvalidArgument,
			agent.ErrorReasonInvalidFormAnswer,
			"form answer cannot be encoded",
			err,
		)
	}
	if err := json.Unmarshal(raw, &response); err != nil || response.Answers == nil {
		return codextypes.ToolRequestUserInputResponse{}, adapterError(
			agent.ErrorInvalidArgument,
			agent.ErrorReasonInvalidFormAnswer,
			"form answer does not match the native response shape",
			err,
		)
	}
	if len(response.UnknownFields) != 0 {
		return codextypes.ToolRequestUserInputResponse{}, adapterError(
			agent.ErrorInvalidArgument,
			agent.ErrorReasonInvalidFormAnswer,
			"form answer contains unsupported response fields",
			nil,
		)
	}
	for questionID, answer := range response.Answers {
		if _, known := interaction.questions[questionID]; !known {
			return codextypes.ToolRequestUserInputResponse{}, adapterError(
				agent.ErrorInvalidArgument,
				agent.ErrorReasonUnknownFormQuestion,
				"form answer uses a question ID not present in the native request",
				nil,
			)
		}
		if len(answer.UnknownFields) != 0 {
			return codextypes.ToolRequestUserInputResponse{}, adapterError(
				agent.ErrorInvalidArgument,
				agent.ErrorReasonInvalidFormAnswer,
				"form answer contains unsupported question fields",
				nil,
			)
		}
		if answer.Answers == nil {
			return codextypes.ToolRequestUserInputResponse{}, adapterError(
				agent.ErrorInvalidArgument,
				agent.ErrorReasonInvalidFormAnswer,
				"form answers must be string arrays",
				nil,
			)
		}
	}
	return response, nil
}

func (s *session) resolveInteraction(received codex.Received) ([]agent.Event, error) {
	event := received.Event
	if event == nil {
		return nil, nil
	}
	data, ok := event.Data.(*codextypes.ServerRequestResolvedNotification)
	if !ok {
		return nil, invalidNativeEvent(event.Method)
	}
	key := resolvedRequestIDKey(data.RequestID)
	if key == "" {
		return nil, nil
	}

	s.mu.Lock()
	ref := s.requestRefs[key]
	interaction := s.interactions[ref]
	if interaction == nil || interaction.threadID != data.ThreadID {
		s.mu.Unlock()
		return nil, nil
	}
	s.removeInteractionLocked(interaction)
	statePayload := s.interactionsSettledLocked()
	s.mu.Unlock()

	at := time.Now().UTC()
	result := interaction.slot.Resolve(
		interactionledger.Result{
			Outcome: agent.InteractionCancelled,
			Reason:  "native_resolved",
		},
		"native_resolved",
	)
	return s.interactionSettlementEvents(
		received,
		interaction,
		result.Outcome,
		result.Reason,
		at,
		statePayload,
	)
}

func (s *session) closedInteractionEvents(
	interactions []*pendingInteraction,
	outcome agent.InteractionOutcome,
	reason string,
	at time.Time,
) []agent.Event {
	events := make([]agent.Event, 0, len(interactions))
	for _, interaction := range interactions {
		result := interaction.slot.Resolve(
			interactionledger.Result{Outcome: outcome, Reason: reason},
			reason,
		)
		settled, err := s.interactionSettlementEvents(
			interaction.received,
			interaction,
			result.Outcome,
			result.Reason,
			at,
			nil,
		)
		if err == nil {
			events = append(events, settled...)
		}
	}
	return events
}

func (s *session) interactionSettlementEvents(
	received codex.Received,
	interaction *pendingInteraction,
	outcome agent.InteractionOutcome,
	reason string,
	at time.Time,
	statePayload *agent.StateUpdatePayload,
) ([]agent.Event, error) {
	closed, err := s.interactionClosedEvent(
		received,
		interaction,
		outcome,
		reason,
		at,
		nil,
	)
	if err != nil || statePayload == nil {
		return []agent.Event{closed}, err
	}
	stateEvent, err := s.stateUpdateEvent(
		received,
		*statePayload,
		at,
		interaction.turnID,
	)
	if err != nil {
		return nil, err
	}
	return []agent.Event{closed, stateEvent}, nil
}

func (s *session) interactionClosedEvent(
	received codex.Received,
	interaction *pendingInteraction,
	outcome agent.InteractionOutcome,
	reason string,
	at time.Time,
	extras map[string]any,
) (agent.Event, error) {
	meta := interactionCloseMeta(interaction)
	maps.Copy(meta, extras)
	return s.newEvent(
		received,
		interaction.method,
		"",
		agent.InteractionClosedPayload{
			Interaction: interaction.ref,
			Outcome:     outcome,
			Reason:      reason,
		},
		at,
		meta,
	)
}

func (s *session) stateUpdateEvent(
	received codex.Received,
	payload agent.StateUpdatePayload,
	at time.Time,
	turnID string,
) (agent.Event, error) {
	extras := map[string]any(nil)
	if turnID != "" {
		extras = map[string]any{"turnId": turnID}
	}
	return s.newEvent(received, requestMethod(received), "", payload, at, extras)
}

func (s *session) pushInteractionSettlement(
	interaction *pendingInteraction,
	outcome agent.InteractionOutcome,
	reason string,
	statePayload *agent.StateUpdatePayload,
) {
	at := time.Now().UTC()
	events, err := s.interactionSettlementEvents(
		interaction.received,
		interaction,
		outcome,
		reason,
		at,
		statePayload,
	)
	if err != nil {
		return
	}
	_ = s.pushEvents(events)
}

func interactionCloseMeta(interaction *pendingInteraction) map[string]any {
	meta := make(map[string]any, 1)
	if encoded, err := json.Marshal(interaction.request.ID()); err == nil {
		meta["requestId"] = json.RawMessage(encoded)
	}
	return meta
}

func (s *session) interactionsSettledLocked() *agent.StateUpdatePayload {
	if s.state == nil || *s.state != agent.StateRequiresAction ||
		s.blockingInteractionsLocked() != 0 {
		return nil
	}
	previous := *s.state
	next := agent.StateIdle
	if s.mainTurn.activeTurnID() != "" || s.mainTurn.inputAwaitingEvidence() {
		next = agent.StateRunning
	}
	s.state = new(next)
	return &agent.StateUpdatePayload{
		PreviousState: previous,
		SessionStatus: s.background.Snapshot(next),
	}
}

func (s *session) blockingInteractionsLocked() int {
	count := 0
	for _, interaction := range s.interactions {
		if interaction.blocking {
			count++
		}
	}
	return count
}

func (s *session) removeInteractionLocked(interaction *pendingInteraction) {
	delete(s.interactions, interaction.ref)
	if s.requestRefs[interaction.requestKey] == interaction.ref {
		delete(s.requestRefs, interaction.requestKey)
	}
}

func (s *session) clearInteractionsLocked() []*pendingInteraction {
	interactions := sortedInteractions(s.interactions)
	s.interactions = make(map[agent.InteractionRef]*pendingInteraction)
	s.requestRefs = make(map[string]agent.InteractionRef)
	return interactions
}

func (s *session) takeTurnInteractionsLocked(turnID string) []*pendingInteraction {
	selected := make(map[agent.InteractionRef]*pendingInteraction)
	for ref, interaction := range s.interactions {
		if interaction.threadID != s.ID() || interaction.turnID != turnID {
			continue
		}
		selected[ref] = interaction
		delete(s.interactions, ref)
		if s.requestRefs[interaction.requestKey] == ref {
			delete(s.requestRefs, interaction.requestKey)
		}
	}
	return sortedInteractions(selected)
}

func (s *session) takeIdleTurnInteractionsLocked(threadID string) []*pendingInteraction {
	selected := make(map[agent.InteractionRef]*pendingInteraction)
	for ref, interaction := range s.interactions {
		// Standalone MCP elicitations have no turn to expire at idle.
		if interaction.threadID != threadID || interaction.turnID == "" {
			continue
		}
		selected[ref] = interaction
		delete(s.interactions, ref)
		if s.requestRefs[interaction.requestKey] == ref {
			delete(s.requestRefs, interaction.requestKey)
		}
	}
	return sortedInteractions(selected)
}

func (s *session) takeAllInteractionsLocked() []*pendingInteraction {
	interactions := sortedInteractions(s.interactions)
	s.interactions = make(map[agent.InteractionRef]*pendingInteraction)
	s.requestRefs = make(map[string]agent.InteractionRef)
	return interactions
}

func sortedInteractions(
	interactions map[agent.InteractionRef]*pendingInteraction,
) []*pendingInteraction {
	result := make([]*pendingInteraction, 0, len(interactions))
	for _, interaction := range interactions {
		result = append(result, interaction)
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].sequence < result[j].sequence
	})
	return result
}

func commandApprovalChoices(
	request codex.IncomingRequest,
	params *codextypes.CommandExecutionRequestApprovalParams,
) ([]agent.PermissionOption, map[string]func(context.Context) error, bool) {
	decisions, present := params.AvailableDecisions.Get()
	if !present {
		decisions = []codextypes.CommandExecutionApprovalDecision{
			commandDecision(codextypes.CommandExecutionApprovalDecisionValueAccept),
			commandDecision(codextypes.CommandExecutionApprovalDecisionValueDecline),
		}
	}
	options := make([]agent.PermissionOption, 0, len(decisions))
	choices := make(map[string]func(context.Context) error, len(decisions))
	seen := make(map[string]struct{}, len(decisions))
	for index, decision := range decisions {
		canonical, err := json.Marshal(decision)
		if err != nil || decision.Unknown != nil {
			return nil, nil, false
		}
		if _, duplicate := seen[string(canonical)]; duplicate {
			return nil, nil, false
		}
		seen[string(canonical)] = struct{}{}

		var option agent.PermissionOption
		approve := false
		switch {
		case decision.Value != nil:
			switch *decision.Value {
			case codextypes.CommandExecutionApprovalDecisionValueAccept:
				option = permissionOption("allow-once", "Allow once", agent.PermissionAllow, agent.PermissionScopeOnce)
				approve = true
			case codextypes.CommandExecutionApprovalDecisionValueAcceptForSession:
				option = permissionOption("allow-session", "Allow for this session", agent.PermissionAllow, agent.PermissionScopeSession)
				approve = true
			case codextypes.CommandExecutionApprovalDecisionValueDecline:
				option = permissionOption("reject-once", "Reject once", agent.PermissionReject, agent.PermissionScopeOnce)
			case codextypes.CommandExecutionApprovalDecisionValueCancel:
				option = permissionOption(permissionCancel, "Cancel", agent.PermissionCancel, "")
			default:
				return nil, nil, false
			}
		case decision.AcceptWithExecpolicyAmendment != nil:
			prefix := decision.AcceptWithExecpolicyAmendment.AcceptWithExecpolicyAmendment.ExecpolicyAmendment
			option = permissionOption(
				"native-decision-"+strconv.Itoa(index),
				fmt.Sprintf("Allow command prefix %q", prefix),
				agent.PermissionAllow,
				agent.PermissionScopeAlways,
			)
			approve = true
		case decision.ApplyNetworkPolicyAmendment != nil:
			policy := decision.ApplyNetworkPolicyAmendment.
				ApplyNetworkPolicyAmendment.NetworkPolicyAmendment
			switch policy.Action {
			case codextypes.NetworkPolicyRuleActionAllow:
				option = permissionOption(
					"native-decision-"+strconv.Itoa(index),
					"Allow network access to "+strconv.Quote(policy.Host),
					agent.PermissionAllow,
					agent.PermissionScopeAlways,
				)
				approve = true
			case codextypes.NetworkPolicyRuleActionDeny:
				option = permissionOption(
					"native-decision-"+strconv.Itoa(index),
					"Deny network access to "+strconv.Quote(policy.Host),
					agent.PermissionReject,
					agent.PermissionScopeAlways,
				)
			default:
				return nil, nil, false
			}
		default:
			return nil, nil, false
		}
		if _, duplicate := choices[option.OptionID]; duplicate {
			return nil, nil, false
		}
		options = append(options, option)
		captured := decision
		capturedApprove := approve
		choices[option.OptionID] = func(ctx context.Context) error {
			response := &codextypes.CommandExecutionRequestApprovalResponse{
				Decision: captured,
			}
			approval := codex.ApprovalOptions{CommandExecution: response}
			if capturedApprove {
				return request.Approve(ctx, approval)
			}
			return request.Deny(ctx, approval)
		}
	}
	return options, choices, len(options) != 0
}

func fileChangeApprovalChoices(
	request codex.IncomingRequest,
) ([]agent.PermissionOption, map[string]func(context.Context) error) {
	type choice struct {
		option   agent.PermissionOption
		decision codextypes.FileChangeApprovalDecision
		approve  bool
	}
	items := []choice{
		{permissionOption("allow-once", "Allow once", agent.PermissionAllow, agent.PermissionScopeOnce), codextypes.FileChangeApprovalDecisionAccept, true},
		{permissionOption("allow-session", "Allow for this session", agent.PermissionAllow, agent.PermissionScopeSession), codextypes.FileChangeApprovalDecisionAcceptForSession, true},
		{permissionOption("reject-once", "Reject once", agent.PermissionReject, agent.PermissionScopeOnce), codextypes.FileChangeApprovalDecisionDecline, false},
		{permissionOption(permissionCancel, "Cancel", agent.PermissionCancel, ""), codextypes.FileChangeApprovalDecisionCancel, false},
	}
	options := make([]agent.PermissionOption, 0, len(items))
	choices := make(map[string]func(context.Context) error, len(items))
	for _, item := range items {
		options = append(options, item.option)
		response := &codextypes.FileChangeRequestApprovalResponse{Decision: item.decision}
		approval := codex.ApprovalOptions{FileChange: response}
		if item.approve {
			choices[item.option.OptionID] = func(ctx context.Context) error {
				return request.Approve(ctx, approval)
			}
		} else {
			choices[item.option.OptionID] = func(ctx context.Context) error {
				return request.Deny(ctx, approval)
			}
		}
	}
	return options, choices
}

func permissionOption(
	id string,
	name string,
	kind agent.PermissionOptionKind,
	scope agent.PermissionScope,
) agent.PermissionOption {
	return agent.PermissionOption{OptionID: id, Name: name, Kind: kind, Scope: scope}
}

func commandDecision(
	value codextypes.CommandExecutionApprovalDecisionValue,
) codextypes.CommandExecutionApprovalDecision {
	result := codextypes.CommandExecutionApprovalDecision{}
	selected := value
	result.Value = &selected
	return result
}

func requestIDKey(id codex.ID) string {
	if value, ok := id.StringValue(); ok {
		return requestKeyForValues(&value, nil)
	}
	if value, ok := id.Integer(); ok {
		return requestKeyForValues(nil, &value)
	}
	return ""
}

func resolvedRequestIDKey(id codextypes.RequestID) string {
	return requestKeyForValues(id.Value, id.Integer)
}

func requestKeyForValues(stringValue *string, integerValue *int64) string {
	if stringValue != nil {
		return "s:" + *stringValue
	}
	if integerValue != nil {
		return "i:" + strconv.FormatInt(*integerValue, 10)
	}
	return ""
}

func interactionStillLive(interaction *pendingInteraction) bool {
	return interaction.request.Handle().Err() == nil &&
		interaction.request.Context().Err() == nil
}

func answerOutcomeUnknown(err error) bool {
	var answerErr *codex.AnswerError
	return errors.As(err, &answerErr) && answerErr.Dispatch == codex.OutcomeUnknown
}

func requestMethod(received codex.Received) string {
	if received.Event != nil {
		return received.Event.Method
	}
	if received.Request != nil {
		return received.Request.Method()
	}
	return ""
}

func terminalInteractionOutcome(err error) (agent.InteractionOutcome, string) {
	switch {
	case errors.Is(err, codex.ErrRequestExpired):
		return agent.InteractionExpired, "native_request_expired"
	case errors.Is(err, codex.ErrRequestCanceled):
		return agent.InteractionCancelled, "native_request_canceled"
	case errors.Is(err, codex.ErrRequestResolved):
		return agent.InteractionCancelled, "native_resolved"
	case errors.Is(err, codex.ErrRequestAnswered):
		return agent.InteractionCancelled, "native_request_answered"
	case errors.Is(err, codex.ErrClosed):
		return agent.InteractionCancelled, "native_request_closed"
	default:
		return "", ""
	}
}
