//go:build darwin || linux

package perf_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	load "github.com/zoumo/agent-sdk-go/internal/testsupport/sessionload"
)

type (
	obj   = map[string]any
	frame struct {
		ID           string
		Type, Method string
		SessionID    string `json:"session_id"`
		Success      bool
		Data         struct{ Disposition string }
		Result       json.RawMessage
		Params       struct {
			ThreadID, SessionID, Delta string
			Item                       struct{ ID, AggregatedOutput string }
			Update                     struct {
				SessionUpdate string
				Content       json.RawMessage
			}
		}
		Event   struct{ Delta struct{ Text string } }
		Message struct {
			Content []struct {
				ToolID  string `json:"tool_use_id"`
				Content string
			}
		}
		AssistantMessageEvent struct{ Delta string }
	}
)

// Decode only the routing and payload fields. Pi keeps its raw JSON until the
// shared consumer re-encodes and decodes the result, just as in the SDK run.
func (f *frame) event(l *lane) (agent.Event, error) {
	e := agent.Event{SessionID: l.x.ID}
	var preview, body string
	switch l.Provider {
	case "codex":
		preview = f.Params.Delta
		body = f.Params.Item.AggregatedOutput
		e.ItemID = f.Params.Item.ID
	case "claude":
		preview = f.Event.Delta.Text
		if f.Type == "user" && len(f.Message.Content) == 1 {
			e.ItemID = f.Message.Content[0].ToolID
			body = f.Message.Content[0].Content
		}
	case "pi":
		preview = f.AssistantMessageEvent.Delta
		if f.Type == "tool_execution_end" {
			e.Payload = agent.ToolResultPayload{Status: "completed", RawOutput: new(any(f.Result))}
		}
	case "antigravity":
		switch f.Params.Update.SessionUpdate {
		case "agent_message_chunk":
			var b struct{ Text string }
			if err := json.Unmarshal(f.Params.Update.Content, &b); err != nil {
				return e, err
			}
			preview = b.Text
		case "tool_call":
			var b []struct{ Content struct{ Text string } }
			if err := json.Unmarshal(f.Params.Update.Content, &b); err != nil {
				return e, err
			}
			if len(b) != 1 {
				return e, errors.New("malformed ACP result")
			}
			body = b[0].Content.Text
		}
	}
	if preview != "" {
		e.Payload = agent.MessageChunk{Content: blocks(preview)}
	}
	if body != "" {
		e.Payload = agent.ToolResultPayload{ToolCallID: e.ItemID, Status: "completed", Content: blocks(body)}
	}
	return e, nil
}

type route struct {
	*lane
	ack       chan frame
	sendFrame func(obj) error
	index     int
	lines     chan []byte
}

func (r *route) request(ctx context.Context, method, text string) (agent.InputReceipt, error) {
	id := r.x.ID
	rid := id + "/" + strconv.Itoa(r.index)
	r.index++
	receipt := agent.InputReceipt{Result: agent.InputAppliedBestEffort, Submission: rid, Acceptance: agent.Acceptance{Sent: new(true)}}
	var request obj
	switch r.Provider {
	case "codex":
		params := obj{"threadId": id, "input": []obj{{"type": "text", "text": text}}}
		if method == "thread/start" {
			params = obj{}
		}
		request = obj{"id": rid, "method": method, "params": params}
	case "claude":
		uuid := fmt.Sprintf("00000000-0000-4000-8000-%012d", r.index)
		receipt.Submission = uuid
		request = obj{"type": "user", "uuid": uuid, "session_id": "", "parent_tool_use_id": nil, "priority": "next", "shouldQuery": true, "message": obj{"role": "user", "content": text}}
	case "pi":
		request = obj{"id": rid, "type": "prompt", "message": text, "streamingBehavior": "steer"}
	case "antigravity":
		request = obj{"jsonrpc": "2.0", "id": rid, "method": "session/prompt", "params": obj{"sessionId": id, "prompt": []obj{{"type": "text", "text": text}}}}
	}
	if err := r.sendFrame(request); err != nil {
		return receipt, err
	}
	if r.Provider == "claude" {
		return receipt, nil
	}
	select {
	case <-ctx.Done():
		return receipt, ctx.Err()
	case reply := <-r.ack:
		if reply.ID != rid {
			return receipt, errors.New("reply order")
		}
		switch r.Provider {
		case "codex":
			if method == "thread/start" {
				return receipt, nil
			}
			var data struct{ Turn struct{ ID string } }
			if json.Unmarshal(reply.Result, &data) != nil || data.Turn.ID != "work-"+id {
				return receipt, errors.New("reply turn")
			}
			receipt.Submission = data.Turn.ID
			receipt.Acceptance.NativeAccepted = new(true)
			receipt.Result = agent.InputAppliedCurrentWork
			if r.index == 2 {
				receipt.Result = agent.InputAppliedNewWork
			}
		case "pi":
			if !reply.Success || reply.Data.Disposition == "" {
				return receipt, errors.New("reply disposition")
			}
		case "antigravity":
			if !strings.Contains(string(reply.Result), "end_turn") {
				return receipt, errors.New("reply stop")
			}
		}
		return receipt, nil
	}
}

func startForwarder(t *testing.T, ctx context.Context, p load.Plan, lanes []*lane, readers *sync.WaitGroup, mode string) func() error {
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	groups := [][]*lane{lanes}
	if p.Provider != "codex" {
		groups = nil
		for _, l := range lanes {
			groups = append(groups, []*lane{l})
		}
	}
	var peers []*exec.Cmd
	for _, group := range groups {
		cmd := exec.CommandContext(ctx, exe)
		cmd.Env = []string{"SESSION_PEER=" + p.Env(group[0].n), "GOMAXPROCS=15", "GORACE=atexit_sleep_ms=0"}
		cmd.Stderr = os.Stderr
		in, err := cmd.StdinPipe()
		require.NoError(t, err)
		out, err := cmd.StdoutPipe()
		require.NoError(t, err)
		require.NoError(t, cmd.Start())
		peers = append(peers, cmd)
		var mu sync.Mutex
		enc := json.NewEncoder(in)
		send := func(o obj) error { mu.Lock(); defer mu.Unlock(); return enc.Encode(o) }
		routes := map[string]*route{}
		remaining := len(group)
		for _, l := range group {
			if mode == "drain" {
				close(l.done)
			}
			r := &route{lane: l, ack: make(chan frame, 1), sendFrame: send}
			routes[l.x.ID] = r
			l.submit = func(ctx context.Context, text string) (agent.InputReceipt, error) {
				return r.request(ctx, "turn/start", text)
			}
			l.close = func(context.Context) error {
				mu.Lock()
				defer mu.Unlock()
				remaining--
				if remaining == 0 {
					return in.Close()
				}
				return nil
			}
		}
		// Keep the shared transport draining while each Session checks its
		// own ordered stream. No event is dropped when a checker falls behind.
		for _, r := range routes {
			r.lines = make(chan []byte, 16)
			readers.Go(func() {
				for raw := range r.lines {
					if mode == "drain" {
						continue
					}
					var f frame
					if err := json.Unmarshal(raw, &f); err != nil {
						r.fail(err.Error())
						continue
					}
					if p.Provider == "codex" && f.Params.ThreadID != r.x.ID ||
						p.Provider == "claude" && f.SessionID != r.x.ID ||
						p.Provider == "antigravity" && f.Params.SessionID != r.x.ID {
						r.fail("foreign session")
						continue
					}
					e, err := f.event(r.lane)
					if err != nil {
						r.fail(err.Error())
						continue
					}
					if e.Payload == nil {
						continue
					}
					r.publish(e)
					r.consume(e, load.Tick())
				}
			})
		}
		readers.Go(func() {
			defer func() {
				for _, r := range routes {
					close(r.lines)
				}
			}()
			scanner := bufio.NewScanner(out)
			for scanner.Scan() {
				line := scanner.Bytes()
				// Only the synthetic peer writes this canonical encoding.
				// Decode replies on the reader to preserve receipt ordering.
				if bytes.HasPrefix(line, []byte(`{"id":`)) || bytes.HasPrefix(line, []byte(`{"command":`)) {
					var f frame
					if err := json.Unmarshal(line, &f); err != nil {
						group[0].fail(err.Error())
						return
					}
					id, _, _ := strings.Cut(f.ID, "/")
					r := routes[id]
					if r == nil {
						group[0].fail("unknown reply route")
						return
					}
					select {
					case r.ack <- f:
					case <-ctx.Done():
						return
					}
					continue
				}
				if mode == "drain" {
					continue
				}
				id := group[0].x.ID
				if p.Provider == "codex" {
					_, tail, _ := bytes.Cut(line, []byte(`"threadId":"`))
					thread, _, _ := bytes.Cut(tail, []byte{'"'})
					id = string(thread)
				}
				r := routes[id]
				if r == nil {
					group[0].fail("unknown route")
					return
				}
				r.lines <- bytes.Clone(line)
			}
			if err := scanner.Err(); err != nil {
				group[0].fail(err.Error())
				return
			}
			for _, l := range group {
				l.x.EOF = true
			}
		})
		if p.Provider == "codex" {
			for _, l := range group {
				_, err = routes[l.x.ID].request(ctx, "thread/start", "")
				require.NoError(t, err)
			}
		}
	}
	return func() error {
		readers.Wait()
		var joined error
		for _, cmd := range peers {
			joined = errors.Join(joined, cmd.Wait())
		}
		return joined
	}
}
