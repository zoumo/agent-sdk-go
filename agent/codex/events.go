package agentcodex

import (
	"crypto/rand"
	"encoding/json"
	"path/filepath"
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
	if event.Method == "item/completed" && s.overlap.turns[source.TurnID] && (!carried || continuation) {
		return s.itemCompleted(received)
	}
	if settled && continuation && s.overlap.delivered != nil {
		return nil, nil
	}
	rejectCommand := carried && (settled || !continuation) && mainTurnScopedNotification(event.Method)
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
			commandFinished(string(data.Item.CommandExecution.Status))
	default:
		return false
	}
}

func commandFinished(status string) bool {
	switch status {
	case "completed", "failed", "declined":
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

func (s *session) commitOverlapStateLocked() (agent.SessionState, agent.SessionState) {
	previous := eventenvelope.PreviousState(s.state)
	if resumed := s.overlap.state; resumed != nil {
		s.state = resumed
		s.overlap.state = nil
	}
	return previous, eventenvelope.PreviousState(s.state)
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
	previous, current := s.commitOverlapStateLocked()
	status := s.background.Snapshot(current)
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
	previous, current := s.commitOverlapStateLocked()
	interactions := s.takeThreadInteractionsLocked(s.id, data.Turn.ID, false)
	status := s.background.Snapshot(current)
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
	s.mu.Unlock()
	return append(events, s.closedInteractionEvents(pending, outcome, reason, at)...), nil
}

func (s *session) threadStatusChanged(received codex.Received) ([]agent.Event, error) {
	var data struct {
		Status codextypes.ThreadStatus `json:"status"`
	}
	if err := json.Unmarshal(received.Event.Params, &data); err != nil {
		return nil, invalidNativeEvent(received.Event.Method)
	}
	state, stopReason := rootStatus(data.Status)
	s.mu.Lock()
	previous := eventenvelope.PreviousState(s.state)
	var interactions []*pendingInteraction
	idleObserved := state == agent.StateIdle
	if idleObserved && !s.mainTurn.awaitingStart() {
		s.mainTurn.observeIdle()
		interactions = s.takeThreadInteractionsLocked(s.id, "", false)
	} else if state == agent.StateUnknown {
		interactions = s.interactions.Take(nil)
	}
	s.overlap.state = nil
	s.state = &state
	status := s.background.Snapshot(state)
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
	item := parseThreadItem(data.Item)
	switch {
	case item.tool != nil:
		return s.toolCall(received, data.StartedAtMs, item)
	case item.nativeType == "userMessage", item.nativeType == "agentMessage", item.nativeType == "reasoning", item.nativeType == "plan":
		return nil, nil
	default:
		return s.unsupportedNativeEvent(received, item.id, item.nativeType, "")
	}
}

func (s *session) itemCompleted(received codex.Received) ([]agent.Event, error) {
	data, ok := received.Event.Data.(*codextypes.ItemCompletedNotification)
	if !ok {
		return nil, invalidNativeEvent(received.Event.Method)
	}
	item := parseThreadItem(data.Item)
	if item.tool != nil {
		return s.toolResult(received, data.CompletedAtMs, item)
	}
	return s.completeThreadMessage(received, data.CompletedAtMs, item)
}

func (s *session) completeThreadMessage(received codex.Received, completedAtMs int64, item parsedThreadItem) ([]agent.Event, error) {
	var events []agent.Event
	var payload agent.Payload
	switch item.nativeType {
	case "userMessage", "agentMessage":
		if item.id == "" || len(item.textContent) == 0 && item.unsupportedInput == nil {
			return nil, invalidNativeEvent(received.Event.Method)
		}
		if item.unsupportedInput != nil {
			events = append(events, s.nativeGap(received, item.id, item.nativeType, *item.unsupportedInput))
			if len(item.textContent) == 0 {
				return events, nil
			}
		}
		payload = item.textMessage()
	case "reasoning":
		if item.id == "" {
			return nil, invalidNativeEvent(received.Event.Method)
		}
		if len(item.reasoningParts) == 0 {
			return nil, nil
		}
		payload = thinkingMessage(item.id, item.reasoningParts)
	case "plan":
		return nil, nil
	default:
		return s.unsupportedNativeEvent(received, item.id, item.nativeType, "")
	}
	var extras map[string]any
	if item.nativeType == "userMessage" {
		extras = map[string]any{"nativeType": item.nativeType}
		if item.clientID != "" {
			extras["clientId"] = item.clientID
		}
	}
	event, err := s.newEvent(received, received.Event.Method, item.id, payload, unixMilliOrNow(completedAtMs), extras)
	if err != nil {
		return events, err
	}
	return append(events, event), nil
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
	meta := map[string]any{"codex": codexMeta}
	if home := s.nativeDomain(); home != "" {
		meta["nativeHome"] = home
	}
	event, err := (eventenvelope.Envelope{SessionID: sessionID}).Event(
		itemID,
		payload,
		eventTime,
		meta,
	)
	return event, err
}

func (s *session) nativeDomain() string {
	home := s.serverInfo.CodexHome
	if !filepath.IsAbs(home) {
		return ""
	}
	return filepath.Clean(home)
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

func rootStatus(status codextypes.ThreadStatus) (agent.SessionState, string) {
	switch {
	case status.Active != nil:
		for _, flag := range status.Active.ActiveFlags {
			switch flag {
			case codextypes.ThreadActiveFlagWaitingOnApproval, codextypes.ThreadActiveFlagWaitingOnUserInput:
				return agent.StateRequiresAction, ""
			}
		}
		return agent.StateRunning, ""
	case status.Idle != nil:
		return agent.StateIdle, ""
	case status.NotLoaded != nil:
		return agent.StateUnknown, "notLoaded"
	case status.SystemError != nil:
		return agent.StateUnknown, "systemError"
	default:
		return agent.StateUnknown, "unknown"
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
	if last := nativeTokenCount(nativeTokenFields(value.Last)["totalTokens"]); last != nil {
		context := &agent.ContextUsagePayload{
			State:      agent.ContextUsageAvailable,
			ObservedAt: observedAt,
			UsedTokens: last,
		}
		if window, ok := nativeContextWindow(value.ModelContextWindow); ok {
			context.WindowTokens = window
		}
		payload.Context = context
	}
	fields := nativeTokenFields(value.Total)
	if total := nativeTokenCount(fields["totalTokens"]); total != nil {
		payload.Totals = &agent.TotalsPayload{
			Scope:            agent.UsageScopeSession,
			Coverage:         agent.UsageCoverageMain,
			TotalTokens:      total,
			CacheReadTokens:  nativeTokenCount(fields["cachedInputTokens"]),
			CacheWriteTokens: nativeTokenCount(fields["cacheWriteInputTokens"]),
		}
	}
	if payload.Context == nil && payload.Totals == nil {
		return agent.UsageUpdatePayload{}, "invalid_token_usage"
	}
	return payload, ""
}

func nativeTokenFields(raw json.RawMessage) map[string]json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	var members map[string]json.RawMessage
	if json.Unmarshal(raw, &members) != nil {
		return nil
	}
	return members
}

func nativeTokenCount(value json.RawMessage) *int64 {
	var number json.Number
	if json.Unmarshal(value, &number) != nil {
		return nil
	}
	count, err := strconv.ParseInt(number.String(), 10, 64)
	if err != nil || count < 0 {
		return nil
	}
	return &count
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
