package opencode

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"
)

// Event retains the original JSON, including unknown event types and fields.
// Raw and Data can contain sensitive session content.
type Event struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Durable *struct {
		AggregateID string `json:"aggregateID"`
		Seq         int64  `json:"seq"`
	} `json:"durable,omitempty"`
	Data json.RawMessage `json:"data"`
	Raw  json.RawMessage `json:"-"`
}

// Stream has a single reader. Close may run concurrently with Recv.
type Stream struct {
	Connected *Event
	client    *Client
	ctx       context.Context
	cancel    context.CancelFunc
	lines     *bufio.Scanner
}

const maxEventSize = 8 << 20

// Subscribe waits for server.connected. The supplied context owns the stream.
func (c *Client) Subscribe(ctx context.Context) (*Stream, error) {
	ctx, cancel := c.bind(ctx)
	timer := time.AfterFunc(c.control.Timeout, cancel)
	res, err := c.request(ctx, http.MethodGet, "event", nil, "text/event-stream")
	s := &Stream{client: c, ctx: ctx, cancel: cancel}
	if err == nil {
		context.AfterFunc(ctx, func() {
			cancel() // Detach from the client even if the caller cancels without reading.
			res.Body.Close()
		})
		s.lines = bufio.NewScanner(res.Body)
		s.lines.Buffer(nil, maxEventSize)
		s.Connected, err = s.Recv()
		if err == nil && s.Connected.Type != "server.connected" {
			err = ErrProtocol
		}
	}
	if !timer.Stop() {
		err = context.DeadlineExceeded
	}
	if err != nil {
		cancel()
		return nil, err
	}
	return s, nil
}

func (s *Stream) Close() error {
	s.cancel()
	return nil
}

// Recv stops at disconnect. Unlike the generated SSE reader, it requires
// a blank line before dispatch and bounds accumulated multiline data.
func (s *Stream) Recv() (*Event, error) {
	event, err := s.read()
	if err != nil {
		s.cancel()
	}
	return event, err
}

func (s *Stream) read() (*Event, error) {
	var data []byte
	for s.lines.Scan() {
		if s.ctx.Err() != nil {
			return nil, s.client.failure(s.ctx, nil)
		}
		line := s.lines.Bytes()
		if len(line) == 0 {
			if len(data) == 0 {
				continue
			}
			var event Event
			if json.Unmarshal(data, &event) != nil || event.ID == "" || event.Type == "" || len(event.Data) == 0 || event.Data[0] != '{' {
				return nil, ErrProtocol
			}
			event.Raw = data
			return &event, nil
		}
		value, ok := bytes.CutPrefix(line, []byte("data:"))
		if !ok {
			continue
		}
		value = bytes.TrimPrefix(value, []byte(" "))
		if len(data) > 0 {
			data = append(data, '\n')
		}
		if len(data)+len(value) > maxEventSize {
			return nil, ErrProtocol
		}
		data = append(data, value...)
	}
	if s.ctx.Err() != nil || s.lines.Err() != nil {
		return nil, s.client.failure(s.ctx, s.lines.Err())
	}
	if len(data) > 0 {
		return nil, io.ErrUnexpectedEOF
	}
	return nil, io.EOF
}
