package dynamictools

import (
	"context"
	"encoding/json"
)

// Call runs an application handler and returns the text and failure flag for the tool reply.
func Call(ctx context.Context, arguments json.RawMessage, handler func(context.Context, json.RawMessage) (string, error)) (text string, failed bool) {
	// A panicking handler leaves the failure result in place. Keep its panic value private.
	text, failed = "Tool execution failed.", true
	defer func() { _ = recover() }()

	output, err := handler(ctx, arguments)
	if err != nil && output == "" {
		return text, failed
	}
	return output, err != nil
}
