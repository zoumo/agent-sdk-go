// Package pirpc carries decoded Pi wire fields between the native reader
// and its single SDK adapter consumer without changing the public RPC types.
package pirpc

import (
	"context"
	"encoding/json"
)

type readerKey struct{}

// Reader opts a connection into event decoding at Open. Receive writes the
// corresponding fields synchronously to its caller's Reader. Use one Reader
// per consumption loop. Nil Fields means the original event needs fallback.
type Reader struct {
	Fields *Fields
}

func (r *Reader) Context(ctx context.Context) context.Context {
	return context.WithValue(ctx, readerKey{}, r)
}

func FromContext(ctx context.Context) *Reader {
	if ctx == nil {
		return nil
	}
	r, _ := ctx.Value(readerKey{}).(*Reader)
	return r
}

type Fields struct {
	Aborted bool `json:"aborted"`
	Message struct {
		Role         string          `json:"role"`
		Content      json.RawMessage `json:"content"`
		Timestamp    int64           `json:"timestamp"`
		StopReason   string          `json:"stopReason"`
		ErrorMessage string          `json:"errorMessage"`
	} `json:"message"`
	Update struct {
		Type         string  `json:"type"`
		Delta        *string `json:"delta"`
		ContentIndex int     `json:"contentIndex"`
	} `json:"assistantMessageEvent"`
	ToolCallID string          `json:"toolCallId"`
	ToolName   string          `json:"toolName"`
	Args       json.RawMessage `json:"args"`
	Result     json.RawMessage `json:"result"`
	IsError    bool            `json:"isError"`
	DurationMs *float64        `json:"durationMs"`
}
