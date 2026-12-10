package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/nativepeer"
)

// One Codex process carries both threads. Claude starts a separate process per attachment.
type nativeWire struct{ mu sync.Mutex }

const stampTemplate int64 = 1111111111111111111

func (w *nativeWire) send(frame obj, claude, fact bool) {
	data, err := json.Marshal(frame)
	demand(err)
	if claude {
		data = nativepeer.CompleteClaudeFrame(data)
	}
	data = append(data, '\n')
	// Stamp the already encoded complete frame immediately before writing it.
	var offset int
	if fact {
		offset = bytes.Index(data, []byte(",1111111111111111111,"))
		if offset < 0 {
			panic("missing fact timestamp slot")
		}
		offset++
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if fact {
		stamp := strconv.AppendInt(data[offset:offset:offset+19], time.Now().UnixNano(), 10)
		if len(stamp) != 19 {
			panic("unexpected timestamp width")
		}
	}
	_, err = os.Stdout.Write(data)
	demand(err)
}

type nativeSession struct {
	id                 string
	epoch              int64
	inputCount, onTime int
	inputLag           []int64
	outputDone         chan struct{}
	inputDone          chan struct{}
	wire               *nativeWire
	seq                int
}

func (s *nativeSession) received(text string) bool {
	if s.epoch == 0 {
		var err error
		s.epoch, err = strconv.ParseInt(text, 10, 64)
		demand(err)
		return true
	}
	i := s.inputCount
	now := time.Now().UnixNano()
	_, err := parseBody(text, s.id, "i", i, 4096)
	demand(err)
	ir, warm, hold := num("LOAD_IR"), num("LOAD_WARM"), num("LOAD_HOLD")
	if i >= ir*warm {
		s.inputLag = append(s.inputLag, now-s.epoch-int64(i)*1e9/int64(ir))
		if now < s.epoch+int64(warm+hold)*1e9 {
			s.onTime++
		}
	}
	s.inputCount++
	if s.inputCount == ir*(warm+hold) {
		close(s.inputDone)
		go func() {
			<-s.outputDone
			b, err := json.Marshal(obj{"received": s.inputCount, "onTime": s.onTime, "scheduleP99": score(s.inputLag)})
			demand(err)
			p := filepath.Join(os.Getenv("LOAD_DIR"), s.id+".peer")
			demand(os.WriteFile(p+".tmp", b, 0o600))
			demand(os.Rename(p+".tmp", p))
		}()
	}
	return false
}

func (s *nativeSession) output(provider string) {
	defer close(s.outputDone)
	fr := num("LOAD_FR")
	total := (num("LOAD_HOLD") + num("LOAD_WARM")) * fr
	turn := "work-" + s.id
	if provider == "codex" {
		s.codexNotify("turn/started", obj{"turn": turnState(turn, "inProgress")}, false)
	} else {
		s.claudeEvent("state", 0, "running")
	}
	for i := range total {
		waitNS(s.epoch + int64(i)*1e9/int64(fr))
		item := "tool-" + strconv.Itoa(i)
		if provider == "claude" {
			s.claudeEvent("message_start", i, "")
			s.claudeEvent("block_start", i, "")
		}
		for j := range 4 {
			text := body(s.id, "p", i*4+j, 2048, 0)
			if provider == "codex" {
				s.codexNotify("item/agentMessage/delta", obj{"turnId": turn, "itemId": item, "delta": text}, false)
			} else {
				s.claudeEvent("delta", i, text)
			}
		}
		text := body(s.id, "f", i, 8192, stampTemplate)
		if provider == "codex" {
			s.codexNotify("item/completed", obj{"turnId": turn, "completedAtMs": 1700000000123, "item": obj{"id": item, "type": "commandExecution", "command": "fixture", "cwd": "/tmp", "processId": nil, "status": "completed", "commandActions": []any{}, "aggregatedOutput": text, "exitCode": 0, "durationMs": 1}}, true)
		} else {
			s.claudeEvent("block_stop", i, "")
			s.claudeEvent("message_stop", i, "")
			s.claudeEvent("tool_call", i, "")
			s.claudeEvent("tool_result", i, text)
		}
	}
	<-s.inputDone
	if provider == "codex" {
		s.codexNotify("turn/completed", obj{"turn": turnState(turn, "completed")}, false)
	} else {
		s.claudeEvent("state", 0, "idle")
	}
}

func turnState(id, status string) obj {
	return obj{"id": id, "status": status, "items": []any{}, "error": nil}
}

func (s *nativeSession) codexNotify(method string, params obj, fact bool) {
	params["threadId"] = s.id
	s.wire.send(obj{"method": method, "params": params}, false, fact)
}

func nativePeer(provider string) error {
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 8192), 8<<20)
	w := new(nativeWire)
	sessions := make(map[string]*nativeSession)
	newSession := func(id string) *nativeSession {
		s := &nativeSession{id: id, wire: w, inputDone: make(chan struct{}), outputDone: make(chan struct{})}
		sessions[id] = s
		return s
	}
	if provider == "claude" {
		s := newSession(os.Getenv("LOAD_ID"))
		for scanner.Scan() {
			var req struct {
				Type, RequestID string
				ID              string `json:"request_id"`
				Request         struct{ Subtype, Cwd string }
				Message         struct{ Content string }
			}
			if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
				return err
			}
			if req.Type == "control_request" {
				r := obj{}
				switch req.Request.Subtype {
				case "initialize":
					r["current_permission_mode"] = "bypassPermissions"
				case "claim_session":
					r = obj{"status": "ok", "session_id": s.id, "cwd": req.Request.Cwd}
				case "get_settings":
					r["effective"] = obj{"sandbox": obj{"enabled": false}}
				}
				w.send(obj{"type": "control_response", "response": obj{"request_id": req.ID, "subtype": "success", "response": r}}, false, false)
			} else if req.Type == "user" && s.received(req.Message.Content) {
				go s.output(provider)
			}
		}
		return scanner.Err()
	}
	for scanner.Scan() {
		var req struct {
			ID     json.RawMessage
			Method string
			Params struct {
				ThreadID string
				Input    []struct{ Text string }
			}
		}
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			return err
		}
		var result any
		switch req.Method {
		case "initialize":
			result = obj{"userAgent": "sdk-pressure", "codexHome": "/synthetic", "platformFamily": "unix", "platformOs": "synthetic"}
		case "initialized":
			continue
		case "config/read":
			result = obj{"config": obj{"features": obj{"multi_agent_v2": false}}, "origins": obj{}}
		case "thread/start":
			id := "codex-" + strconv.Itoa(len(sessions)+1)
			newSession(id)
			result = obj{"thread": nativepeer.Thread(id), "cwd": "/synthetic", "model": "synthetic", "modelProvider": "synthetic", "approvalPolicy": "never", "approvalsReviewer": "user", "sandbox": obj{"type": "dangerFullAccess"}}
		case "turn/start":
			s := sessions[req.Params.ThreadID]
			if s == nil || len(req.Params.Input) != 1 {
				return fmt.Errorf("unexpected input for %q", req.Params.ThreadID)
			}
			first := s.received(req.Params.Input[0].Text)
			result = obj{"turn": turnState("work-"+s.id, "inProgress")}
			w.send(obj{"id": req.ID, "result": result}, false, false)
			if first {
				go s.output(provider)
			}
			continue
		case "thread/unsubscribe":
			result = obj{"status": "unsubscribed"}
		default:
			return fmt.Errorf("unhandled Codex method %q", req.Method)
		}
		w.send(obj{"id": req.ID, "result": result}, false, false)
	}
	return scanner.Err()
}

func (s *nativeSession) claudeEvent(kind string, item int, text string) {
	s.seq++
	itemID := "item-" + strconv.Itoa(item)
	frame := obj{"session_id": s.id, "uuid": fmt.Sprintf("20000000-0000-4000-8000-%012d", s.seq)}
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
	s.wire.send(frame, true, kind == "tool_result")
}
