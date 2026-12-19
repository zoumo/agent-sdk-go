package agentopencode

import (
	"context"
	"encoding/json"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/opencode"
)

// Only a creation event establishes a live edge. A fork also names a parent
// but is an independent session. Never route by a tool argument or title.
func (conn *connection) route(e *opencode.Event) *session {
	id := owner(e)
	if id == "global" {
		conn.reportGlobalForm(e)
		return nil
	}
	if id == "" {
		return nil
	}
	conn.mu.Lock()
	defer conn.mu.Unlock()
	s := conn.sessions[id]
	switch e.Type {
	case "session.created":
		var data struct {
			ParentID string
			Location opencode.LocationPublicRef
		}
		if json.Unmarshal(e.Data, &data) != nil {
			return nil
		}
		if data.ParentID != "" {
			s = conn.sessions[data.ParentID]
			if s == nil || data.Location.Directory != s.dir || !s.linkLocked(id, data.ParentID) {
				return nil
			}
		} else if s != nil && s.id != id {
			return nil
		}
	case "session.deleted":
		if s != nil && s.id != id {
			delete(conn.sessions, id)
		}
	}
	return s
}

// A member can belong to only one attachment. Adding only previously unseen
// IDs below an attached parent also prevents cycles and reparenting.
func (s *session) linkLocked(child, parent string) bool {
	if current := s.conn.sessions[child]; current != nil {
		return current == s && s.parents[child] == parent
	}
	if s.conn.sessions[parent] != s || s.parents[child] != "" {
		return false
	}
	s.conn.sessions[child] = s
	s.parents[child] = parent
	return true
}

func (s *session) childMeta(id string) map[string]any {
	if id == s.id || id == "" {
		return nil
	}
	s.conn.mu.Lock()
	parent := s.parents[id]
	s.conn.mu.Unlock()
	return map[string]any{"opencode": map[string]any{"sessionID": id, "parentID": parent}}
}

func (s *session) restoreChildren(ctx context.Context) ([]string, error) {
	queue := []string{s.id}
	seen := map[string]bool{s.id: true}
	for i := 0; i < len(queue); i++ {
		parent := queue[i]
		children, err := s.conn.client.ListChildren(ctx, parent)
		if err != nil {
			return nil, nativeError("resume_children_failed", err)
		}
		for _, child := range children {
			if child.Fork != nil || child.Location.Directory != s.dir {
				continue
			}
			s.conn.mu.Lock()
			linked := s.linkLocked(child.ID, parent)
			s.conn.mu.Unlock()
			if !linked {
				return nil, &agent.Error{Code: agent.ErrorFailedPrecondition, Reason: "child_session_conflict"}
			}
			if seen[child.ID] {
				continue
			}
			seen[child.ID] = true
			queue = append(queue, child.ID)
		}
	}
	return queue, nil
}
