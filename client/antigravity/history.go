package antigravity

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"

	schema "github.com/ironpark/acp-go/schema/v1"
)

var (
	ErrHistoryIdentityMismatch = errors.New("antigravity: history session identity mismatch")
	ErrHistoryInteraction      = errors.New("antigravity: peer requested an interaction during history load")
	ErrHistoryTooLarge         = errors.New("antigravity: history exceeds byte limit")
)

// LoadSessionHistory opens a saved session on a fresh, initialized connection.
// It captures user and assistant updates before the matching load response,
// in wire order. Close the client after the read, including on failure.
func (c *Client) LoadSessionHistory(ctx context.Context, id string, options SessionOptions) ([]SessionUpdate, error) {
	if id == "" {
		return nil, errors.New("antigravity: missing session ID")
	}
	load := &loadObservation{sessionID: id}
	if _, err := c.openSession(ctx, loadSessionMethod, id, options, load); err != nil {
		return nil, err
	}
	return load.updates, nil
}

type loadObservation struct {
	sessionID string
	updates   []SessionUpdate
	bytes     int
}

func (l *loadObservation) checkResult(result jsontext.Value) error {
	if len(result) == 0 {
		return nil // JSON-RPC error response
	}
	if result.Kind() != '{' {
		return ErrProtocol
	}
	var payload struct {
		SessionID json.RawMessage `json:"sessionId"`
	}
	if err := json.Unmarshal(result, &payload); err != nil {
		return ErrProtocol
	}
	// Standard ACP can omit sessionId in a successful load response.
	if len(payload.SessionID) == 0 {
		return nil
	}
	var id string
	if err := json.Unmarshal(payload.SessionID, &id); err != nil || id != l.sessionID {
		return ErrHistoryIdentityMismatch
	}
	return nil
}

func (t *wireTransport) captureLoadFrame(raw jsontext.Value, msg envelope) (bool, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	load := t.activeLoad
	if load == nil {
		return false, nil
	}
	if len(msg.ID) != 0 {
		return true, ErrHistoryInteraction
	}
	if msg.Method != schema.ClientMethodsSessionUpdate {
		return true, nil
	}
	// Observe on the wire reader. ACP dispatches notifications and RPC
	// responses on different goroutines, so a queue drain after the RPC
	// could miss preceding notifications or include updates after the reply.
	update, err := decodeSessionUpdate(raw, msg.Params, false)
	if err != nil {
		return true, err
	}
	if update.SessionID != load.sessionID {
		return true, ErrHistoryIdentityMismatch
	}
	switch update.Kind {
	case "user_message_chunk", "agent_message_chunk":
		if len(raw) > t.limits.MaxPendingBytes-load.bytes {
			return true, ErrHistoryTooLarge
		}
		load.bytes += len(raw)
		update.Raw = raw.Clone()
		load.updates = append(load.updates, update)
	}
	return true, nil
}
