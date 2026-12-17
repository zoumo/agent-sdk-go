package agentpi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/pi"
)

type delayedPromptWriter struct {
	io.WriteCloser
	release chan struct{}
}

func (w delayedPromptWriter) Write(frame []byte) (int, error) {
	n, err := w.WriteCloser.Write(frame)
	if bytes.Contains(frame, []byte(`"message":"A"`)) {
		<-w.release
	}
	return n, err
}

func TestPiIndependentInput(t *testing.T) {
	for _, name := range []string{"Submit", "Inject", "BlockedWrite", "EarlyReply", "CancelAfterReply"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				requests, input := io.Pipe()
				output, replies := io.Pipe()
				defer requests.Close()
				defer replies.Close()
				decoder := json.NewDecoder(requests)
				read := func(command, message string) string {
					t.Helper()
					var frame struct{ ID, Type, Message string }
					require.NoError(t, decoder.Decode(&frame))
					require.Equal(t, command, frame.Type)
					require.Equal(t, message, frame.Message)
					return frame.ID
				}
				reply := func(id, command, data string) {
					t.Helper()
					_, err := fmt.Fprintf(replies, `{"type":"response","id":%q,"command":%q,"success":true,"data":%s}`+"\n", id, command, data)
					require.NoError(t, err)
				}
				type result struct {
					receipt agent.InputReceipt
					err     error
				}
				var native *pi.Session
				var writer io.WriteCloser = input
				early := name == "EarlyReply" || name == "CancelAfterReply"
				release := make(chan struct{})
				if early {
					writer = delayedPromptWriter{input, release}
				}
				attached := make(chan error, 1)
				go func() {
					var err error
					native, err = pi.Attach(ctx, writer, output, "test")
					attached <- err
				}()
				reply(read("get_state", ""), "get_state", `{"sessionId":"test"}`)
				require.NoError(t, <-attached)
				defer native.Close()
				defer func() {
					if release != nil {
						close(release)
					}
				}()
				s := &injectSession{&session{core: New(Config{}), native: native, state: agent.StateIdle}}
				text := func(value string) agent.Input {
					return agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: value}}}}
				}
				results := make(chan result, 1)
				submit := func(call context.Context, message string) {
					receipt, err := s.StartOrSteer(call, text(message))
					results <- result{receipt, err}
				}
				wait, stop := context.WithCancel(ctx)
				defer stop()
				go submit(wait, "A")
				var first string
				if name != "BlockedWrite" {
					first = read("prompt", "A")
				}
				synctest.Wait()
				if early {
					reply(first, "prompt", `{"disposition":"started"}`)
					synctest.Wait()
					require.Empty(t, results, "prompt returned before Write completed")
					if name == "CancelAfterReply" {
						stop()
					} else {
						close(release)
						release = nil
					}
					got := <-results
					require.NoError(t, got.err)
					require.Equal(t, agent.InputAppliedNewWork, got.receipt.Result)
					if name == "CancelAfterReply" {
						busy, err := s.StartOrSteer(ctx, text("overlap"))
						require.NoError(t, err)
						require.Equal(t, agent.InputNotApplied, busy.Result)
						require.Equal(t, new(false), busy.Acceptance.Sent)
						close(release)
						release = nil
						synctest.Wait()
					}
					go submit(ctx, "B")
					reply(read("prompt", "B"), "prompt", `{"disposition":"queued"}`)
					got = <-results
					require.NoError(t, got.err)
					require.Equal(t, agent.InputAppliedBestEffort, got.receipt.Result)
					return
				}
				stop()
				got := <-results
				require.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(got.err))
				if name == "BlockedWrite" {
					require.Empty(t, got.receipt)
					busy, err := s.StartOrSteer(ctx, text("overlap"))
					require.NoError(t, err)
					require.Equal(t, agent.InputNotApplied, busy.Result)
					injected, err := s.Inject(ctx, text("overlap"))
					require.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(err))
					require.Equal(t, new(false), injected.Acceptance.Sent)
					first = read("prompt", "A")
					synctest.Wait()
				} else {
					require.Equal(t, agent.InputReceipt{Acceptance: agent.Acceptance{Sent: new(true)}}, got.receipt)
				}
				require.Equal(t, agent.StateIdle, s.Status().State)
				if name == "Inject" {
					go func() {
						receipt, err := s.Inject(ctx, text("B"))
						results <- result{agent.InputReceipt{Acceptance: receipt.Acceptance}, err}
					}()
					second := read("prompt", `/agent-sdk-inject [{"type":"text","text":"B"}]`)
					reply(first, "prompt", `{"disposition":"started"}`)
					reply(second, "prompt", `{"disposition":"handled"}`)
					got = <-results
					require.Empty(t, s.submission.active)
				} else {
					go submit(ctx, "B")
					second := read("prompt", "B")
					reply(second, "prompt", `{"disposition":"started"}`)
					got = <-results
					reply(first, "prompt", `{"disposition":"queued"}`)
					synctest.Wait()
					require.Equal(t, agent.InputAppliedNewWork, got.receipt.Result)
					require.NotEmpty(t, got.receipt.Submission)
					require.Equal(t, got.receipt.Submission, s.submission.active)
				}
				require.NoError(t, got.err)
				require.Equal(t, agent.Acceptance{Sent: new(true), NativeAccepted: new(true)}, got.receipt.Acceptance)
			})
		})
	}
}
