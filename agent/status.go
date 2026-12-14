package agent

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"slices"
)

// SessionStatus is a snapshot of the current attachment. State describes
// foreground work. An empty Background means no work is currently reported.
type SessionStatus struct {
	State      SessionState     `json:"state"`
	Background []BackgroundWork `json:"background"`
}

type BackgroundKind string

const (
	BackgroundTerminal BackgroundKind = "terminal"
	BackgroundToolCall BackgroundKind = "tool_call"
	BackgroundSubagent BackgroundKind = "subagent"
)

// BackgroundWork identifies work explicitly reported by the provider.
// Exactly the reference field corresponding to Type is set.
type BackgroundWork struct {
	Type       BackgroundKind    `json:"type"`
	TerminalID string            `json:"terminalId,omitempty"`
	ToolCallID string            `json:"toolCallId,omitempty"`
	SessionID  string            `json:"sessionId,omitempty"`
	Title      string            `json:"title"`
	Cancel     *BackgroundCancel `json:"cancel,omitempty"`
}

// Validate checks the kind and its corresponding native reference.
func (w BackgroundWork) Validate() error {
	switch {
	case w.Type == BackgroundTerminal && w.TerminalID != "" && w.ToolCallID == "" && w.SessionID == "":
	case w.Type == BackgroundToolCall && w.ToolCallID != "" && w.TerminalID == "" && w.SessionID == "":
	case w.Type == BackgroundSubagent && w.SessionID != "" && w.TerminalID == "" && w.ToolCallID == "":
	default:
		return invalidArgument("invalid_background_reference", "background work requires exactly the reference for its type")
	}
	if w.Cancel != nil && len(w.Cancel.raw) == 0 {
		return invalidArgument("invalid_background_cancel", "background cancel requires a JSON object")
	}
	return nil
}

// Clone copies the list and its cancellation objects. It normalizes an empty
// list and an unset foreground state to their public representations.
func (s SessionStatus) Clone() SessionStatus {
	if s.State == "" {
		s.State = StateUnknown
	}
	background := make([]BackgroundWork, len(s.Background))
	for i, work := range s.Background {
		work.Cancel = work.Cancel.Clone()
		background[i] = work
	}
	s.Background = background
	return s
}

func (s SessionStatus) MarshalJSON() ([]byte, error) {
	if s.State == "" {
		s.State = StateUnknown
	}
	if s.Background == nil {
		s.Background = []BackgroundWork{}
	}
	if err := s.validate(); err != nil {
		return nil, err
	}
	type wire SessionStatus
	return json.Marshal(wire(s))
}

func (s SessionStatus) validate() error {
	if !validSessionState(s.State) {
		return invalidArgument("invalid_session_state", "state value is not supported")
	}
	for _, work := range s.Background {
		if err := work.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// BackgroundCancel is an opaque JSON object. Only the attachment that issued
// it can determine whether it still authorizes a stop.
//
//nolint:recvcheck // Value encoding preserves the object contract for non-pointer callers.
type BackgroundCancel struct {
	raw json.RawMessage
}

func NewBackgroundCancel(data json.RawMessage) (*BackgroundCancel, error) {
	cancel := new(BackgroundCancel)
	if err := cancel.UnmarshalJSON(data); err != nil {
		return nil, err
	}
	return cancel, nil
}

func (c *BackgroundCancel) Clone() *BackgroundCancel {
	if c == nil {
		return nil
	}
	return &BackgroundCancel{raw: slices.Clone(c.raw)}
}

// Decode reads a copy of the object into an adapter-owned value.
func (c *BackgroundCancel) Decode(target any) error {
	if c == nil || len(c.raw) == 0 {
		return errors.New("background cancel requires a JSON object")
	}
	return decodeSingleJSON(slices.Clone(c.raw), target)
}

// Equal compares the complete objects, including their extension fields.
func (c *BackgroundCancel) Equal(other *BackgroundCancel) bool {
	if c == nil || other == nil {
		return c == other
	}
	return bytes.Equal(c.raw, other.raw)
}

func (c BackgroundCancel) MarshalJSON() ([]byte, error) {
	if len(c.raw) == 0 {
		return nil, errors.New("background cancel requires a JSON object")
	}
	return slices.Clone(c.raw), nil
}

func (c *BackgroundCancel) UnmarshalJSON(data []byte) error {
	if !jsontext.Value(data).IsValid() {
		return errors.New("malformed background cancel object")
	}
	var object map[string]any
	if err := decodeSingleJSON(data, &object); err != nil {
		return err
	}
	if object == nil {
		return errors.New("background cancel requires a JSON object")
	}
	raw, err := json.Marshal(object)
	if err != nil {
		return err
	}
	c.raw = raw
	return nil
}
