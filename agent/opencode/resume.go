package agentopencode

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/opencode"
)

func (s *session) resume(ctx context.Context, cfg *configuration, requireUnarchived bool) error {
	ctx, cancel := s.operation(ctx)
	defer cancel()
	client := s.conn.client
	info, err := client.GetSession(ctx, s.id)
	if errors.Is(err, opencode.ErrRequest) {
		return &agent.Error{Code: agent.ErrorInvalidArgument, Reason: "invalid_session_id"}
	}
	if err != nil {
		return nativeError("resume_session_failed", err)
	}
	if info.Location.Directory != s.dir {
		return &agent.Error{Code: agent.ErrorFailedPrecondition, Reason: "session_location_mismatch"}
	}
	if requireUnarchived && info.Time.Archived != nil {
		return &agent.Error{Code: agent.ErrorFailedPrecondition, Reason: agent.ErrorReasonSessionArchived}
	}
	members, err := s.restoreChildren(ctx)
	if err != nil {
		return err
	}
	history, err := s.messageSnapshot(ctx)
	if err != nil {
		return nativeError("resume_messages_failed", err)
	}
	var permissions []opencode.PermissionRequest
	var forms []opencode.FormInfo
	for _, id := range members {
		requests, err := client.ListPermissions(ctx, id)
		if err != nil {
			return nativeError("resume_permissions_failed", err)
		}
		permissions = append(permissions, requests...)
		pending, err := client.ListForms(ctx, id)
		if err != nil {
			return nativeError("resume_forms_failed", err)
		}
		forms = append(forms, pending...)
	}
	// A long history scan can overlap a new execution or a location change.
	current, err := client.GetSession(ctx, s.id)
	if err != nil {
		return nativeError("resume_check_failed", err)
	}
	if current.Location.Directory != s.dir || current.Time.Created != info.Time.Created {
		return &agent.Error{Code: agent.ErrorFailedPrecondition, Reason: "session_changed"}
	}
	if requireUnarchived && current.Time.Archived != nil {
		return &agent.Error{Code: agent.ErrorFailedPrecondition, Reason: agent.ErrorReasonSessionArchived}
	}
	select {
	case <-s.conn.done:
		return s.conn.cause
	default:
	}
	if err := s.restoreConfiguration(ctx, cfg, current); err != nil {
		return err
	}
	buffer, latest, err := s.resumeBuffer(ctx, history, info.Time.Updated)
	if err != nil {
		return err
	}
	for _, p := range permissions {
		if latest[resumeRequestKey{p.SessionID, agent.InteractionPermission, p.ID}] != nil {
			continue
		}
		if err := s.restoreRequest(ctx, "permission.asked", p); err != nil {
			return err
		}
	}
	for _, form := range forms {
		if latest[resumeRequestKey{form.SessionID, agent.InteractionForm, form.ID}] != nil {
			continue
		}
		if err := s.restoreRequest(ctx, "form.created", struct {
			Form opencode.FormInfo `json:"form"`
		}{form}); err != nil {
			return err
		}
	}
	for _, frame := range buffer {
		if frame.superseded {
			// Preserve the raw receive without giving a superseded request
			// answer authority or closing its successor.
			if err := s.publishBatch(frame.event, owner(frame.event), frame.event.Raw, nil); err != nil {
				return err
			}
			continue
		}
		if err := s.publish(ctx, frame.event); err != nil {
			return err
		}
	}
	return s.configure(ctx, cfg, false)
}

func busy(info *opencode.SessionInfo) bool {
	return info.Time.Busy != nil && (info.Time.Idle == nil || *info.Time.Busy > *info.Time.Idle)
}

func modelMatches(info *opencode.SessionInfo, model *opencode.ModelRef) bool {
	return model == nil || (info.Model != nil && model.ProviderID == info.Model.ProviderID && model.ID == info.Model.ID)
}

func (s *session) restoreConfiguration(ctx context.Context, cfg *configuration, info *opencode.SessionInfo) error {
	model := cfg.request.Model
	switchModel := !modelMatches(info, model)
	updateRules := info.Permissions == nil || !slices.Equal(*info.Permissions, *cfg.request.Permissions)
	if busy(info) {
		// A busy timestamp alone does not identify an interrupt target.
		s.state = agent.StateUnknown
		if switchModel || updateRules || cfg.prompt != "" || len(cfg.servers) > 0 {
			return &agent.Error{Code: agent.ErrorFailedPrecondition, Reason: "session_busy"}
		}
	}
	if !switchModel && !updateRules {
		return nil
	}
	client := s.conn.client
	if switchModel {
		if err := client.SwitchModel(ctx, s.id, *model); err != nil {
			return nativeError("resume_model_failed", err)
		}
	}
	if updateRules {
		if err := client.UpdateSession(ctx, s.id, &opencode.SessionUpdateRequest{Permissions: cfg.request.Permissions}); err != nil {
			return nativeError("resume_update_failed", err)
		}
	}
	current, err := client.GetSession(ctx, s.id)
	if err != nil {
		return nativeError("resume_check_failed", err)
	}
	if current.Location.Directory != s.dir || current.Permissions == nil || !slices.Equal(*current.Permissions, *cfg.request.Permissions) ||
		!modelMatches(current, model) || busy(current) || current.Time.Created != info.Time.Created {
		return &agent.Error{Code: agent.ErrorFailedPrecondition, Reason: "session_configuration_mismatch"}
	}
	return nil
}

// Keep only identities. History and pending inbox entries never produce new input.
func (s *session) messageSnapshot(ctx context.Context) (map[string]bool, error) {
	known := make(map[string]bool)
	seen := make(map[string]bool)
	var cursor *string
	for {
		page, err := s.conn.client.ListMessages(ctx, s.id, cursor)
		if err != nil {
			return nil, err
		}
		for _, m := range page.Data {
			var item struct {
				ID, Type string
				Time     struct{ Completed *float64 }
			}
			raw, err := m.MarshalJSON()
			if err != nil || json.Unmarshal(raw, &item) != nil || item.ID == "" {
				return nil, opencode.ErrProtocol
			}
			if item.Type == "user" || item.Time.Completed != nil {
				known[item.ID] = true
			}
		}
		cursor = page.Cursor.Next
		if cursor == nil {
			break
		}
		if *cursor == "" || seen[*cursor] {
			return nil, opencode.ErrProtocol
		}
		seen[*cursor] = true
	}
	inbox, err := s.conn.client.ListInbox(ctx, s.id)
	if err != nil {
		return nil, err
	}
	for _, item := range inbox {
		u, err := item.AsSessionInboxUser()
		if err != nil || u.SessionID != s.id || u.ID == "" {
			return nil, opencode.ErrProtocol
		}
		if u.Type == "user" {
			known[u.ID] = true
		}
	}
	return known, nil
}

func (s *session) restoreRequest(ctx context.Context, kind string, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return opencode.ErrProtocol
	}
	// Reuse the live interaction ledger without inventing a native SSE frame.
	return s.publish(ctx, &opencode.Event{Type: kind, Data: raw})
}

type resumeFrame struct {
	event      *opencode.Event
	superseded bool
}

type resumeRequestKey struct {
	session string
	kind    agent.InteractionKind
	id      string
}

func bufferedRequest(event *opencode.Event) resumeRequestKey {
	switch event.Type {
	case "permission.asked", "permission.replied", "form.created", "form.replied", "form.cancelled":
	default:
		return resumeRequestKey{}
	}
	var data struct {
		ID, RequestID string
		Form          struct{ ID string }
	}
	if json.Unmarshal(event.Data, &data) != nil {
		return resumeRequestKey{}
	}
	switch event.Type {
	case "permission.asked":
		return resumeRequestKey{owner(event), agent.InteractionPermission, data.ID}
	case "permission.replied":
		return resumeRequestKey{owner(event), agent.InteractionPermission, data.RequestID}
	case "form.created":
		return resumeRequestKey{owner(event), agent.InteractionForm, data.Form.ID}
	default:
		return resumeRequestKey{owner(event), agent.InteractionForm, data.ID}
	}
}

// Native IDs can be reused. Only the last buffered transition for each
// request determines whether a snapshot entry still needs an answer.
func (s *session) resumeBuffer(ctx context.Context, history map[string]bool, updated float64) ([]*resumeFrame, map[resumeRequestKey]*resumeFrame, error) {
	var buffer []*resumeFrame
	latest := make(map[resumeRequestKey]*resumeFrame)
	seen := make(map[string]bool)
	for range s.incoming.Stats().Items {
		event, err := s.incoming.Pop(ctx)
		if err != nil {
			return nil, nil, err
		}
		if seen[event.ID] {
			continue
		}
		seen[event.ID] = true
		if owner(event) == s.id && event.Created <= updated && strings.HasPrefix(event.Type, "session.") {
			var data struct{ InboxID, AssistantMessageID string }
			if json.Unmarshal(event.Data, &data) == nil && (history[data.InboxID] || history[data.AssistantMessageID]) {
				continue
			}
		}
		frame := &resumeFrame{event: event}
		buffer = append(buffer, frame)
		if key := bufferedRequest(event); key.id != "" {
			if previous := latest[key]; previous != nil {
				previous.superseded = true
			}
			latest[key] = frame
		}
	}
	return buffer, latest, nil
}
