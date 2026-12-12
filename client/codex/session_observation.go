package codex

import (
	"encoding/json"
	"errors"
	"slices"

	"github.com/zoumo/agent-sdk-go/client/codex/types"
	"github.com/zoumo/agent-sdk-go/client/internal/lineage"
)

func (s *Session) member(id string) bool { _, ok := s.members[id]; return ok }
func (s *Session) acceptLocked(value Received) {
	if s.closed {
		return
	}
	if s.suppressChildDetailLocked(value) {
		return
	}
	if err := s.queue.Push(value, int64(len(value.Raw))); err != nil {
		s.finishLocked(err)
	}
}

func (s *Session) observeLocked(o Observation) {
	s.acceptLocked(Received{Kind: ReceivedObservation, Observation: &o, Origin: "live"})
}

func (s *Session) addMemberLocked(id, method string) bool {
	if id == "" || s.closed {
		return false
	}
	if s.member(id) {
		return true
	}
	if len(s.members) >= s.maxMembers {
		s.finishLocked(ErrLimit)
		return false
	}
	if !s.client.ownership.retainLocked(s, id) {
		s.observeLocked(Observation{ThreadID: id, Method: method, Reason: "attachment-owned-or-release-unconfirmed"})
		return false
	}
	s.members[id] = struct{}{}
	s.observeLocked(Observation{ThreadID: id, Method: method, Reason: "member-confirmed"})
	return true
}

func (s *Session) parentLocked(child, parent, method string) {
	if child == "" || parent == "" || s.closed {
		return
	}
	previous, known := s.parents.Parent(child)
	err := s.parents.Confirm(child, parent)
	if err != nil {
		if errors.Is(err, lineage.ErrCycle) || errors.Is(err, lineage.ErrConflict) {
			s.observeLocked(Observation{ThreadID: child, ParentThreadID: parent, Method: method, Reason: err.Error()})
		} else {
			s.observeLocked(Observation{ThreadID: child, ParentThreadID: parent, Method: method, Reason: errors.Join(ErrLimit, err).Error()})
		}
		return
	}
	if !known || previous != parent {
		s.observeLocked(Observation{ThreadID: child, ParentThreadID: parent, Method: method, Reason: "parent-confirmed"})
	}
}

// Thread metadata is evidence of a parent, independent of the membership set.
func nativeThreadParents(method string, params json.RawMessage) (child string, parents []string) {
	if method != "thread/started" {
		return child, parents
	}
	fields, err := objectFields(params)
	if err != nil {
		return child, parents
	}
	thread, err := objectFields(fields["thread"])
	if err != nil {
		return child, parents
	}
	child, _ = nativeIdentity(thread["id"])
	direct, _ := nativeIdentity(thread["parentThreadId"])
	if direct != "" {
		parents = append(parents, direct)
	}
	source, _ := objectFields(thread["source"])
	sub, _ := objectFields(source["subAgent"])
	spawn, _ := objectFields(sub["thread_spawn"])
	parent, _ := nativeIdentity(spawn["parent_thread_id"])
	if parent != "" && parent != direct {
		parents = append(parents, parent)
	}
	return child, parents
}

type completionRouting struct {
	receivers    []string
	spawn        bool
	startedAgent string
}

// Take ownership of routing evidence before Receive can expose the event.
func snapshotCompletionRouting(event types.Event, identity types.EventIdentity) completionRouting {
	n, ok := event.Data.(*types.ItemCompletedNotification)
	if !ok || event.DecodeError != nil {
		return completionRouting{}
	}
	var routing completionRouting
	if tool := n.Item.CollabAgentToolCall; tool != nil && tool.Status == types.CollabAgentToolCallStatusCompleted && tool.SenderThreadID == identity.ThreadID {
		routing.receivers = slices.Clone(tool.ReceiverThreadIDs)
		routing.spawn = tool.Tool == types.CollabAgentToolSpawnAgent
	}
	if activity := n.Item.SubAgentActivity; activity != nil && activity.Kind == types.SubAgentActivityKindStarted && identity.TurnID != "" && identity.ItemID != "" && identity.ItemID == activity.ID {
		routing.startedAgent = activity.AgentThreadID
	}
	return routing
}

func (s *Session) applyCompletionRoutingLocked(routing completionRouting, sender, method string) {
	if s.closed {
		return
	}
	for _, receiver := range routing.receivers {
		if routing.spawn {
			if s.addMemberLocked(receiver, method) {
				s.parentLocked(receiver, sender, method)
			}
		} else if !s.member(receiver) {
			s.observeLocked(Observation{ThreadID: receiver, Method: method, Reason: "communication-target-outside-confirmed-scope"})
		}
	}
	if routing.startedAgent != "" && s.addMemberLocked(routing.startedAgent, method) {
		s.parentLocked(routing.startedAgent, sender, method)
	}
}

func (c *Client) publishSessionsLocked(method string, params json.RawMessage, raw []byte, identity types.EventIdentity, prepared *types.Event, generation uint64) {
	child, parents := nativeThreadParents(method, params)
	// Establish membership before looking up the new child's observers.
	// Earlier unattributed frames are never replayed.
	for _, parent := range parents {
		for s := range c.ownership.observersLocked(parent) {
			s.addMemberLocked(child, method)
		}
	}
	accepted := false
	for s := range c.ownership.observersLocked(identity.ThreadID) {
		if s.closed || s.generation > generation {
			continue
		}
		// Decode independently for each additional observer. Receive may
		// mutate the first event as soon as it is enqueued.
		event := prepared
		if event == nil || accepted {
			decoded := decodeEvent(method, params)
			event = &decoded
		}
		accepted = true
		event.Raw = append(json.RawMessage(nil), raw...)
		routing := snapshotCompletionRouting(*event, identity)
		s.acceptLocked(Received{Kind: ReceivedEvent, Event: event, Raw: event.Raw, Params: event.Params, Source: identity, Origin: "live"})
		for _, parent := range parents {
			s.parentLocked(child, parent, method)
		}
		s.applyCompletionRoutingLocked(routing, identity.ThreadID, method)
	}
	if !accepted {
		c.quarantineLocked(raw)
	}
}
