package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/mocktest"
)

func assertAntigravityCoreStop(ctx context.Context, core agent.Core, opts agent.OpenOptions, id string) error {
	for range 2 {
		if err := core.Stop(ctx); err != nil {
			return err
		}
	}
	_, startErr := core.Start(ctx)
	_, openErr := core.Open(ctx, opts)
	_, resumeErr := core.Resume(ctx, agent.ResumeOptions{SessionID: id, OpenOptions: opts})
	for _, op := range []struct {
		name string
		err  error
	}{{"start", startErr}, {"open", openErr}, {"resume", resumeErr}} {
		var stopped *agent.Error
		if !errors.As(op.err, &stopped) || stopped.Code != agent.ErrorClosed || stopped.Reason != agent.ErrorReasonCoreStopped {
			return errors.Join(fmt.Errorf("antigravity: %s did not reject a stopped Core", op.name), op.err)
		}
	}
	return nil
}

type antigravityHistoryReplayInput struct {
	io.WriteCloser
	consumed, done, canceled <-chan struct{}
}

func (input antigravityHistoryReplayInput) Close() error {
	// Attach closes input before output. Keep both pipes open until strict
	// replay sends any notifications recorded after the load response.
	select {
	case <-input.consumed:
	case <-input.done:
	case <-input.canceled:
	}
	return input.WriteCloser.Close()
}

func finishAntigravityHistory(ctx context.Context, run *mocktest.Run, cause error) error {
	if run == nil {
		return errors.Join(cause, errors.New("antigravity: history probe did not start"))
	}
	if cause != nil {
		cause = errors.Join(cause, run.Abort())
	}
	_, err := run.Wait(ctx)
	return errors.Join(cause, err)
}

func assertAntigravityMainHistory(history agent.MainHistory, id string, prompts, replies []string, out io.Writer) error {
	if id == "" || history.SessionID != id {
		return errors.New("antigravity: history returned the wrong main session")
	}
	var blocks []agent.HistoryMessage
	for _, message := range history.Messages {
		if message.Content.Text == nil {
			return errors.New("antigravity: expected only text in saved history")
		}
		if n := len(blocks); n > 0 && blocks[n-1].Role == message.Role {
			blocks[n-1].Content.Text.Text += message.Content.Text.Text
		} else {
			blocks = append(blocks, agent.HistoryMessage{
				Role:    message.Role,
				Content: agent.ContentBlock{Text: &agent.ContentBlockText{Text: message.Content.Text.Text}},
			})
		}
	}
	if len(blocks) != 2*len(prompts) || len(prompts) != len(replies) {
		return errors.New("antigravity: incomplete or out-of-order main history")
	}
	for i, prompt := range prompts {
		user, assistant := blocks[2*i], blocks[2*i+1]
		if user.Role != agent.HistoryRoleUser || user.Content.Text.Text != prompt ||
			assistant.Role != agent.HistoryRoleAssistant || strings.TrimSpace(assistant.Content.Text.Text) != replies[i] {
			return fmt.Errorf("antigravity: saved main history differs at turn %d", i+1)
		}
	}
	required := []agent.HistoryLimitation{
		agent.HistoryNoMessageBoundaries, agent.HistoryNoNativeRecordIDs, agent.HistoryNoNativeParentChain,
		agent.HistoryNoNativeCursor, agent.HistoryNoNativePagination,
	}
	for _, limit := range required {
		if !slices.Contains(history.Limitations, limit) {
			return fmt.Errorf("antigravity: missing history limitation %s", limit)
		}
	}
	return json.NewEncoder(out).Encode(history)
}
