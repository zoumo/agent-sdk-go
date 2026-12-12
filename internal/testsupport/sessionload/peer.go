//go:build darwin || linux

package sessionload

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"

	claudetypes "github.com/zoumo/agent-sdk-go/client/claude/types"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/nativepeer"
)

type (
	obj  = map[string]any
	Peer struct {
		Plan
		N int
	}
)

type lane struct {
	Peer
	epoch   int64
	journal Journal
	done    chan struct{}
	wire    *wire
	seq     int
}
type wire struct{ mu sync.Mutex }

func (w *wire) send(frame obj, claude bool, fact *Fact) {
	data, err := json.Marshal(frame)
	demand(err)
	if claude {
		data = nativepeer.CompleteClaudeFrame(data)
	}
	data = append(data, '\n')
	w.mu.Lock()
	defer w.mu.Unlock()
	if fact != nil {
		fact.Write = Tick()
	}
	_, err = os.Stdout.Write(data)
	demand(err)
}

func (s *lane) receive(text, submission string) bool {
	if s.epoch == 0 {
		var err error
		s.epoch, err = strconv.ParseInt(text, 10, 64)
		demand(err)
		return true
	}
	i := len(s.journal.Inputs)
	if i >= s.Count(s.Input) {
		panic("extra native input")
	}
	_, err := s.Verify(text, s.N, "i", i)
	demand(err)
	s.journal.Inputs = append(s.journal.Inputs, Input{Tick(), submission})
	if len(s.journal.Inputs) == s.Count(s.Input) {
		close(s.done)
	}
	return false
}

func (s *lane) output() {
	id := s.ID(s.N)
	turn := "work-" + id
	notify := func(method string, params obj, f *Fact) {
		params["threadId"] = id
		s.wire.send(obj{"method": method, "params": params}, false, f)
	}
	update := func(o obj, f *Fact) {
		s.wire.send(obj{"jsonrpc": "2.0", "method": "session/update", "params": obj{"sessionId": id, "update": o}}, false, f)
	}
	switch s.Provider {
	case "codex":
		notify("turn/started", obj{"turn": turnState(turn, "inProgress")}, nil)
	case "claude":
		s.claudeEvent("state", 0, "running", nil)
	case "pi":
		s.wire.send(obj{"type": "agent_start"}, false, nil)
	}
	for i := range s.journal.Facts {
		Wait(s.Slot(s.epoch, i, s.Output))
		f := &s.journal.Facts[i]
		item := s.Item(s.N, i)
		var text string
		if s.Native() {
			f.Generated = Tick()
			text = s.Body(s.N, "f", i, 0)
		}
		switch s.Provider {
		case "claude":
			s.claudeEvent("message_start", i, "", nil)
			s.claudeEvent("block_start", i, "", nil)
		case "pi":
			s.wire.send(obj{"type": "message_start", "message": obj{"role": "assistant", "content": []any{}}}, false, nil)
		}
		for k := range 4 {
			switch s.Provider {
			case "codex":
				notify("item/agentMessage/delta", obj{"turnId": turn, "itemId": item, "delta": text[k*2048 : (k+1)*2048]}, nil)
			case "claude":
				s.claudeEvent("delta", i, text[k*2048:(k+1)*2048], nil)
			case "pi":
				s.wire.send(obj{"type": "message_update", "assistantMessageEvent": obj{"type": "text_delta", "delta": s.Body(s.N, "p", 4*i+k, 0), "contentIndex": 0}}, false, nil)
			default:
				update(obj{"sessionUpdate": "agent_message_chunk", "content": obj{"type": "text", "text": s.Body(s.N, "p", 4*i+k, 0)}}, nil)
			}
		}
		if !s.Native() {
			f.Generated = Tick()
			text = s.Body(s.N, "f", i, f.Generated)
		}
		switch s.Provider {
		case "codex":
			notify("item/completed", obj{"turnId": turn, "completedAtMs": 1700000000123, "item": obj{"id": item, "type": "commandExecution", "command": "fixture", "cwd": "/tmp", "processId": nil, "status": "completed", "commandActions": []any{}, "aggregatedOutput": text, "exitCode": 0, "durationMs": 1}}, f)
		case "claude":
			s.claudeEvent("block_stop", i, "", nil)
			s.claudeEvent("message_stop", i, "", nil)
			s.claudeEvent("tool_call", i, "", nil)
			s.claudeEvent("tool_result", i, text, f)
		case "pi":
			s.wire.send(obj{"type": "tool_execution_end", "toolName": "read", "toolCallId": item, "result": obj{"content": []obj{{"type": "text", "text": text}}}}, false, f)
		default:
			update(obj{"sessionUpdate": "tool_call", "toolCallId": item, "title": "read", "kind": "read", "status": "completed", "content": []obj{{"type": "content", "content": obj{"type": "text", "text": text}}}}, f)
		}
	}
	<-s.done
	switch s.Provider {
	case "codex":
		notify("turn/completed", obj{"turn": turnState(turn, "completed")}, nil)
	case "claude":
		s.claudeEvent("state", 0, "idle", nil)
	}
	path := s.Path(s.N)
	b, err := json.Marshal(s.journal)
	demand(err)
	demand(os.WriteFile(path+".tmp", b, 0o600))
	demand(os.Rename(path+".tmp", path))
}

func turnState(id, status string) obj {
	return obj{"id": id, "status": status, "items": []any{}, "error": nil}
}

func (s *lane) claudeEvent(kind string, item int, text string, fact *Fact) {
	s.seq++
	itemID := strings.TrimSuffix(s.Item(s.N, item), "-call")
	frame := obj{"session_id": s.ID(s.N), "uuid": fmt.Sprintf("20000000-0000-4000-8000-%012d", s.seq)}
	switch kind {
	case "state":
		frame["type"] = "system"
		frame["subtype"] = "session_state_changed"
		frame["state"] = text
	case "tool_call":
		frame["type"] = "assistant"
		frame["message"] = obj{"id": itemID + "-tool", "content": []obj{{"type": "tool_use", "id": itemID + "-call", "name": "Read", "input": obj{"file_path": "synthetic.txt"}, "apiBlockIndex": 0}}}
	case "tool_result":
		frame["type"] = "user"
		frame["message"] = obj{"content": []obj{{"type": "tool_result", "tool_use_id": itemID + "-call", "content": text, "is_error": false}}}
	default:
		frame["type"] = "stream_event"
		event := obj{"type": kind}
		switch kind {
		case "message_start":
			event["message"] = obj{"id": itemID}
		case "block_start":
			event = obj{"type": "content_block_start", "index": 0, "content_block": obj{"type": "text", "text": ""}}
		case "delta":
			event = obj{"type": "content_block_delta", "index": 0, "delta": obj{"type": "text_delta", "text": text}}
		case "block_stop":
			event = obj{"type": "content_block_stop", "index": 0}
		}
		frame["event"] = event
	}
	s.wire.send(frame, true, fact)
}

// Serve reads requests independently from each absolute-time output loop.
func Serve(config string) error {
	var p Peer
	demand(json.Unmarshal([]byte(config), &p))
	w := new(wire)
	sessions := map[string]*lane{}
	open := func(n int) *lane {
		s := &lane{Peer: Peer{p.Plan, n}, wire: w, done: make(chan struct{}), journal: Journal{Inputs: make([]Input, 0, p.Count(p.Input)), Facts: make([]Fact, p.Count(p.Output))}}
		sessions[p.ID(n)] = s
		return s
	}
	var s *lane
	if p.Provider != "codex" {
		s = open(p.N)
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 8192), 8<<20)
	for scanner.Scan() {
		if p.Provider == "claude" {
			var req struct {
				Type    string
				ID      string `json:"request_id"`
				Request struct{ Subtype, Cwd string }
			}
			demand(json.Unmarshal(scanner.Bytes(), &req))
			if req.Type == "control_request" {
				r := obj{}
				switch req.Request.Subtype {
				case "initialize":
					r["current_permission_mode"] = "bypassPermissions"
				case "claim_session":
					r = obj{"status": "ok", "session_id": p.ID(p.N), "cwd": req.Request.Cwd}
				case "get_settings":
					r["effective"] = obj{"sandbox": obj{"enabled": false}}
				default:
					return fmt.Errorf("unknown control request %s", req.Request.Subtype)
				}
				w.send(obj{"type": "control_response", "response": obj{"request_id": req.ID, "subtype": "success", "response": r}}, false, nil)
				continue
			}
			var input claudetypes.Event
			demand(json.Unmarshal(scanner.Bytes(), &input))
			if input.Type != "user" || input.User == nil || input.User.Role != "user" || input.User.Content.Text == nil || input.UUID == "" || input.SessionID != "" || input.ParentToolUseID != nil {
				return errors.New("invalid user frame")
			}
			if s.receive(*input.User.Content.Text, input.UUID) {
				go s.output()
			}
			continue
		}
		var req struct {
			ID                    json.RawMessage
			Type, Method, Message string
			Params                struct {
				ThreadID, SessionID string
				Input, Prompt       []struct{ Type, Text string }
			}
		}
		demand(json.Unmarshal(scanner.Bytes(), &req))
		var result any
		var first bool
		method := req.Method
		if p.Provider == "pi" {
			method = req.Type
		}
		switch method {
		case "initialize":
			result = obj{"protocolVersion": 1, "agentCapabilities": obj{}}
			if p.Provider == "codex" {
				result = obj{"userAgent": "sdk-pressure", "codexHome": "/synthetic", "platformFamily": "unix", "platformOs": "synthetic"}
			}
		case "initialized":
			continue
		case "config/read":
			result = obj{"config": obj{"features": obj{"multi_agent_v2": false}}, "origins": obj{}}
		case "thread/start":
			n := len(sessions) + 1
			open(n)
			result = obj{"thread": nativepeer.Thread(p.ID(n)), "cwd": "/synthetic", "model": "synthetic", "modelProvider": "synthetic", "approvalPolicy": "never", "approvalsReviewer": "user", "sandbox": obj{"type": "dangerFullAccess"}}
		case "thread/unsubscribe":
			result = obj{"status": "unsubscribed"}
		case "turn/start":
			s = sessions[req.Params.ThreadID]
			if s == nil || len(req.Params.Input) != 1 || req.Params.Input[0].Type != "text" {
				return errors.New("invalid Codex request")
			}
			turn := "work-" + req.Params.ThreadID
			first = s.receive(req.Params.Input[0].Text, turn)
			result = obj{"turn": turnState(turn, "inProgress")}
		case "session/new":
			result = obj{"sessionId": p.ID(p.N)}
		case "get_state":
			result = obj{"sessionId": p.ID(p.N), "thinkingLevel": "off", "isStreaming": s.epoch != 0}
		case "prompt":
			first = s.receive(req.Message, "")
			disp := "queued"
			if first {
				disp = "started"
			}
			result = obj{"disposition": disp}
		case "session/prompt":
			if req.Params.SessionID != p.ID(p.N) || len(req.Params.Prompt) != 1 {
				return errors.New("invalid ACP prompt")
			}
			first = s.receive(req.Params.Prompt[0].Text, "")
			result = obj{"stopReason": "end_turn"}
		default:
			if p.Provider == "codex" {
				return fmt.Errorf("unexpected method %q", method)
			}
			result = obj{}
		}
		response := obj{"id": req.ID, "result": result}
		switch p.Provider {
		case "pi":
			response = obj{"type": "response", "command": method, "id": req.ID, "success": true, "data": result}
		case "antigravity":
			response["jsonrpc"] = "2.0"
		}
		w.send(response, false, nil)
		if first {
			go s.output()
		}
	}
	return scanner.Err()
}
