package codexsim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/zoumo/agent-sdk-go/client/codex"
	"github.com/zoumo/agent-sdk-go/client/codex/types"
)

// supplementalWriter observes the public Submit API's second write at the
// transport. A reply can be absent or rejected while the request was still sent.
type supplementalWriter struct {
	io.WriteCloser
	prompt  string
	inputs  int
	written chan error
}

func (w *supplementalWriter) Write(frame []byte) (int, error) {
	n, err := w.WriteCloser.Write(frame)
	var message struct {
		Method string
		Params types.TurnStartParams
	}
	if json.Unmarshal(frame, &message) != nil || message.Method != "turn/start" {
		return n, err
	}
	w.inputs++
	if w.inputs != 2 {
		return n, err
	}
	switch {
	case err != nil:
		w.written <- err
	case n != len(frame):
		w.written <- io.ErrShortWrite
	case message.Params.ThreadID == "" || len(message.Params.Input) != 1 ||
		message.Params.Input[0].Text == nil || message.Params.Input[0].Text.Text != w.prompt:
		w.written <- errors.New("supplemental input did not match the complete prompt")
	default:
		w.written <- nil
	}
	return n, err
}

func (w *supplementalWriter) submit(ctx context.Context, c *codex.Client, s *codex.Session, raw json.RawMessage) error {
	reply := make(chan error, 1)
	go func() {
		_, err := submitRecordedTurn(ctx, c, s, raw)
		reply <- err
	}()
	for {
		select {
		case err := <-w.written:
			if err != nil {
				return fmt.Errorf("write complete supplemental input: %w", err)
			}
			return nil
		case err := <-reply:
			var call *codex.CallError
			if err != nil && (!errors.As(err, &call) || call.Dispatch != codex.Responded) {
				return fmt.Errorf("supplemental input ended before a complete write: %w", err)
			}
			reply = nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
