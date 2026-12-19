package codexsim

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"reflect"

	recording "github.com/zoumo/agent-sdk-go/internal/testsupport/codex/replay"
)

// Older ordinary-resume captures predate the metadata probe. Use only the
// earlier start response for this synthetic exchange. When a capture includes
// the read, Replay owns the entire conversation.
func legacyResumeSnapshot(frames []recording.Frame) (json.RawMessage, error) {
	var startID, thread json.RawMessage
	for _, frame := range frames {
		var msg struct {
			ID     json.RawMessage
			Method string
			Result struct{ Thread json.RawMessage }
		}
		if err := json.Unmarshal(frame.Wire, &msg); err != nil {
			return nil, err
		}
		if frame.Direction == "c2s" {
			switch msg.Method {
			case "thread/start":
				startID = msg.ID
			case "thread/read":
				return nil, nil
			case "thread/resume":
				if len(thread) == 0 {
					return nil, errors.New("missing thread/start response before resume")
				}
				return thread, nil
			}
		} else if len(startID) != 0 && string(msg.ID) == string(startID) {
			thread = msg.Result.Thread
		}
	}
	return nil, errors.New("missing recorded thread/resume")
}

// Forward complete lines so a synthetic reply cannot split a native frame.
func forwardRecordedFrames(src io.ReadCloser, dst *io.PipeWriter) {
	defer src.Close()
	reader := bufio.NewReader(src)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			if _, writeErr := dst.Write(line); writeErr != nil {
				return
			}
		}
		if err != nil {
			_ = dst.CloseWithError(err)
			return
		}
	}
}

type resumeProbe struct {
	id     string
	thread json.RawMessage
}

func (w *admissionWriter) Write(frame []byte) (int, error) {
	probe := w.probe.Swap(nil)
	if probe == nil {
		n, err := w.WriteCloser.Write(frame)
		if w.terminalRefresh != nil && err == nil && n == len(frame) {
			var request struct{ Method string }
			if json.Unmarshal(frame, &request) == nil && request.Method == "thread/backgroundTerminals/list" {
				select {
				case w.terminalRefresh <- struct{}{}:
				default:
					return n, errors.New("unexpected concurrent background terminal refresh")
				}
			}
		}
		return n, err
	}
	var request map[string]any
	decoder := json.NewDecoder(bytes.NewReader(frame))
	decoder.UseNumber()
	if err := decoder.Decode(&request); err != nil {
		return 0, err
	}
	expected := map[string]any{
		"method": "thread/read",
		"params": map[string]any{"threadId": probe.id, "includeTurns": false},
	}
	id, ok := request["id"].(json.Number)
	delete(request, "id")
	if !ok || decoder.Decode(new(any)) != io.EOF || !reflect.DeepEqual(request, expected) {
		return 0, errors.New("expected metadata-only thread/read for the closed session")
	}
	reply := map[string]any{"id": id, "result": map[string]any{"thread": probe.thread}}
	if err := json.NewEncoder(w.replies).Encode(reply); err != nil {
		return 0, err
	}
	return len(frame), nil
}
