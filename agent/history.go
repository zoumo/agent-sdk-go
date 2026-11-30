package agent

import (
	"context"
	"encoding/json"
	"time"
)

// ReplayCore is an optional capability of a started Core. On success the
// caller owns the resumed Session, including when its history read fails.
// Drain Events concurrently and wait for Read to succeed before sending input.
type ReplayCore interface {
	ResumeWithReplay(context.Context, ResumeOptions) (Session, HistoryReader, error)
}

// HistoryReader binds one ordered read to one attachment. Source is available
// before Read for saving recovery material. Read calls consume synchronously
// and propagates its first error unchanged. Success proves exhaustion of the
// selected history, including an empty history. Failures may follow a prefix.
type HistoryReader interface {
	Source() HistorySource
	Read(context.Context, func(context.Context, HistoryRecord) error) (HistoryResult, error)
}

// HistorySource describes the selected native scope and its attachment evidence.
// Native is a detached, provider-specific JSON object.
type HistorySource struct {
	SessionID string
	Scope     string
	Native    json.RawMessage
}

const (
	HistoryMainSession  = "all_retained_main_history"
	HistoryActiveBranch = "active_branch"
)

// HistoryResult describes the evidence for a completed read, not a snapshot.
// Meta holds provider-specific JSON values such as a boundary cursor or leaf ID.
type HistoryResult struct {
	Verification string
	Meta         map[string]any
}

// HistoryRecord describes one retained content fact. A native record may
// produce several facts, possibly for the same item (e.g. call and result).
// Time is nil when the source did not report an occurrence time. Native holds
// the native record, including unknown fields. Meta is additional read evidence.
type HistoryRecord struct {
	NativeRecordID string
	NativeParentID string
	ItemID         string
	Time           *time.Time
	Native         json.RawMessage
	Meta           map[string]any
	Payload        HistoryPayload
}

// Type returns the content fact's unified type.
func (r HistoryRecord) Type() EventType {
	return (Event{Payload: r.Payload}).Type()
}

// Validate checks native identity and evidence and the complete content payload.
func (r HistoryRecord) Validate() error {
	if r.NativeRecordID == "" || r.ItemID == "" || !json.Valid(r.Native) {
		return invalidArgument("invalid_history_record", "history record requires native evidence and record and item IDs")
	}
	p, err := concretePayload(r.Payload)
	if err != nil {
		return err
	}
	if err := validatePayload(p); err != nil {
		return err
	}
	return validateJSONValue(r.Meta)
}

// HistoryPayload is the closed set of complete retained content payloads.
type HistoryPayload interface {
	Payload
	historyPayload()
}

func (UserMessage) historyPayload()       {}
func (AgentMessage) historyPayload()      {}
func (AgentThinking) historyPayload()     {}
func (ToolCallPayload) historyPayload()   {}
func (ToolResultPayload) historyPayload() {}
