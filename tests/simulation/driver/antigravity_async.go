package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"

	native "github.com/zoumo/agent-sdk-go/client/antigravity"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/mocktest"
)

func acceptAntigravityAsync(ctx context.Context, mock *mocktest.Session, cwd string, out io.Writer) (err error) {
	run, err := mock.NewRun(ctx, mocktest.RunOptions{})
	if err != nil {
		if run != nil {
			err = errors.Join(err, run.Abort())
		}
		return err
	}
	defer func() { err = errors.Join(err, run.CloseSDK(), run.WaitError(ctx)) }()
	client, err := native.Attach(run.Writer, run.Reader, native.ConnectionOptions{})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, client.Close()) }()
	if _, err := client.Initialize(ctx, &native.Implementation{Name: "background-fixture", Version: "1"}); err != nil {
		return err
	}
	if _, err := client.Authenticate(ctx, "gemini-api-key"); err != nil {
		return err
	}
	session, err := client.NewSession(ctx, native.SessionOptions{Cwd: cwd})
	if err != nil {
		return err
	}
	const prompt = "Only run the exact command `sleep 24` once via run_command with WaitMsBeforeAsync=1000 and NotificationTimeoutSeconds=5. Immediately respond STARTED after it returns control. Do not wait, poll or run other commands. If later notified of completion reply DONE only."
	done := make(chan error, 1)
	go func() {
		_, err := client.Prompt(ctx, session.SessionID, []native.ContentBlock{{Type: "text", Text: prompt}},
			native.PromptOptions{ObservationID: "async-command"})
		done <- err
	}()

	var toolID string
	var earlyOutput, completed bool
	for {
		event, err := client.Receive(ctx)
		if err != nil {
			return err
		}
		if permission := event.Permission; permission != nil {
			input := permission.ToolCall.RawInput
			if len(input) == 0 {
				input = permission.ToolCall.Args
			}
			var command struct {
				CommandLine                string
				WaitMsBeforeAsync          int
				NotificationTimeoutSeconds int
			}
			if err := json.Unmarshal(input, &command); err != nil || command.CommandLine != "sleep 24" ||
				command.WaitMsBeforeAsync != 1000 || command.NotificationTimeoutSeconds != 5 ||
				permission.ToolCall.ToolCallID != toolID {
				return errors.New("Antigravity requested permission for a different command")
			}
			if err := permission.AllowOnce(); err != nil {
				return err
			}
			if err := permission.WaitSent(ctx); err != nil {
				return err
			}
		}
		if update := event.Update; update != nil && update.SessionID == session.SessionID {
			switch update.Kind {
			case "tool_call":
				if toolID != "" || update.Name != "run_command" || update.ToolKind != "execute" {
					return errors.New("Antigravity delivered an unexpected tool call")
				}
				toolID = update.ToolCallID
			case "agent_message_chunk":
				var content native.ContentBlock
				if err := json.Unmarshal(update.Content, &content); err != nil {
					return err
				}
				earlyOutput = earlyOutput || (toolID != "" && !completed && strings.TrimSpace(content.Text) != "")
			case "tool_call_update":
				completed = completed || (toolID != "" && update.ToolCallID == toolID && update.Status == "completed")
			}
		}
		if end := event.Prompt; end != nil {
			if err := <-done; err != nil {
				return err
			}
			if end.ID != "async-command" || end.Err != nil || end.Response.StopReason != "end_turn" || !earlyOutput || !completed {
				return errors.New("Antigravity did not deliver output, command completion and prompt completion in order")
			}
			return json.NewEncoder(out).Encode(map[string]any{
				"toolCallId": toolID, "outputBeforeToolCompletion": earlyOutput, "toolCompleted": completed,
				"stopReason": end.Response.StopReason,
			})
		}
	}
}
