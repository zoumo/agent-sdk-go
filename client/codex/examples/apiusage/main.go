// Submit a live Codex turn and answer its native requests from the terminal.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/zoumo/agent-sdk-go/client/codex"
	"github.com/zoumo/agent-sdk-go/client/codex/types"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) != 3 {
		return errors.New("usage: apiusage /path/to/codex 'prompt'")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	client, err := codex.NewStdio(ctx, codex.StdioOptions{
		Executable: os.Args[1], Args: []string{"app-server"},
		Initialize: types.InitializeParams{ClientInfo: types.ClientInfo{Name: "apiusage", Version: "1"}},
	})
	if err != nil {
		return err
	}
	defer client.Close()
	session, err := codex.Open(ctx, codex.SessionOptions{Client: client, Thread: types.ThreadStartParams{
		Ephemeral: types.Some(true), Sandbox: types.Some(types.SandboxModeReadOnly),
		ApprovalPolicy: types.Some(types.AskForApproval{Value: types.Ptr(types.ApprovalPolicyOnRequest)}),
	}})
	if err != nil {
		return err
	}
	defer func() { _ = session.Abort() }()
	submitted, err := session.Submit(ctx, codex.Input{Input: []types.UserInput{{Text: &types.TextUserInput{Text: os.Args[2]}}}})
	if err != nil {
		return err
	}
	input := json.NewDecoder(os.Stdin)
	for {
		record, err := session.Receive(ctx)
		if err != nil {
			return err
		}
		if record.Request != nil {
			if err := reply(ctx, input, record.Request); err != nil {
				return err
			}
		}
		if record.Observation != nil {
			fmt.Println("observation", record.Observation.Reason)
		}
		if record.Event == nil {
			continue
		}
		if record.Event.DecodeError != nil {
			return record.Event.DecodeError
		}
		switch event := record.Event.Data.(type) {
		case *types.AgentMessageDeltaNotification:
			fmt.Print(event.Delta)
		case *types.TurnCompletedNotification:
			if event.ThreadID == session.ThreadID() && event.Turn.ID == submitted.Response.Turn.ID {
				fmt.Println()
				if event.Turn.Status != types.TurnStatusCompleted {
					return fmt.Errorf("turn %s: %s", event.Turn.ID, event.Turn.Status)
				}
				return nil
			}
		}
	}
}

func reply(ctx context.Context, input *json.Decoder, request *codex.IncomingRequest) error {
	params, err := request.Data()
	if err != nil {
		return err
	}
	var result any
	switch params.(type) {
	case *types.CommandExecutionRequestApprovalParams:
		result = new(types.CommandExecutionRequestApprovalResponse)
	case *types.ToolRequestUserInputParams:
		result = new(types.ToolRequestUserInputResponse)
	default:
		return request.Handle().Reject(ctx, &codex.RPCError{Code: -32601, Message: "unsupported request"})
	}
	fmt.Fprintf(os.Stderr, "\n%s %s %s\nEnter a native JSON response: ", request.ID(), request.Method(), request.Params())
	read := make(chan error, 1)
	go func() { read <- input.Decode(result) }()
	// End the command if the prompt expires so late input cannot answer a later request.
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-request.Context().Done():
		return request.Context().Err()
	case err := <-read:
		if err != nil {
			return err
		}
		return request.Handle().Answer(ctx, result)
	}
}
