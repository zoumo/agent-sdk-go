package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
	native "github.com/zoumo/agent-sdk-go/client/antigravity"
)

var antigravityWorkflows = map[string]struct {
	promptCount      int
	run              func(context.Context, antigravityWorkflow) error
	maxPendingFrames int
}{
	// Strict replay can deliver the entire remaining streamed turn in one burst
	// once it matches the second prompt.
	"SDK-CASE-005": {promptCount: 2, run: antigravitySteer, maxPendingFrames: 2048},
	"SDK-CASE-006": {promptCount: 1, run: antigravityFiles},
	"SDK-CASE-010": {promptCount: 1, run: antigravityAllowCommand},
	"SDK-CASE-011": {promptCount: 1, run: antigravityDenyCommand},
	"SDK-CASE-031": {promptCount: 1, run: antigravityCloseSession},
}

type antigravityWorkflow struct {
	session       agent.Session
	stream        agent.EventStream
	client        *native.Client
	commandMarker string
	prompts       []string
	project       string
	files         map[string]string
	root          string
	out           io.Writer
	close         func() error
	stop          func(string) error
}

func antigravityInput(text string) agent.Input {
	return agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: text}}}}
}

func (w antigravityWorkflow) submit(ctx context.Context, index int) (agent.InputReceipt, error) {
	receipt, err := w.session.StartOrSteer(ctx, antigravityInput(w.prompts[index]))
	if err == nil && (receipt.Submission == "" || receipt.Result != agent.InputAppliedBestEffort ||
		receipt.Acceptance.Sent == nil || !*receipt.Acceptance.Sent) {
		err = errors.New("antigravity: did not confirm the prompt write")
	}
	return receipt, err
}

func (w antigravityWorkflow) next(ctx context.Context) (agent.Event, error) {
	event, err := w.stream.Next(ctx)
	if err == nil && event.SessionID != w.session.ID() {
		err = errors.New("antigravity: event has the wrong session identity")
	}
	return event, err
}

func antigravitySteer(ctx context.Context, w antigravityWorkflow) error {
	send := func(index int) error {
		receipt, err := w.session.StartOrSteer(ctx, antigravityInput(w.prompts[index]))
		if err != nil {
			return err
		}
		if receipt.Acceptance.Sent == nil || !*receipt.Acceptance.Sent {
			return errors.New("antigravity: did not confirm the complete prompt write")
		}
		return json.NewEncoder(w.out).Encode(map[string]any{"promptWritten": index + 1})
	}
	if err := send(0); err != nil {
		return err
	}
	for {
		event, err := w.next(ctx)
		if err != nil {
			return err
		}
		switch payload := event.Payload.(type) {
		case agent.MessageChunk:
			var text strings.Builder
			appendAntigravityText(&text, payload.Content)
			if strings.TrimSpace(text.String()) != "" {
				if err := send(1); err != nil {
					return err
				}
				return writeAntigravityChecks(w.out, "progress-before-send", "complete-native-write")
			}
		case agent.StateUpdatePayload:
			if payload.State != nil && *payload.State == agent.StateIdle {
				return errors.New("antigravity: first turn ended before prompt progress")
			}
		}
	}
}

func appendAntigravityText(text *strings.Builder, content []agent.ContentBlock) {
	for _, block := range content {
		if block.Text != nil {
			text.WriteString(block.Text.Text)
		}
	}
}

func antigravityFiles(ctx context.Context, w antigravityWorkflow) error {
	contents := w.files["read-marker.txt"]
	marker := strings.TrimSpace(contents)
	if marker == "" || strings.Contains(w.prompts[0], marker) {
		return errors.New("antigravity: file marker is missing or disclosed in the prompt")
	}
	readPath := filepath.Join(w.project, "read-marker.txt")
	writePath := filepath.Join(w.project, "written-marker.txt")
	if _, err := w.submit(ctx, 0); err != nil {
		return err
	}
	log := json.NewEncoder(w.out)
	var text strings.Builder
	var readID, writeID string
	readDone, writeDone, answered := false, false, false
	for {
		event, err := w.next(ctx)
		if err != nil {
			return err
		}
		switch payload := event.Payload.(type) {
		case agent.MessageChunk:
			appendAntigravityText(&text, payload.Content)
		case agent.ToolCallPayload:
			if payload.ID == "" || event.ItemID != payload.ID {
				return errors.New("antigravity: invalid file tool call identity or status")
			}
			input, _ := payload.RawInput.(map[string]any)
			switch {
			case payload.ToolName == "read_file" && payload.Kind == agent.ToolKindRead && input["Path"] == readPath &&
				fileToolInProgress(readID, readDone, payload):
				readID = payload.ID
			case readDone && payload.ID != readID && payload.ToolName == "write_file" && payload.Kind == agent.ToolKindEdit &&
				input["Path"] == writePath && input["Content"] == contents && fileToolInProgress(writeID, writeDone, payload):
				writeID = payload.ID
			default:
				return errors.New("antigravity: unexpected file tool call")
			}
			if err := log.Encode(payload); err != nil {
				return err
			}
		case agent.ToolResultPayload:
			if payload.ID == "" || event.ItemID != payload.ID || payload.Status != "completed" {
				return errors.New("antigravity: file tool result missing or incomplete")
			}
			switch {
			case payload.ID == readID && payload.ToolName == "read_file" && !readDone && strings.Contains(fileToolText(payload.RawOutput), marker):
				readDone = true
			case payload.ID == writeID && payload.ToolName == "write_file" && answered && !writeDone:
				writeDone = true
			default:
				return errors.New("antigravity: unexpected file tool result")
			}
			if err := log.Encode(payload); err != nil {
				return err
			}
		case agent.InteractionRequestedPayload:
			if !readDone || answered || writeID == "" || payload.Request.Kind != agent.InteractionPermission ||
				payload.Request.ToolCallID != writeID {
				return errors.New("antigravity: unexpected file permission request")
			}
			if err := answerAntigravity(ctx, w.session, "SDK-CASE-006", payload, nil); err != nil {
				return err
			}
			answered = true
		case agent.StateUpdatePayload:
			if payload.State == nil || *payload.State != agent.StateIdle {
				continue
			}
			if payload.Error != nil || payload.StopReason != "end_turn" || !readDone || !writeDone || strings.TrimSpace(text.String()) != marker {
				return errors.New("antigravity: file-tool prompt did not finish with both tool results and the marker")
			}
			if err := assertAntigravityFileDiff(w.root, writeID, writePath, contents); err != nil {
				return err
			}
			if err := log.Encode(map[string]any{"sessionId": w.session.ID(), "text": text.String(), "stopReason": payload.StopReason}); err != nil {
				return err
			}
			return writeAntigravityChecks(w.out, "tool-call", "tool-result", "task-result")
		}
	}
}

func fileToolInProgress(id string, done bool, call agent.ToolCallPayload) bool {
	if id == "" {
		return call.Status == "in_progress"
	}
	return id == call.ID && !done && (call.Status == "pending" || call.Status == "in_progress")
}

func fileToolText(output *any) string {
	if output == nil {
		return ""
	}
	text, _ := (*output).(string)
	return text
}

func antigravityCloseSession(ctx context.Context, w antigravityWorkflow) error {
	if err := antigravityTurn(ctx, w.session, w.stream, w.out, "", w.project, w.prompts[0], "Ready", antigravityContentAndForms{}, nil, w.root); err != nil {
		return err
	}
	if _, err := w.client.CloseSession(ctx, w.session.ID()); err != nil {
		return err
	}
	_, err := w.client.Prompt(ctx, w.session.ID(), []native.ContentBlock{{Type: "text", Text: w.prompts[0]}}, native.PromptOptions{})
	var rejection *native.RPCError
	if !errors.As(err, &rejection) || rejection.Code != -32602 {
		return errors.New("antigravity: native peer did not reject the stale session prompt")
	}
	if err := w.close(); err != nil {
		return err
	}
	receipt, err := w.session.StartOrSteer(ctx, antigravityInput(w.prompts[0]))
	if agent.CodeOf(err) != agent.ErrorClosed || receipt.Result != agent.InputNotApplied ||
		receipt.Acceptance.Sent == nil || *receipt.Acceptance.Sent {
		return errors.New("antigravity: Go session accepted a prompt after closing")
	}
	if _, err := w.stream.Next(ctx); !errors.Is(err, io.EOF) {
		return errors.New("antigravity: closed session event stream did not reach EOF")
	}
	select {
	case <-w.session.Done():
	default:
		return errors.New("antigravity: Go session did not finish closing")
	}
	select {
	case <-w.client.Done():
	default:
		return errors.New("antigravity: closed session still owns a native client")
	}
	if err := w.session.Err(); err != nil {
		return err
	}
	if err := w.stop(w.session.ID()); err != nil {
		return err
	}
	if err := json.NewEncoder(w.out).Encode(map[string]any{
		"coreStopped": true, "repeatedStopSucceeded": true, "stoppedOperationsRejected": []string{"start", "open", "resume"},
		"nativeCloseAcknowledged": true, "nativeStalePromptErrorCode": rejection.Code, "nativeClientClosed": true,
		"localPromptRejected": true, "sessionEOF": true, "transport": "attached-replay",
	}); err != nil {
		return err
	}
	return writeAntigravityChecks(w.out, "session-close", "core-stop", "stop-once", "post-stop-rejection")
}
