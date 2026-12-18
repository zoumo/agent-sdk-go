package agentcodex

import (
	"crypto/rand"
	"encoding/json"
	"strconv"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventenvelope"
	"github.com/zoumo/agent-sdk-go/client/codex"
	codextypes "github.com/zoumo/agent-sdk-go/client/codex/types"
)

func (s *session) observedBatch(received codex.Received, events []agent.Event) ([]agent.Event, error) {
	var raw json.RawMessage
	if received.Kind == codex.ReceivedEvent || received.Kind == codex.ReceivedRequest {
		raw = received.Raw
	}
	batch, err := s.nativeEvents.Batch(raw, events)
	if err == nil && len(batch) != 0 && batch[0].Type() == agent.EventSessionNativeEvent && batch[0].Meta == nil {
		batch[0].Meta = map[string]any{"codex": s.eventMeta(received, "", nil)}
	}
	return batch, err
}

func (s *session) convertReceived(received codex.Received) ([]agent.Event, error) {
	switch received.Kind {
	case codex.ReceivedEvent:
		return s.convertEvent(received)
	case codex.ReceivedRequest:
		return s.convertRequest(received)
	case codex.ReceivedObservation:
		return s.nativeObservation(received)
	default:
		return nil, nil
	}
}

func (s *session) convertEvent(received codex.Received) ([]agent.Event, error) {
	event := received.Event
	if event == nil {
		return nil, nil
	}
	if event.DecodeError != nil {
		return nil, adapterError(
			agent.ErrorUnavailable,
			ErrorReasonEventDecodeFailed,
			"decode native Codex event",
			event.DecodeError,
		)
	}
	switch event.Method {
	case "item/plan/delta", "turn/plan/updated":
		return nil, nil
	}

	if received.Source.ThreadID != "" && received.Source.ThreadID != s.ID() {
		switch event.Method {
		case "turn/completed", "thread/status/changed":
			return s.childLifecycle(received)
		case "item/agentMessage/delta":
			return s.agentMessageDelta(received)
		case "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
			return s.reasoningDelta(received)
		case "item/commandExecution/outputDelta", "item/fileChange/outputDelta":
			return s.toolOutputDelta(received)
		case "item/started":
			return s.itemStarted(received)
		case "item/completed":
			return s.itemCompleted(received)
		case "error":
			return s.nativeError(received)
		case "serverRequest/resolved":
			return s.resolveInteraction(received)
		default:
			return s.unsupportedNativeEvent(received, "", event.Method, "")
		}
	}
	source := received.Source
	commandKey := toolIdentityKey{threadID: source.ThreadID, turnID: source.TurnID, itemID: source.ItemID}
	continuation := isCommandContinuation(received)
	settled, carried := s.carriedCommands[commandKey]
	if settled && continuation && s.overlap.delivered != nil {
		return nil, nil
	}
	rejectCommand := carried && (settled || !continuation) && mainTurnScopedNotification(event.Method)
	if !rejectCommand && event.Method == "item/completed" && s.overlap.turns[received.Source.TurnID] {
		return s.itemCompleted(received)
	}
	if rejectCommand || mainTurnScopedNotification(event.Method) &&
		!s.acceptsMainTurnContent(source.TurnID) && (!continuation || !s.pendingCommand(commandKey)) {
		return s.notificationGap(
			received,
			"stale_native_turn",
			"Codex notification does not belong to the current session work",
		)
	}

	switch event.Method {
	case "turn/started":
		return s.turnStarted(received)
	case "turn/completed":
		return s.turnCompleted(received)
	case "thread/status/changed":
		return s.threadStatusChanged(received)
	case "item/agentMessage/delta":
		return s.agentMessageDelta(received)
	case "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
		return s.reasoningDelta(received)
	case "item/reasoning/summaryPartAdded":
		return s.unsupportedNativeEvent(received, "", event.Method, "")
	case "item/commandExecution/outputDelta", "item/fileChange/outputDelta":
		return s.toolOutputDelta(received)
	case "item/started":
		return s.itemStarted(received)
	case "item/completed":
		return s.itemCompleted(received)
	case "thread/name/updated":
		return s.threadNameUpdated(received)
	case "thread/tokenUsage/updated":
		return s.tokenUsageUpdated(received)
	case "thread/settings/updated":
		return s.notificationGap(
			received,
			"config_options_unsupported",
			"Codex settings expose current values but no selectable option catalog",
		)
	case "thread/archived", "thread/unarchived":
		return s.unsupportedNativeEvent(received, "", event.Method, "")
	case "serverRequest/resolved":
		return s.resolveInteraction(received)
	case "error":
		return s.nativeError(received)
	default:
		return s.unsupportedNativeEvent(received, "", event.Method, "")
	}
}

func isCommandContinuation(received codex.Received) bool {
	source := received.Source
	if source.ThreadID == "" || source.TurnID == "" || source.ItemID == "" {
		return false
	}
	switch received.Event.Method {
	case "item/commandExecution/outputDelta":
		return true
	case "item/completed":
		data, ok := received.Event.Data.(*codextypes.ItemCompletedNotification)
		return ok && data.Item.CommandExecution != nil && data.Item.CommandExecution.ID == source.ItemID &&
			commandFinished(data.Item.CommandExecution.Status)
	default:
		return false
	}
}

func commandFinished(status codextypes.CommandExecutionStatus) bool {
	switch status {
	case codextypes.CommandExecutionStatusCompleted, codextypes.CommandExecutionStatusFailed, codextypes.CommandExecutionStatusDeclined:
		return true
	default:
		return false
	}
}

func (s *session) pendingCommand(key toolIdentityKey) bool {
	identity, ok := s.lookupToolIdentity(key)
	return ok && key.threadID == s.id && identity.kind == agent.ToolKindExecute
}

func mainTurnScopedNotification(method string) bool {
	switch method {
	case "item/agentMessage/delta",
		"item/reasoning/summaryTextDelta",
		"item/reasoning/textDelta",
		"item/reasoning/summaryPartAdded",
		"item/commandExecution/outputDelta",
		"item/fileChange/outputDelta",
		"item/started",
		"item/completed":
		return true
	default:
		return false
	}
}

func (s *session) nativeObservation(received codex.Received) ([]agent.Event, error) {
	observation := received.Observation
	if observation == nil {
		return nil, nil
	}
	if observation.Reason == "parent-confirmed" &&
		observation.ThreadID != "" && observation.ParentThreadID != "" {
		s.parentMu.Lock()
		s.parents[observation.ThreadID] = observation.ParentThreadID
		s.parentMu.Unlock()
	}
	switch observation.Reason {
	case "member-confirmed", "parent-confirmed":
		// Successful lineage observations are represented on the child events
		// they qualify. Other observations are explicit non-fatal gaps below.
		return nil, nil
	}
	extras := map[string]any{
		"observationReason": observation.Reason,
		"threadId":          observation.ThreadID,
	}
	if observation.ParentThreadID != "" {
		extras["parentThreadId"] = observation.ParentThreadID
	}
	event, err := s.sessionErrorEvent(
		received,
		observation.Method,
		"native_observation",
		"Codex SDK observation: "+observation.Reason,
		extras,
	)
	if err != nil {
		return nil, err
	}
	return []agent.Event{event}, nil
}

func (s *session) parentThread(threadID string) string {
	if threadID == "" {
		return ""
	}
	s.parentMu.RLock()
	defer s.parentMu.RUnlock()
	return s.parents[threadID]
}

func (s *session) acceptsMainTurnContent(turnID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mainTurn.acceptsContent(turnID)
}

func (s *session) turnStarted(received codex.Received) ([]agent.Event, error) {
	data, ok := received.Event.Data.(*codextypes.TurnStartedNotification)
	if !ok || data.Turn.ID == "" {
		return nil, invalidNativeEvent(received.Event.Method)
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, nil
	}
	if !s.mainTurn.observeStarted(data.Turn.ID, data.Turn.StartedAt.ValueOr(0)) {
		s.mu.Unlock()
		return s.notificationGap(
			received,
			"stale_native_turn",
			"Codex turn start does not belong to the current session work",
		)
	}
	previous := eventenvelope.PreviousState(s.state)
	s.mainTurn.nativeActive = ""
	running := agent.StateRunning
	if s.blockingInteractionsLocked() != 0 {
		running = agent.StateRequiresAction
	}
	if s.mainTurn.repeatsRecoveredRunning(previous, running) {
		s.mu.Unlock()
		return nil, nil
	}
	s.state = new(running)
	status := s.background.Snapshot(running)
	s.mu.Unlock()

	payload := agent.StateUpdatePayload{
		PreviousState: previous,
		SessionStatus: status,
	}
	event, err := s.newEvent(
		received,
		received.Event.Method,
		"",
		payload,
		optionalSeconds(data.Turn.StartedAt),
		nil,
	)
	if err != nil {
		return nil, err
	}
	return []agent.Event{event}, nil
}

func (s *session) turnCompleted(received codex.Received) ([]agent.Event, error) {
	data, ok := received.Event.Data.(*codextypes.TurnCompletedNotification)
	if !ok || data.Turn.ID == "" {
		return nil, invalidNativeEvent(received.Event.Method)
	}
	at := optionalSeconds(data.Turn.CompletedAt)

	s.mu.Lock()
	if !s.mainTurn.observeCompleted(data.Turn.ID, data.Turn.StartedAt.ValueOr(0), data.Turn.CompletedAt.ValueOr(0)) {
		s.mu.Unlock()
		return s.notificationGap(
			received,
			"stale_native_turn",
			"Codex turn completion does not belong to the current session work",
		)
	}
	previous := eventenvelope.PreviousState(s.state)
	s.mainTurn.nativeActive = ""
	interactions := s.takeThreadInteractionsLocked(s.id, data.Turn.ID, false)
	nextState := agent.StateIdle
	if s.mainTurn.inputAwaitingEvidence() || s.mainTurn.activeTurnID() != "" {
		nextState = agent.StateRunning
	}
	if s.blockingInteractionsLocked() != 0 {
		nextState = agent.StateRequiresAction
	}
	s.state = new(nextState)
	status := s.background.Snapshot(nextState)
	s.mu.Unlock()

	events := s.closedInteractionEvents(
		interactions,
		agent.InteractionExpired,
		"turn_completed",
		at,
	)
	var observed *agent.ObservedError
	if turnError, present := data.Turn.Error.Get(); present {
		observed = &agent.ObservedError{Message: turnError.Message}
	}
	payload := agent.StateUpdatePayload{
		PreviousState: previous,
		SessionStatus: status,
		StopReason:    string(data.Turn.Status),
		Error:         observed,
	}
	stateEvent, err := s.newEvent(
		received,
		received.Event.Method,
		"",
		payload,
		at,
		nil,
	)
	if err != nil {
		return nil, err
	}
	return append(events, stateEvent), nil
}

func (s *session) childLifecycle(received codex.Received) ([]agent.Event, error) {
	events := []agent.Event{s.nativeGap(received, "", received.Event.Method, "")}
	at := time.Now().UTC()
	turnID := ""
	outcome, reason := agent.InteractionExpired, "thread_idle"
	if received.Event.Method == "turn/completed" {
		data, ok := received.Event.Data.(*codextypes.TurnCompletedNotification)
		if !ok || data.Turn.ID == "" {
			return events, nil
		}
		turnID, reason = data.Turn.ID, "turn_completed"
		at = optionalSeconds(data.Turn.CompletedAt)
	} else {
		var data struct {
			Status codextypes.ThreadStatus `json:"status"`
		}
		if err := json.Unmarshal(received.Event.Params, &data); err != nil {
			return s.unsupportedNativeEvent(received, "", received.Event.Method, "")
		}
		switch {
		case data.Status.NotLoaded != nil, data.Status.SystemError != nil:
			outcome, reason = agent.InteractionCancelled, "thread_unavailable"
		case data.Status.Idle == nil:
			return events, nil
		}
	}
	s.mu.Lock()
	pending := s.takeThreadInteractionsLocked(received.Source.ThreadID, turnID, outcome == agent.InteractionCancelled)
	if len(pending) == 0 {
		s.mu.Unlock()
		return events, nil
	}
	state := s.interactionsSettledLocked()
	s.mu.Unlock()
	events = append(events, s.closedInteractionEvents(pending, outcome, reason, at)...)
	if state != nil {
		update, err := s.stateUpdateEvent(received, *state, at, turnID)
		if err != nil {
			return nil, err
		}
		events = append(events, update)
	}
	return events, nil
}

func (s *session) threadStatusChanged(received codex.Received) ([]agent.Event, error) {
	var data struct {
		Status codextypes.ThreadStatus `json:"status"`
	}
	if err := json.Unmarshal(received.Event.Params, &data); err != nil {
		return nil, invalidNativeEvent(received.Event.Method)
	}
	var state *agent.SessionState
	var nativeActive agent.SessionState
	stopReason := ""
	switch {
	case data.Status.Active != nil:
		nativeActive = agent.StateRunning
		if len(data.Status.Active.ActiveFlags) != 0 {
			nativeActive = agent.StateRequiresAction
		}
		state = &nativeActive
	case data.Status.Idle != nil:
		idle := agent.StateIdle
		state = &idle
	case data.Status.NotLoaded != nil:
		stopReason = "notLoaded"
	case data.Status.SystemError != nil:
		stopReason = "systemError"
	case data.Status.Unknown != nil:
		stopReason = "unknown"
	default:
		return nil, invalidNativeEvent(received.Event.Method)
	}

	rootThreadID := s.ID()
	s.mu.Lock()
	previous := eventenvelope.PreviousState(s.state)
	if state != nil && *state == agent.StateRunning &&
		s.blockingInteractionsLocked() != 0 {
		requiresAction := agent.StateRequiresAction
		state = &requiresAction
	}
	if state != nil && s.mainTurn.repeatsRecoveredRunning(previous, *state) {
		s.mu.Unlock()
		return nil, nil
	}
	var interactions []*pendingInteraction
	idleObserved := state != nil && *state == agent.StateIdle
	if idleObserved && s.mainTurn.awaitingStart() {
		// Thread status carries no turn ID. It cannot settle an accepted
		// submission whose own start or completion has yet to be observed.
		s.mu.Unlock()
		return nil, nil
	}
	if idleObserved {
		s.mainTurn.observeIdle()
		interactions = s.takeThreadInteractionsLocked(rootThreadID, "", false)
		if s.blockingInteractionsLocked() != 0 {
			requiresAction := agent.StateRequiresAction
			state = &requiresAction
		}
	} else if state == nil {
		interactions = s.takeAllInteractionsLocked()
	}
	s.mainTurn.nativeActive = nativeActive
	s.state = cloneState(state)
	status := s.background.Snapshot(eventenvelope.PreviousState(state))
	s.mu.Unlock()
	outcome := agent.InteractionCancelled
	reason := "thread_unavailable"
	if idleObserved {
		outcome = agent.InteractionExpired
		reason = "thread_idle"
	}
	events := s.closedInteractionEvents(
		interactions,
		outcome,
		reason,
		time.Now().UTC(),
	)
	event, err := s.newEvent(
		received,
		received.Event.Method,
		"",
		agent.StateUpdatePayload{
			PreviousState: previous,
			SessionStatus: status,
			StopReason:    stopReason,
		},
		time.Now().UTC(),
		nil,
	)
	if err != nil {
		return nil, err
	}
	return append(events, event), nil
}

func (s *session) agentMessageDelta(received codex.Received) ([]agent.Event, error) {
	data, ok := received.Event.Data.(*codextypes.AgentMessageDeltaNotification)
	if !ok || data.ItemID == "" || data.TurnID == "" {
		return nil, invalidNativeEvent(received.Event.Method)
	}
	event, err := s.newEvent(
		received,
		received.Event.Method,
		data.ItemID,
		agent.MessageChunk{
			MessageID: data.ItemID,
			Content: []agent.ContentBlock{
				{Text: &agent.ContentBlockText{Text: data.Delta}},
			},
		},
		time.Now().UTC(),
		nil,
	)
	if err != nil {
		return nil, err
	}
	return []agent.Event{event}, nil
}

func (s *session) reasoningDelta(received codex.Received) ([]agent.Event, error) {
	var data itemDeltaNotification
	if err := json.Unmarshal(received.Event.Params, &data); err != nil {
		return nil, invalidNativeEvent(received.Event.Method)
	}
	if data.ItemID == "" || data.TurnID == "" || data.Delta == "" {
		return nil, invalidNativeEvent(received.Event.Method)
	}
	event, err := s.newEvent(
		received,
		received.Event.Method,
		data.ItemID,
		agent.ThinkingChunk{
			MessageID: data.ItemID,
			Content: []agent.ContentBlock{
				{Text: &agent.ContentBlockText{Text: data.Delta}},
			},
		},
		time.Now().UTC(),
		nil,
	)
	if err != nil {
		return nil, err
	}
	return []agent.Event{event}, nil
}

func (s *session) toolOutputDelta(received codex.Received) ([]agent.Event, error) {
	var data itemDeltaNotification
	if err := json.Unmarshal(received.Event.Params, &data); err != nil {
		return nil, invalidNativeEvent(received.Event.Method)
	}
	if data.ItemID == "" || data.TurnID == "" || data.Delta == "" {
		return nil, invalidNativeEvent(received.Event.Method)
	}
	event, err := s.newEvent(
		received,
		received.Event.Method,
		data.ItemID,
		agent.ToolChunkPayload{
			ToolCallID: data.ItemID,
			Content: []agent.ContentBlock{
				{Text: &agent.ContentBlockText{Text: data.Delta}},
			},
		},
		time.Now().UTC(),
		nil,
	)
	if err != nil {
		return nil, err
	}
	return []agent.Event{event}, nil
}

func (s *session) itemStarted(received codex.Received) ([]agent.Event, error) {
	data, ok := received.Event.Data.(*codextypes.ItemStartedNotification)
	if !ok {
		return nil, invalidNativeEvent(received.Event.Method)
	}
	item := data.Item
	switch {
	case item.UserMessage != nil,
		item.AgentMessage != nil,
		item.Reasoning != nil,
		item.Plan != nil:
		return nil, nil
	default:
		tool, known := unifiedCodexTool(item)
		if !known {
			return s.itemGap(received, item)
		}
		return s.toolCall(received, data.StartedAtMs, tool)
	}
}

func (s *session) itemCompleted(received codex.Received) ([]agent.Event, error) {
	data, ok := received.Event.Data.(*codextypes.ItemCompletedNotification)
	if !ok {
		return nil, invalidNativeEvent(received.Event.Method)
	}
	item := data.Item
	switch {
	case item.UserMessage != nil:
		return s.userMessage(received, data.CompletedAtMs, item.UserMessage)
	case item.AgentMessage != nil:
		return s.agentMessage(received, data.CompletedAtMs, item.AgentMessage)
	case item.Reasoning != nil:
		return s.reasoningMessage(received, data.CompletedAtMs, item.Reasoning)
	case item.Plan != nil:
		return nil, nil
	default:
		tool, known := unifiedCodexTool(item)
		if !known {
			return s.itemGap(received, item)
		}
		return s.toolResult(received, data.CompletedAtMs, tool)
	}
}

func (s *session) userMessage(
	received codex.Received,
	completedAtMs int64,
	item *codextypes.UserMessageThreadItem,
) ([]agent.Event, error) {
	if item.ID == "" || len(item.Content) == 0 {
		return nil, invalidNativeEvent(received.Event.Method)
	}
	content := make([]agent.ContentBlock, 0, len(item.Content))
	var events []agent.Event
	for _, input := range item.Content {
		if input.Text == nil || len(input.Unknown) != 0 {
			if len(events) == 0 {
				events = append(events, s.nativeGap(received, item.ID, "userMessage", userInputType(input)))
			}
			continue
		}
		content = append(content, agent.ContentBlock{
			Text: &agent.ContentBlockText{Text: input.Text.Text},
		})
	}
	if len(content) == 0 {
		return events, nil
	}
	event, err := s.newEvent(
		received,
		received.Event.Method,
		item.ID,
		agent.UserMessage{MessageID: item.ID, Content: content},
		unixMilliOrNow(completedAtMs),
		nil,
	)
	if err != nil {
		return events, err
	}
	return append(events, event), nil
}

func (s *session) agentMessage(
	received codex.Received,
	completedAtMs int64,
	item *codextypes.AgentMessageThreadItem,
) ([]agent.Event, error) {
	if item.ID == "" {
		return nil, invalidNativeEvent(received.Event.Method)
	}
	phase := ""
	if value, present := item.Phase.Get(); present {
		phase = string(value)
	}
	event, err := s.newEvent(
		received,
		received.Event.Method,
		item.ID,
		agent.AgentMessage{
			MessageID: item.ID,
			Content: []agent.ContentBlock{
				{Text: &agent.ContentBlockText{Text: item.Text}},
			},
			Phase: phase,
		},
		unixMilliOrNow(completedAtMs),
		nil,
	)
	if err != nil {
		return nil, err
	}
	return []agent.Event{event}, nil
}

func (s *session) reasoningMessage(
	received codex.Received,
	completedAtMs int64,
	item *codextypes.ReasoningThreadItem,
) ([]agent.Event, error) {
	if item.ID == "" {
		return nil, invalidNativeEvent(received.Event.Method)
	}
	parts, present := item.Summary.Get()
	if !present || len(parts) == 0 {
		parts, present = item.Content.Get()
	}
	if !present || len(parts) == 0 {
		// Codex can complete a reasoning item without exposing any text.
		return nil, nil
	}
	content := make([]agent.ContentBlock, 0, len(parts))
	for _, text := range parts {
		content = append(content, agent.ContentBlock{
			Text: &agent.ContentBlockText{Text: text},
		})
	}
	event, err := s.newEvent(
		received,
		received.Event.Method,
		item.ID,
		agent.AgentThinking{MessageID: item.ID, Content: content},
		unixMilliOrNow(completedAtMs),
		nil,
	)
	if err != nil {
		return nil, err
	}
	return []agent.Event{event}, nil
}

func (s *session) threadNameUpdated(received codex.Received) ([]agent.Event, error) {
	var data threadNameNotification
	if err := json.Unmarshal(received.Event.Params, &data); err != nil {
		return nil, invalidNativeEvent(received.Event.Method)
	}
	if data.ThreadName == nil || *data.ThreadName == "" {
		return s.unsupportedNativeEvent(received, "", received.Event.Method, "")
	}
	title := *data.ThreadName
	event, err := s.newEvent(
		received,
		received.Event.Method,
		"",
		agent.InfoUpdatePayload{Title: &title},
		time.Now().UTC(),
		nil,
	)
	if err != nil {
		return nil, err
	}
	return []agent.Event{event}, nil
}

func (s *session) tokenUsageUpdated(received codex.Received) ([]agent.Event, error) {
	var data tokenUsageNotification
	if err := json.Unmarshal(received.Event.Params, &data); err != nil {
		return nil, invalidNativeEvent(received.Event.Method)
	}
	observedAt := time.Now().UTC()
	threadID := data.ThreadID
	if threadID == "" {
		threadID = received.Source.ThreadID
	}
	payload, reason := projectTokenUsage(data.TokenUsage, threadID, s.ID(), observedAt)
	if reason != "" {
		return s.unsupportedNativeEvent(received, "", received.Event.Method, reason)
	}
	window, _ := nativeContextWindow(data.TokenUsage.ModelContextWindow)
	event, err := s.newEvent(
		received,
		received.Event.Method,
		"",
		payload,
		observedAt,
		map[string]any{"modelContextWindow": window},
	)
	if err != nil {
		return nil, err
	}
	return []agent.Event{event}, nil
}

func (s *session) nativeError(received codex.Received) ([]agent.Event, error) {
	data, ok := received.Event.Data.(*codextypes.ErrorNotification)
	if !ok || data.Error.Message == "" {
		return nil, invalidNativeEvent(received.Event.Method)
	}
	event, err := s.newEvent(
		received,
		received.Event.Method,
		"",
		agent.SessionErrorPayload{
			Message: data.Error.Message,
			Reason:  "native_error",
		},
		time.Now().UTC(),
		map[string]any{"willRetry": data.WillRetry},
	)
	if err != nil {
		return nil, err
	}
	return []agent.Event{event}, nil
}

func (s *session) itemGap(
	received codex.Received,
	item codextypes.ThreadItem,
) ([]agent.Event, error) {
	itemType, itemID := threadItemIdentity(item)
	return s.unsupportedNativeEvent(received, itemID, itemType, "")
}

func (s *session) unsupportedNativeEvent(
	received codex.Received,
	itemID string,
	nativeType string,
	nativeSubtype string,
) ([]agent.Event, error) {
	return []agent.Event{s.nativeGap(received, itemID, nativeType, nativeSubtype)}, nil
}

func (s *session) nativeGap(received codex.Received, itemID, nativeType, nativeSubtype string) agent.Event {
	meta := s.eventMeta(received, requestMethod(received), map[string]any{
		"nativeType": nativeType, "nativeSubtype": nativeSubtype, "itemId": itemID,
	})
	return eventenvelope.NativeGap(time.Time{}, map[string]any{"codex": meta})
}

func (s *session) notificationGap(
	received codex.Received,
	reason string,
	message string,
) ([]agent.Event, error) {
	event, err := s.sessionErrorEvent(
		received,
		requestMethod(received),
		reason,
		message,
		nil,
	)
	if err != nil {
		return nil, err
	}
	if reason == "config_options_unsupported" {
		method := requestMethod(received)
		return []agent.Event{s.nativeGap(received, "", method, ""), event}, nil
	}
	return []agent.Event{event}, nil
}

func (s *session) sessionErrorEvent(
	received codex.Received,
	method string,
	reason string,
	message string,
	extras map[string]any,
) (agent.Event, error) {
	return s.newEvent(
		received,
		method,
		"",
		agent.SessionErrorPayload{Message: message, Reason: reason},
		time.Now().UTC(),
		extras,
	)
}

func (s *session) newEvent(
	received codex.Received,
	method string,
	itemID string,
	payload agent.Payload,
	eventTime time.Time,
	extras map[string]any,
) (agent.Event, error) {
	codexMeta := s.eventMeta(received, method, extras)
	sessionID := s.ID()
	if itemID != "" {
		if received.Source.ItemID == "" {
			codexMeta["itemId"] = itemID
		}
		child := received.Source.ThreadID
		if child == sessionID {
			child = ""
		}
		itemID = codexItemID(child, received.Source.TurnID, itemID)
	}
	event, err := (eventenvelope.Envelope{SessionID: sessionID}).Event(
		itemID,
		payload,
		eventTime,
		map[string]any{"codex": codexMeta},
	)
	return event, err
}

func (s *session) eventMeta(received codex.Received, method string, extras map[string]any) map[string]any {
	if method == "" {
		method = requestMethod(received)
	}
	codexMeta := map[string]any{"method": method}
	if received.Source.ThreadID != "" {
		codexMeta["sourceThreadId"] = received.Source.ThreadID
	}
	if received.Source.ThreadID != "" && received.Source.ThreadID != s.ID() {
		if parentThreadID := s.parentThread(received.Source.ThreadID); parentThreadID != "" {
			codexMeta["parentThreadId"] = parentThreadID
		}
	}
	if received.Source.TurnID != "" {
		codexMeta["turnId"] = received.Source.TurnID
	}
	if received.Source.ItemID != "" {
		codexMeta["itemId"] = received.Source.ItemID
	}
	if received.Event != nil {
		var rootTurn codextypes.Optional[string]
		switch data := received.Event.Data.(type) {
		case *codextypes.TurnStartedNotification:
			rootTurn = data.Turn.RootTurnID
		case *codextypes.TurnCompletedNotification:
			rootTurn = data.Turn.RootTurnID
		}
		if root, present := rootTurn.Get(); present {
			codexMeta["rootTurnId"] = root
		}
	}
	if received.Request != nil {
		if encoded, err := json.Marshal(received.Request.ID()); err == nil {
			codexMeta["requestId"] = json.RawMessage(encoded)
		}
	}
	for key, value := range extras {
		if _, reserved := codexMeta[key]; reserved {
			if (key != "turnId" && key != "itemId") || codexMeta[key] != "" {
				continue
			}
		}
		codexMeta[key] = value
	}
	return codexMeta
}

func codexItemID(child, turn, item string) string {
	if turn == "" {
		return rand.Text()
	}
	return eventenvelope.Coordinate(child, turn, item)
}

func optionalSeconds(value codextypes.Optional[int64]) time.Time {
	seconds, ok := value.Get()
	if !ok || seconds <= 0 {
		return time.Now().UTC()
	}
	return time.Unix(seconds, 0).UTC()
}

func unixMilliOrNow(value int64) time.Time {
	if value <= 0 {
		return time.Now().UTC()
	}
	return time.UnixMilli(value).UTC()
}

func invalidNativeEvent(method string) error {
	return adapterError(
		agent.ErrorUnavailable,
		ErrorReasonInvalidNativeEvent,
		"invalid native Codex event: "+method,
		nil,
	)
}

func cloneState(value *agent.SessionState) *agent.SessionState {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}

func toolStatus(value string) string {
	switch value {
	case "inProgress":
		return "in_progress"
	case "completed", "failed", "declined":
		return value
	default:
		return "unknown"
	}
}

func userInputType(input codextypes.UserInput) string {
	switch {
	case input.Image != nil:
		return string(input.Image.Type)
	case input.LocalImage != nil:
		return string(input.LocalImage.Type)
	case input.Audio != nil:
		return string(input.Audio.Type)
	case input.LocalAudio != nil:
		return string(input.LocalAudio.Type)
	case input.Skill != nil:
		return string(input.Skill.Type)
	case input.Mention != nil:
		return string(input.Mention.Type)
	default:
		var tagged struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal(input.Unknown, &tagged)
		return tagged.Type
	}
}

func threadItemIdentity(item codextypes.ThreadItem) (string, string) {
	switch {
	case item.UserMessage != nil:
		return "userMessage", item.UserMessage.ID
	case item.HookPrompt != nil:
		return "hookPrompt", item.HookPrompt.ID
	case item.AgentMessage != nil:
		return "agentMessage", item.AgentMessage.ID
	case item.FunctionCallOutput != nil:
		return "functionCallOutput", item.FunctionCallOutput.ID
	case item.Plan != nil:
		return "plan", item.Plan.ID
	case item.Reasoning != nil:
		return "reasoning", item.Reasoning.ID
	case item.CommandExecution != nil:
		return "commandExecution", item.CommandExecution.ID
	case item.FileChange != nil:
		return "fileChange", item.FileChange.ID
	case item.MCPToolCall != nil:
		return "mcpToolCall", item.MCPToolCall.ID
	case item.DynamicToolCall != nil:
		return "dynamicToolCall", item.DynamicToolCall.ID
	case item.CollabAgentToolCall != nil:
		return "collabAgentToolCall", item.CollabAgentToolCall.ID
	case item.SubAgentActivity != nil:
		return "subAgentActivity", item.SubAgentActivity.ID
	case item.WebSearch != nil:
		return "webSearch", item.WebSearch.ID
	case item.ImageView != nil:
		return "imageView", item.ImageView.ID
	case item.Sleep != nil:
		return "sleep", item.Sleep.ID
	case item.ImageGeneration != nil:
		return "imageGeneration", item.ImageGeneration.ID
	case item.EnteredReviewMode != nil:
		return "enteredReviewMode", item.EnteredReviewMode.ID
	case item.ExitedReviewMode != nil:
		return "exitedReviewMode", item.ExitedReviewMode.ID
	case item.ContextCompaction != nil:
		return "contextCompaction", item.ContextCompaction.ID
	case len(item.Unknown) != 0:
		var tagged struct {
			Type string `json:"type"`
			ID   string `json:"id"`
		}
		_ = json.Unmarshal(item.Unknown, &tagged)
		return tagged.Type, tagged.ID
	default:
		return "", ""
	}
}

type itemDeltaNotification struct {
	ThreadID string `json:"threadId"`
	TurnID   string `json:"turnId"`
	ItemID   string `json:"itemId"`
	Delta    string `json:"delta"`
}

type threadNameNotification struct {
	ThreadID   string  `json:"threadId"`
	ThreadName *string `json:"threadName"`
}

type tokenUsageNotification struct {
	ThreadID   string            `json:"threadId"`
	TurnID     string            `json:"turnId"`
	TokenUsage tokenUsagePayload `json:"tokenUsage"`
}

type tokenUsagePayload struct {
	Total              json.RawMessage `json:"total"`
	Last               json.RawMessage `json:"last"`
	ModelContextWindow json.RawMessage `json:"modelContextWindow"`
}

func projectTokenUsage(
	value tokenUsagePayload,
	threadID string,
	mainThreadID string,
	observedAt time.Time,
) (agent.UsageUpdatePayload, string) {
	if threadID != "" && threadID != mainThreadID {
		return agent.UsageUpdatePayload{}, "child_token_usage"
	}
	var payload agent.UsageUpdatePayload
	if last, ok := nativeTokenCount(value.Last); ok {
		context := &agent.ContextUsagePayload{
			State:      agent.ContextUsageAvailable,
			ObservedAt: observedAt,
			UsedTokens: &last,
		}
		if window, ok := nativeContextWindow(value.ModelContextWindow); ok {
			context.WindowTokens = window
		}
		payload.Context = context
	}
	if total, ok := nativeTokenCount(value.Total); ok {
		payload.Totals = &agent.TotalsPayload{
			Scope:       agent.UsageScopeSession,
			Coverage:    agent.UsageCoverageMain,
			TotalTokens: &total,
		}
	}
	if payload.Context == nil && payload.Totals == nil {
		return agent.UsageUpdatePayload{}, "invalid_token_usage"
	}
	return payload, ""
}

func nativeTokenCount(raw json.RawMessage) (int64, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	var members map[string]json.RawMessage
	if json.Unmarshal(raw, &members) != nil {
		return 0, false
	}
	value, ok := members["totalTokens"]
	if !ok {
		return 0, false
	}
	var number json.Number
	if json.Unmarshal(value, &number) != nil {
		return 0, false
	}
	count, err := strconv.ParseInt(number.String(), 10, 64)
	if err != nil || count < 0 {
		return 0, false
	}
	return count, true
}

func nativeContextWindow(raw json.RawMessage) (*int64, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	var value json.Number
	if json.Unmarshal(raw, &value) != nil {
		return nil, false
	}
	window, err := strconv.ParseInt(value.String(), 10, 64)
	if err != nil || window <= 0 {
		return nil, false
	}
	return &window, true
}
