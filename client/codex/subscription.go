package codex

import (
	"encoding/json"

	"github.com/zoumo/agent-sdk-go/client/codex/types"
)

// The sole reader commits notifications in wire order. Only a concurrent
// Open can introduce a new observer while decoding. A newly bound Session
// must never inherit an in-flight frame, even when it reuses a thread ID.
func (c *Client) publish(method string, params json.RawMessage, raw []byte) {
	c.mu.Lock()
	generation := c.ownership.generation
	var prepared *types.Event
	var identity types.EventIdentity
	if method == "item/agentMessage/delta" || method == "item/completed" {
		c.mu.Unlock()
		event := decodeEvent(method, params)
		prepared = &event
		identity = notificationIdentity(event)
		c.mu.Lock()
	} else {
		identity = treeIdentity(params)
	}
	defer c.mu.Unlock()
	c.diag.Notifications = saturatingAdd(c.diag.Notifications, 1)
	if method == "serverRequest/resolved" {
		c.resolveRequestLocked(params)
	}
	c.publishSessionsLocked(method, params, raw, identity, prepared, generation)
}

// The generated decoders validate unique keys and Unicode. Additional
// fields may contain competing direct or nested identities. Keep the
// original conflict checks for those, unknown items and decode errors.
func notificationIdentity(event types.Event) types.EventIdentity {
	switch n := event.Data.(type) {
	case *types.AgentMessageDeltaNotification:
		if len(n.UnknownFields) == 0 {
			return types.EventIdentity{ThreadID: n.ThreadID, TurnID: n.TurnID, ItemID: n.ItemID}
		}
	case *types.ItemCompletedNotification:
		if len(n.UnknownFields) == 0 && n.Item.CommandExecution != nil {
			return types.EventIdentity{ThreadID: n.ThreadID, TurnID: n.TurnID, ItemID: n.Item.CommandExecution.ID}
		}
	}
	return treeIdentity(event.Params)
}

func treeIdentity(params json.RawMessage) types.EventIdentity {
	f, err := objectFields(params)
	if err != nil {
		return types.EventIdentity{}
	}
	var id types.EventIdentity
	for _, field := range []struct {
		direct, nested string
		target         *string
	}{
		{"threadId", "thread", &id.ThreadID}, {"turnId", "turn", &id.TurnID}, {"itemId", "item", &id.ItemID},
	} {
		direct, directOK := nativeIdentity(f[field.direct])
		nested, _ := objectFields(f[field.nested])
		nestedID, nestedOK := nativeIdentity(nested["id"])
		if !directOK || !nestedOK || direct != "" && nestedID != "" && direct != nestedID {
			continue
		}
		*field.target = direct
		if direct == "" {
			*field.target = nestedID
		}
	}

	return id
}

func decodeEvent(method string, params json.RawMessage) types.Event {
	event := types.Event{Method: method, Params: append(json.RawMessage(nil), params...)}
	var data any
	switch method {
	case "thread/settings/updated":
		data = new(types.ThreadSettingsUpdatedNotification)
	case "serverRequest/resolved":
		data = new(types.ServerRequestResolvedNotification)
	case "turn/started":
		data = new(types.TurnStartedNotification)
	case "turn/completed":
		data = new(types.TurnCompletedNotification)
	case "item/started":
		data = new(types.ItemStartedNotification)
	case "item/completed":
		data = new(types.ItemCompletedNotification)
	case "item/agentMessage/delta":
		data = new(types.AgentMessageDeltaNotification)
	case "error":
		data = new(types.ErrorNotification)
	default:
		return event
	}
	if err := json.Unmarshal(params, data); err != nil {
		event.DecodeError = &DecodeError{Method: method, Cause: err}
	} else {
		event.Data = data
	}
	return event
}

// An absent identity is unknown; a malformed one must never become U+FFFD.
func nativeIdentity(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 {
		return "", true
	}
	var value string
	if !json.Valid(raw) || raw[0] != '"' || !validStringEscapes(raw) || json.Unmarshal(raw, &value) != nil {
		return "", false
	}
	return value, true
}
