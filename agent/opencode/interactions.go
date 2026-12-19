package agentopencode

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventstream"
	"github.com/zoumo/agent-sdk-go/agent/internal/interactionledger"
	"github.com/zoumo/agent-sdk-go/agent/internal/telemetry"
	"github.com/zoumo/agent-sdk-go/client/opencode"
)

type interaction struct {
	slot            interactionledger.Slot
	answerDone      chan struct{} // current Answer attempt, guarded by session.mu
	admitted        bool
	kind            agent.InteractionKind
	owner, id, work string
	permission      *opencode.PermissionRequest
	title           string
	metadata        *map[string]any
	fields          []formField
}

func (s *session) foregroundLocked() agent.SessionState {
	for _, entry := range s.requests {
		if entry.owner == s.id {
			return agent.StateRequiresAction
		}
	}
	return s.state
}

func (s *session) register(e *opencode.Event) agent.Payload {
	var req agent.InteractionRequest
	entry := &interaction{owner: owner(e)}
	switch e.Type {
	case "permission.asked":
		var p opencode.PermissionRequest
		if json.Unmarshal(e.Data, &p) != nil || p.SessionID != entry.owner || p.ID == "" || p.Action == "" || p.Resources == nil {
			return nil
		}
		entry.permission = &p
		entry.id = p.ID
		req.Kind = agent.InteractionPermission
		req.Title = p.Action
		details := strings.Join(p.Resources, "\n")
		if p.Message != nil {
			details = strings.TrimSpace(*p.Message + "\n" + details)
		}
		if details != "" {
			req.Content = content(details)
		}
		if p.Source != nil {
			if source, err := p.Source.AsPermissionSource0(); err == nil && source.Type == "tool" {
				req.ToolCallID = source.ID
			}
		}
		req.Options = []agent.PermissionOption{
			{OptionID: "once", Name: "Allow once", Kind: agent.PermissionAllow, Scope: agent.PermissionScopeOnce},
		}
	case "form.created":
		// Recv requires an object in data. Only routeGlobalForm strips it.
		if e.Data == nil {
			return agent.SessionErrorPayload{
				Reason:  "mcp_elicitation_unattributed",
				Message: "OpenCode did not identify the calling session for an MCP elicitation. Resolve it in the native client.",
			}
		}
		var data struct {
			Form struct {
				ID, SessionID, Title string
				Metadata             *map[string]any
				Fields               []formField
			}
		}
		if json.Unmarshal(e.Data, &data) != nil || data.Form.SessionID != entry.owner || data.Form.ID == "" {
			return unsupportedForm()
		}
		entry.metadata = data.Form.Metadata
		if entry.metadata != nil && (*entry.metadata)["kind"] == "question" && !s.tools.Elicitation {
			return agent.SessionErrorPayload{Reason: agent.ErrorReasonElicitationToolDisabled, Message: "OpenCode question tool is disabled"}
		}
		entry.id = data.Form.ID
		entry.fields = data.Form.Fields
		entry.title = data.Form.Title
		req.Kind = agent.InteractionForm
		req.Message = data.Form.Title
		req.RequestedSchema = formSchema(entry.fields)
		if req.RequestedSchema == nil || req.Message == "" {
			return unsupportedForm()
		}
	}
	if req.Validate() != nil {
		return nil
	}
	entry.kind = req.Kind
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.requests {
		if existing.owner == entry.owner && existing.id == entry.id && existing.kind == entry.kind {
			return nil
		}
	}
	ref, _, err := s.ledger.Allocate()
	if err != nil {
		return nil
	}
	entry.work = s.executionID
	if entry.owner != s.id {
		entry.work = s.childWork[entry.owner]
	}
	s.requests[ref] = entry
	return agent.InteractionRequestedPayload{Interaction: ref, Request: req, Blocking: true}
}

func (s *session) settlement(e *opencode.Event) agent.Payload {
	var data struct{ ID, RequestID string }
	if json.Unmarshal(e.Data, &data) != nil {
		return nil
	}
	sessionID := owner(e)
	kind, id := agent.InteractionForm, data.ID
	outcome := agent.InteractionAnswered
	switch e.Type {
	case "permission.replied":
		kind, id = agent.InteractionPermission, data.RequestID
	case "form.cancelled":
		outcome = agent.InteractionCancelled
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for ref, entry := range s.requests {
		if entry.owner == sessionID && entry.id == id && entry.kind == kind {
			return s.closeLocked(ref, outcome)
		}
	}
	return nil
}

func (s *session) closeLocked(ref agent.InteractionRef, outcome agent.InteractionOutcome) agent.InteractionClosedPayload {
	s.requests[ref].slot.CompleteTerminal(outcome, "")
	s.retireLocked(ref)
	return agent.InteractionClosedPayload{Interaction: ref, Outcome: outcome}
}

func (s *session) retireLocked(ref agent.InteractionRef) {
	s.closing[ref] = s.requests[ref]
	delete(s.requests, ref)
}

func (s *session) closeInteractionEvents(end eventstream.End) []agent.Event {
	// BeginClose has stopped admission and canceled native operations.
	// Let any in-flight Answer finish publishing its own settlement first.
	s.answers.Wait()
	reason := agent.ErrorReasonSessionTerminated
	if end.Explicit {
		reason = agent.ErrorReasonSessionClosed
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// A full backlog can stop delivery mid-batch. Resolve the remaining
	// closures with their recorded terminal outcomes before ending the stream.
	maps.Copy(s.requests, s.closing)
	clear(s.closing)
	var events []agent.Event
	for ref, entry := range s.requests {
		delete(s.requests, ref)
		if !entry.admitted {
			continue
		}
		result := entry.slot.Resolve(interactionledger.Result{Outcome: agent.InteractionExpired, Reason: reason}, "")
		payload := agent.InteractionClosedPayload{Interaction: ref, Outcome: result.Outcome, Reason: result.Reason}
		event, err := s.source.Event("", payload, time.Time{}, s.childMeta(entry.owner))
		if err == nil {
			events = append(events, event)
		}
	}
	s.pending.Add(int64(len(events)))
	return events
}

func (s *session) expireWork(ctx context.Context, e *opencode.Event, sessionID string) error {
	expiring := make(map[agent.InteractionRef]*interaction)
	unbound := make(map[agent.InteractionRef]*interaction)
	var attempts []<-chan struct{}
	s.mu.Lock()
	for ref, entry := range s.requests {
		if entry.owner != sessionID {
			continue
		}
		switch {
		case e.Type == "session.deleted":
			expiring[ref] = entry
		case e.Type == "session.execution.started":
			if entry.work != "" && entry.work != e.ID {
				expiring[ref] = entry
			}
		case entry.work != "":
			expiring[ref] = entry
		default:
			unbound[ref] = entry
			if entry.answerDone != nil {
				attempts = append(attempts, entry.answerDone)
			}
		}
	}
	s.mu.Unlock()

	// An unbound request may outlive this execution. Wait for answers
	// already in progress without consuming a retryable pre-send failure.
	for _, done := range attempts {
		<-done
	}
	for ref, entry := range unbound {
		state := entry.slot.State()
		if state == interactionledger.Sent {
			expiring[ref] = entry
		}
		if state != interactionledger.Pending || entry.permission == nil {
			delete(unbound, ref)
		}
	}

	// Resume can miss execution.started. Interrupted assertions disappear
	// without a reply, but independent asks can survive the same execution.
	if len(unbound) != 0 {
		pending, err := s.pendingPermissions(ctx, sessionID)
		// Explicit Close will settle remaining requests. Cancellation of
		// Resume, however, must stop processing its buffered frames.
		closing := errors.Is(err, context.Canceled) && s.lifetime.Err() != nil
		if err != nil && !closing {
			return err
		}
		for ref, entry := range unbound {
			if pending != nil && !reflect.DeepEqual(*entry.permission, pending[entry.id]) {
				expiring[ref] = entry
			}
		}
	}
	// Revoke the entire batch before waiting. An admitted Answer may
	// need s.mu to record a failure, or have settled during the query.
	s.mu.Lock()
	for ref, entry := range expiring {
		if s.requests[ref] != entry {
			delete(expiring, ref)
			continue
		}
		s.retireLocked(ref)
	}
	s.mu.Unlock()
	for ref, entry := range expiring {
		result := entry.slot.Resolve(interactionledger.Result{Outcome: agent.InteractionExpired}, "")
		payload := agent.InteractionClosedPayload{Interaction: ref, Outcome: result.Outcome, Reason: result.Reason}
		if err := s.publishClosure(payload, sessionID, nativeTime(e)); err != nil {
			return err
		}
	}
	return nil
}

func (s *session) pendingPermissions(ctx context.Context, sessionID string) (map[string]opencode.PermissionRequest, error) {
	items, err := s.conn.client.ListPermissions(ctx, sessionID)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		payload := agent.SessionErrorPayload{Reason: "permission_check_failed", Message: "Could not verify pending OpenCode approvals"}
		event, err := s.source.Event("", payload, time.Time{}, s.childMeta(sessionID))
		if err != nil {
			return nil, err
		}
		return nil, s.deliver([]agent.Event{event})
	}
	pending := make(map[string]opencode.PermissionRequest, len(items))
	for _, item := range items {
		pending[item.ID] = item
	}
	return pending, nil
}

func (s *session) publishClosure(payload agent.InteractionClosedPayload, id string, observed time.Time) error {
	event, err := s.source.Event("", payload, observed, s.childMeta(id))
	if err != nil {
		return err
	}
	return s.deliver([]agent.Event{event})
}

func (s *session) stillPending(ctx context.Context, entry *interaction) (bool, error) {
	if entry.kind == agent.InteractionPermission {
		items, err := s.conn.client.ListPermissions(ctx, entry.owner)
		for _, item := range items {
			if item.ID == entry.id {
				return reflect.DeepEqual(*entry.permission, item), nil
			}
		}
		return false, err
	}
	forms, err := s.conn.client.ListForms(ctx, entry.owner)
	for _, form := range forms {
		if form.ID == entry.id {
			// A native ID can be supplied by a different client. Compare the
			// actual fields before submitting an answer to a reused ID.
			var fields []formField
			raw, err := json.Marshal(form.Fields)
			if err != nil || json.Unmarshal(raw, &fields) != nil {
				return false, opencode.ErrProtocol
			}
			return entry.title == form.Title && reflect.DeepEqual(entry.metadata, form.Metadata) && reflect.DeepEqual(entry.fields, fields), nil
		}
	}
	return false, err
}

func (s *session) Answer(ctx context.Context, ref agent.InteractionRef, answer agent.Answer) (receipt agent.InteractionReceipt, err error) {
	ctx, op := s.core.telemetry.Begin(ctx, telemetry.Answer)
	defer func() { op.EndAcceptance(receipt.Acceptance, err) }()
	receipt.Interaction = ref
	receipt.Acceptance.Sent = new(false)
	if err := ctx.Err(); err != nil {
		return receipt, err
	}
	s.mu.Lock()
	if s.lifetime.Err() != nil {
		s.mu.Unlock()
		return receipt, &agent.Error{Code: agent.ErrorClosed, Reason: agent.ErrorReasonSessionClosed}
	}
	s.answers.Add(1)
	defer s.answers.Done()
	entry := s.requests[ref]
	s.mu.Unlock()
	if entry == nil {
		return receipt, &agent.Error{Code: agent.ErrorInvalidArgument, Reason: agent.ErrorReasonInvalidInteractionRef}
	}
	send, outcome, err := s.reply(entry, answer)
	if err != nil {
		return receipt, err
	}
	stale := &agent.Error{Code: agent.ErrorFailedPrecondition, Reason: agent.ErrorReasonInteractionNotPending}
	s.mu.Lock()
	if s.requests[ref] != entry || !entry.slot.Claim() {
		s.mu.Unlock()
		return receipt, stale
	}
	if entry.work == "" {
		entry.answerDone = make(chan struct{})
		defer close(entry.answerDone)
	}
	s.mu.Unlock()
	// Every pre-send exit must release the claim. Sent and terminal slots
	// ignore this release, including settlement by a concurrent SSE reply.
	defer entry.slot.ReleaseNotSent()
	ctx, cancel := s.operation(ctx)
	defer cancel()
	pending, err := s.stillPending(ctx, entry)
	if err != nil {
		return receipt, nativeError("answer_check_failed", err)
	}
	if !pending {
		s.finishInteraction(ref, agent.InteractionExpired)
		return receipt, stale
	}
	if err := ctx.Err(); err != nil {
		return receipt, err
	}
	s.conn.mu.Lock()
	attached := s.conn.sessions[entry.owner] == s
	s.conn.mu.Unlock()
	s.mu.Lock()
	active := s.requests[ref] == entry
	s.mu.Unlock()
	if !attached || !active || entry.slot.State() != interactionledger.Answering {
		return receipt, stale
	}
	writeCtx, written := trackWrite(ctx)
	if err := send(writeCtx); err != nil {
		acceptance, failure := writeFailure("answer", err, written)
		receipt.Acceptance = acceptance
		if httpErr, ok := errors.AsType[*opencode.HTTPError](err); ok && (httpErr.StatusCode == http.StatusNotFound || httpErr.StatusCode == http.StatusConflict) {
			if pending, checkErr := s.stillPending(ctx, entry); checkErr == nil && !pending {
				s.finishInteraction(ref, agent.InteractionExpired)
				return receipt, stale
			}
		}
		s.finishInteraction(ref, agent.InteractionFailed)
		return receipt, failure
	}
	entry.slot.CompleteSent(outcome)
	receipt.Acceptance = agent.Acceptance{Sent: new(true), NativeAccepted: new(true)}
	return receipt, nil
}

func (s *session) finishInteraction(ref agent.InteractionRef, outcome agent.InteractionOutcome) {
	s.mu.Lock()
	entry := s.requests[ref]
	if entry == nil {
		// Work expiration owns publication while waiting for this answer.
		if closing := s.closing[ref]; closing != nil {
			closing.slot.CompleteTerminal(outcome, "")
		}
		s.mu.Unlock()
		return
	}
	payload := s.closeLocked(ref, outcome)
	s.mu.Unlock()
	if err := s.publishClosure(payload, entry.owner, time.Time{}); err != nil {
		s.cancel(err)
	}
}

func (s *session) reply(entry *interaction, answer agent.Answer) (func(context.Context) error, agent.InteractionOutcome, error) {
	concrete, err := agent.MatchAnswer(entry.kind, answer)
	if err != nil {
		return nil, "", err
	}
	switch a := concrete.(type) {
	case agent.PermissionAnswer:
		// Native reject also denies sibling requests, including unrelated
		// requests without a message source. It cannot cancel one approval.
		if a.Outcome == agent.PermissionCancelled {
			return nil, "", unsupported(agent.ErrorReasonUnsupportedAnswer)
		}
		if a.OptionID != "once" {
			return nil, "", &agent.Error{Code: agent.ErrorInvalidArgument, Reason: agent.ErrorReasonPermissionOptionNotOffered}
		}
		return func(ctx context.Context) error {
			return s.conn.client.ReplyPermission(ctx, entry.owner, entry.id, &opencode.SessionPermissionReplyRequest{Decision: opencode.PermissionReply(a.OptionID)})
		}, agent.InteractionAnswered, nil
	case agent.FormAnswer:
		if a.Outcome != agent.FormAccept {
			return func(ctx context.Context) error { return s.conn.client.CancelForm(ctx, entry.owner, entry.id) }, agent.InteractionCancelled, nil
		}
		reply, err := formReply(entry.fields, a.Content)
		if err != nil {
			return nil, "", err
		}
		return func(ctx context.Context) error { return s.conn.client.ReplyForm(ctx, entry.owner, entry.id, reply) }, agent.InteractionAnswered, nil
	}
	return nil, "", unsupported(agent.ErrorReasonUnsupportedAnswer)
}
