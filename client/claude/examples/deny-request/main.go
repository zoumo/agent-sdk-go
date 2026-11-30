// Deny each tool permission request delivered by a live Claude session.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/zoumo/agent-sdk-go/client/claude"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) != 3 {
		return errors.New("usage: deny-request /path/to/claude 'prompt'")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	session, err := claude.Open(ctx, claude.SessionOptions{CLIPath: os.Args[1], PermissionMode: claude.PermissionModeDefault})
	if err != nil {
		return err
	}
	defer func() { _ = session.Abort() }()
	if _, err := session.Submit(ctx, claude.Input{Text: os.Args[2]}); err != nil {
		return err
	}
	for {
		record, err := session.Receive(ctx)
		if err != nil {
			return err
		}

		if request := record.Request; request != nil {
			if err := request.Deny(ctx, claude.DenialOptions{Message: "The example declines tool requests."}); err != nil {
				return err
			}
			fmt.Println("denied", request.ID(), request.Handle().ToolName())
		}
		if e := record.Event; e != nil && e.ParentToolUseID == nil && e.Result != nil {
			if e.Result.IsError {
				return fmt.Errorf("turn failed: %s", e.Result.Subtype)
			}
			fmt.Println("turn completed")
			return nil
		}
	}
}
