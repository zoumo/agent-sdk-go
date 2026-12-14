package antigravity

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventenvelope"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventstream"
	"github.com/zoumo/agent-sdk-go/agent/internal/interactionledger"
	native "github.com/zoumo/agent-sdk-go/client/antigravity"
)

type interaction struct {
	ref        agent.InteractionRef
	sequence   uint64
	workID     string
	kind       agent.InteractionKind
	slot       interactionledger.Slot
	permission *native.PermissionRequest
	form       *native.ElicitationRequest
	options    map[string]bool
}

func (s *session) projectPermission(request *native.PermissionRequest, raw json.RawMessage) error {
	entry := &interaction{kind: agent.InteractionPermission, permission: request, options: make(map[string]bool)}
	payload := agent.InteractionRequest{
		Kind: entry.kind, Title: request.ToolCall.Title, ToolCallID: request.ToolCall.ToolCallID,
	}
	partial := false
	for _, option := range request.Options {
		var kind agent.PermissionOptionKind
		switch option.Kind {
		case "allow_once":
			kind = agent.PermissionAllow
		case "reject_once":
			kind = agent.PermissionReject
		default:
			partial = true
			continue
		}
		payload.Options = append(payload.Options, agent.PermissionOption{
			OptionID: option.ID, Name: option.Name, Kind: kind, Scope: agent.PermissionScopeOnce,
		})
		entry.options[option.ID] = true
	}
	if request.SessionID != s.ID() {
		entry.cancel()
		return nil
	}
	if payload.Validate() != nil {
		entry.cancel()
		return s.unmapped(raw)
	}
	return s.registerInteraction(entry, payload, raw, partial)
}

func (s *session) projectForm(request *native.ElicitationRequest, raw json.RawMessage) error {
	entry := &interaction{kind: agent.InteractionForm, form: request}
	payload := agent.InteractionRequest{Kind: entry.kind, Message: request.Message}
	if request.SessionID != s.ID() {
		entry.cancel()
		return nil
	}
	if decodeJSON(request.RequestedSchema, &payload.RequestedSchema) != nil || payload.Validate() != nil {
		entry.cancel()
		return s.unmapped(raw)
	}
	return s.registerInteraction(entry, payload, raw, false)
}

func (s *session) registerInteraction(entry *interaction, request agent.InteractionRequest, raw json.RawMessage, partial bool) error {
	var events []agent.Event
	if partial {
		events = append(events, eventenvelope.NativeGap(time.Time{}, nil))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.interrupting {
		entry.cancel()
		return s.publishNative(raw, events)
	}
	if s.workID == "" && s.writing != nil && s.writing.write.Started() {
		// A request can arrive before the transport wakes the prompt writer.
		s.workID = s.writing.id
	}
	if s.workID == "" {
		entry.cancel()
		return s.publishNative(raw, events)
	}
	ref, sequence, err := s.ledger.Allocate()
	if err != nil {
		entry.cancel()
		return s.unmapped(raw)
	}
	entry.ref, entry.sequence, entry.workID = ref, sequence, s.workID
	event, err := s.event(agent.InteractionRequestedPayload{Interaction: ref, Request: request, Blocking: true})
	if err != nil {
		entry.cancel()
		return s.unmapped(raw)
	}
	s.interactions[ref] = entry
	return s.publishNative(raw, append(events, event))
}

func (entry *interaction) cancel() {
	if entry.permission != nil {
		_ = entry.permission.Cancel()
	} else {
		_ = entry.form.Cancel()
	}
}

func (entry *interaction) withdrawAnswer() bool {
	if entry.permission != nil {
		return entry.permission.WithdrawAnswer()
	}
	return entry.form.WithdrawAnswer()
}

func (s *session) Answer(ctx context.Context, ref agent.InteractionRef, answer agent.Answer) (agent.InteractionReceipt, error) {
	receipt := agent.InteractionReceipt{Interaction: ref, Acceptance: agent.Acceptance{Sent: new(false)}}
	s.mu.Lock()
	entry, err := s.admitAnswer(ctx, ref, answer)
	s.mu.Unlock()
	if err != nil {
		return receipt, err
	}

	written := make(chan error, 1)
	go func() { //nolint:contextcheck // Answer settlement outlives caller ctx so slot/event state finishes cleanly.
		written <- s.settleAnswer(entry)
	}()
	select {
	case err = <-written:
	case <-ctx.Done():
		select {
		case err = <-written:
		default:
			receipt.Acceptance.Sent = nil
			return receipt, &agent.Error{
				Code: agent.ErrorOutcomeUnknown, Reason: agent.ErrorReasonAnswerOutcomeUnknown,
				Message: "Antigravity answer write was not confirmed", Cause: ctx.Err(),
			}
		}
	}
	if err != nil {
		if errors.Is(err, native.ErrAnswerWithdrawn) {
			return receipt, err
		}
		receipt.Acceptance.Sent = nil
		return receipt, err
	}
	receipt.Acceptance.Sent = new(true)
	return receipt, nil
}

// admitAnswer runs under the session lock. Native answer handles only submit
// locally here, leaving the potentially blocking reply write outside the lock.
func (s *session) admitAnswer(ctx context.Context, ref agent.InteractionRef, answer agent.Answer) (*interaction, error) {
	if s.closed {
		return nil, closedError()
	}
	if ref == "" {
		return nil, invalidArgument(agent.ErrorReasonInvalidInteractionRef, "interaction reference is required")
	}
	entry := s.interactions[ref]
	if entry == nil || entry.workID != s.workID || entry.slot.State() != interactionledger.Pending {
		return nil, interactionNotPending(nil)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	concrete, err := agent.MatchAnswer(entry.kind, answer)
	if err != nil {
		return nil, err
	}
	if err := entry.submit(concrete); err != nil {
		if errors.Is(err, native.ErrInteractionResolved) {
			entry.slot.CompleteTerminal(agent.InteractionExpired, agent.ErrorReasonNativeRequestEnded)
			return nil, interactionNotPending(err)
		}
		return nil, err
	}
	entry.slot.Claim()
	return entry, nil
}

func (entry *interaction) submit(answer agent.Answer) error {
	switch answer := answer.(type) {
	case agent.PermissionAnswer:
		if answer.Outcome == agent.PermissionCancelled {
			return entry.permission.Cancel()
		}
		if !entry.options[answer.OptionID] {
			return invalidArgument(agent.ErrorReasonPermissionOptionNotOffered, "permission option was not offered")
		}
		return entry.permission.Select(answer.OptionID)
	case agent.FormAnswer:
		switch answer.Outcome {
		case agent.FormDecline:
			return entry.form.Decline()
		case agent.FormCancel:
			return entry.form.Cancel()
		case agent.FormAccept:
			fields, err := formFields(answer.Content)
			if err != nil {
				return err
			}
			return entry.form.Accept(fields)
		}
	}
	return invalidArgument(agent.ErrorReasonUnsupportedAnswer, "Antigravity does not support this answer")
}

func formFields(content map[string]any) (map[string]any, error) {
	data, err := json.Marshal(content)
	var fields map[string]any
	if err != nil || decodeJSON(data, &fields) != nil {
		return nil, invalidArgument(agent.ErrorReasonInvalidFormAnswer, "form fields are not JSON encodable")
	}
	for key, value := range fields {
		switch value := value.(type) {
		case string, bool, json.Number:
		case []any:
			items := make([]string, 0, len(value))
			for _, item := range value {
				text, ok := item.(string)
				if !ok {
					return nil, invalidArgument(agent.ErrorReasonInvalidFormAnswer, "form lists must contain strings")
				}
				items = append(items, text)
			}
			fields[key] = items
		default:
			return nil, invalidArgument(agent.ErrorReasonInvalidFormAnswer, "form fields must be scalar or string lists")
		}
	}
	return fields, nil
}

func interactionNotPending(cause error) error {
	return &agent.Error{
		Code: agent.ErrorFailedPrecondition, Reason: agent.ErrorReasonInteractionNotPending,
		Message: "Antigravity interaction is not pending in this session", Cause: cause,
	}
}

func (s *session) settleAnswer(entry *interaction) error {
	var err error
	if entry.permission != nil {
		err = entry.permission.WaitSent(context.Background())
	} else {
		err = entry.form.WaitSent(context.Background())
	}
	if errors.Is(err, native.ErrAnswerWithdrawn) {
		return interactionNotPending(err)
	}
	if err == nil {
		entry.slot.CompleteSent(agent.InteractionAnswered)
	} else {
		entry.slot.CompleteTerminal(agent.InteractionFailed, agent.ErrorReasonAnswerOutcomeUnknown)
	}

	s.mu.Lock()
	if !s.closed && s.interactions[entry.ref] == entry {
		delete(s.interactions, entry.ref)
		event, eventErr := s.interactionClosed(entry, agent.ErrorReasonNativeRequestEnded)
		if eventErr == nil {
			eventErr = s.stream.Publish([]agent.Event{event})
		}
		if eventErr != nil {
			s.mu.Unlock()
			return eventErr
		}
	}
	s.mu.Unlock()
	if err != nil {
		return &agent.Error{
			Code: agent.ErrorOutcomeUnknown, Reason: agent.ErrorReasonAnswerOutcomeUnknown,
			Message: "Antigravity answer write was not confirmed", Cause: err,
		}
	}
	return nil
}

func (s *session) interactionClosed(entry *interaction, reason string) (agent.Event, error) {
	result := entry.slot.Resolve(
		interactionledger.Result{Outcome: agent.InteractionExpired, Reason: reason}, "answer_sent",
	)
	return s.event(agent.InteractionClosedPayload{
		Interaction: entry.ref, Outcome: result.Outcome, Reason: result.Reason,
	})
}

func interactionsBySequence(a, b *interaction) int {
	return cmp.Compare(a.sequence, b.sequence)
}

func (s *session) expireInteractionEventsLocked(events []agent.Event, reason string) []agent.Event {
	var expired []*interaction
	for ref, entry := range s.interactions {
		if entry.workID == s.workID && !s.interrupting {
			continue
		}
		if entry.slot.State() == interactionledger.Answering {
			if !s.interrupting || !entry.withdrawAnswer() {
				continue
			}
			entry.slot.CompleteTerminal(agent.InteractionExpired, reason)
		}
		delete(s.interactions, ref)
		expired = append(expired, entry)
	}
	slices.SortFunc(expired, interactionsBySequence)
	for _, entry := range expired {
		if entry.slot.State() == interactionledger.Pending {
			entry.cancel()
		}
	}
	for _, entry := range expired {
		event, err := s.interactionClosed(entry, reason)
		if err != nil {
			events = append(events, eventenvelope.NativeGap(time.Time{}, nil))
			continue
		}
		events = append(events, event)
	}
	return events
}

func (s *session) closeInteractionEvents(end eventstream.End) []agent.Event {
	s.mu.Lock()
	remaining := make([]*interaction, 0, len(s.interactions))
	for _, entry := range s.interactions {
		remaining = append(remaining, entry)
	}
	clear(s.interactions)
	s.mu.Unlock()
	slices.SortFunc(remaining, interactionsBySequence)
	events := make([]agent.Event, 0, len(remaining))
	reason := agent.ErrorReasonSessionTerminated
	if end.Explicit {
		reason = agent.ErrorReasonSessionClosed
	}
	for _, entry := range remaining {
		if event, err := s.interactionClosed(entry, reason); err == nil {
			events = append(events, event)
		}
	}
	return events
}
