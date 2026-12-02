package antigravity

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"sync/atomic"
)

type PermissionOption struct {
	ID   string          `json:"optionId"`
	Name string          `json:"name"`
	Kind string          `json:"kind"`
	Meta json.RawMessage `json:"_meta"`
}

// PermissionRequest is an answerable session/request_permission request.
// Use WaitSent to confirm that the reply reached the transport.
type PermissionRequest struct {
	SessionID string             `json:"sessionId"`
	ToolCall  SessionUpdate      `json:"toolCall"`
	Options   []PermissionOption `json:"options"`
	Meta      json.RawMessage    `json:"_meta"`
	Raw       json.RawMessage    `json:"-"`

	answer  *answer[string]
	allowed map[string]bool
	byKind  map[string]string
}

// Select chooses an option exactly as identified by the peer.
func (r *PermissionRequest) Select(optionID string) error {
	if optionID == "" || !r.allowed[optionID] {
		return errors.New("antigravity: unknown permission option")
	}
	return r.answer.submit(optionID)
}

func (r *PermissionRequest) AllowOnce() error  { return r.Select(r.byKind["allow_once"]) }
func (r *PermissionRequest) RejectOnce() error { return r.Select(r.byKind["reject_once"]) }

// Cancel responds with ACP's cancellation outcome.
func (r *PermissionRequest) Cancel() error { return r.answer.submit("") }

// WithdrawAnswer replaces an unwritten reply with cancellation. On success, WaitSent returns ErrAnswerWithdrawn.
func (r *PermissionRequest) WithdrawAnswer() bool {
	return r.answer.withdraw(jsontext.Value(`{"outcome":{"outcome":"cancelled"}}`)) //nolint:misspell // ACP spelling
}

// WaitSent waits for confirmation that a selected or canceled answer was written.
func (r *PermissionRequest) WaitSent(ctx context.Context) error {
	return r.answer.waitSent(ctx)
}

// ElicitationRequest is an answerable ACP form. RequestedSchema retains the
// peer's JSON Schema, including choice and free-text fields. Use WaitSent
// to confirm that the reply reached the transport.
type ElicitationRequest struct {
	SessionID       string          `json:"sessionId"`
	RequestID       json.RawMessage `json:"requestId"`
	ToolCallID      string          `json:"toolCallId"`
	Mode            string          `json:"mode"`
	Message         string          `json:"message"`
	RequestedSchema json.RawMessage `json:"requestedSchema"`
	Meta            json.RawMessage `json:"_meta"`
	Raw             json.RawMessage `json:"-"`

	answer *answer[json.RawMessage]
}

// Accept answers with scalar or string-array field values. The peer validates
// the supplied fields against RequestedSchema.
func (r *ElicitationRequest) Accept(fields map[string]any) error {
	for _, field := range fields {
		switch field.(type) {
		case string, bool, int, int64, uint64, float64, json.Number, []string:
		default:
			return errors.New("antigravity: unsupported elicitation field value")
		}
	}
	if fields == nil {
		fields = map[string]any{}
	}
	data, err := json.Marshal(struct {
		Action  string         `json:"action"`
		Content map[string]any `json:"content"`
	}{Action: "accept", Content: fields})
	if err != nil {
		return errors.New("antigravity: invalid elicitation answer")
	}
	return r.answer.submit(data)
}

func (r *ElicitationRequest) Decline() error {
	return r.answer.submit(json.RawMessage(`{"action":"decline"}`))
}

func (r *ElicitationRequest) Cancel() error {
	return r.answer.submit(json.RawMessage(`{"action":"cancel"}`))
}

// WithdrawAnswer replaces an unwritten reply with cancellation. On success, WaitSent returns ErrAnswerWithdrawn.
func (r *ElicitationRequest) WithdrawAnswer() bool {
	return r.answer.withdraw(jsontext.Value(`{"action":"cancel"}`))
}

// WaitSent waits for confirmation that the form answer was written.
func (r *ElicitationRequest) WaitSent(ctx context.Context) error {
	return r.answer.waitSent(ctx)
}

const (
	answerPending uint32 = iota
	answerSubmitted
	answerEnded
)

type answer[T any] struct {
	request    context.Context
	connection context.Context
	value      chan T
	reply      *replyWrite
	state      atomic.Uint32
}

func newAnswer[T any](request, connection context.Context, reply *replyWrite) *answer[T] {
	return &answer[T]{request: request, connection: connection, value: make(chan T, 1), reply: reply}
}

func (a *answer[T]) submit(value T) error {
	if a == nil || a.request.Err() != nil || a.connection.Err() != nil || !a.state.CompareAndSwap(answerPending, answerSubmitted) {
		return ErrInteractionResolved
	}
	a.value <- value
	return nil
}

func (a *answer[T]) withdraw(replacement jsontext.Value) bool {
	return a != nil && a.state.Load() == answerSubmitted && a.reply.withdraw(replacement)
}

func (a *answer[T]) wait() (T, error) {
	defer a.state.CompareAndSwap(answerPending, answerEnded)
	var zero T
	select {
	case <-a.request.Done():
		return zero, context.Cause(a.request)
	case <-a.connection.Done():
		return zero, context.Cause(a.connection)
	case value := <-a.value:
		return value, nil
	}
}

func (a *answer[T]) waitSent(ctx context.Context) error {
	if a == nil {
		return ErrInteractionResolved
	}
	select {
	case <-a.reply.done:
		return a.reply.err
	default:
	}
	select {
	case <-a.reply.done:
		return a.reply.err
	case <-ctx.Done():
		return ctx.Err()
	}
}
