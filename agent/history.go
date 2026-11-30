package agent

import (
	"context"
	"encoding/json"
)

// ReplayCore is an optional capability of a started Core. A successful call
// attaches to the requested native session and transfers ownership to the
// caller. The attach context does not control the returned session or replay.
type ReplayCore interface {
	ResumeWithReplay(context.Context, ResumeOptions) (ReplaySession, error)
}

// ReplaySession delivers retained content, one completion event, then live
// events through Events. The caller must wait for completion before sending
// new input and must close the session even when replay fails.
type ReplaySession interface {
	Session
	// ReplaySource returns the confirmed attachment evidence before or after
	// claiming Events. Each call returns a detached copy of Native.
	ReplaySource() HistorySource
}

// HistorySource describes the selected native scope and its attachment evidence.
// Native is a detached, provider-specific JSON object.
type HistorySource struct {
	SessionID string          `json:"sessionId"`
	Scope     string          `json:"scope"`
	Native    json.RawMessage `json:"native"`
}

const (
	HistoryMainSession  = "all_retained_main_history"
	HistoryActiveBranch = "active_branch"
)

// ReplaySource identifies the native evidence for one retained content event.
// One native record may produce several events, each with its own EventID.
type ReplaySource struct {
	NativeRecordID string          `json:"nativeRecordId"`
	NativeParentID string          `json:"nativeParentId,omitempty"`
	Native         json.RawMessage `json:"native"`
}

// ReplayCompletedPayload carries the evidence for exhaustion of the selected
// history. Meta holds provider-specific facts such as a cursor or leaf ID.
type ReplayCompletedPayload struct {
	Verification string         `json:"verification"`
	Meta         map[string]any `json:"meta,omitempty"`
}

func (ReplayCompletedPayload) eventType() EventType { return EventReplayCompleted }
