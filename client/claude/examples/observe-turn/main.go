// Print assistant text from a live Claude turn with built-in tools disabled.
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
		return errors.New("usage: observe-turn /path/to/claude 'prompt'")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	session, err := claude.Open(ctx, claude.SessionOptions{CLIPath: os.Args[1], Tools: []string{""}})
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

		if record.Request != nil {
			return fmt.Errorf("unexpected request %s", record.Request.Method())
		}
		event := record.Event
		if event == nil {
			continue
		}
		if event.Assistant != nil {
			for _, block := range event.Assistant.Content.Blocks {
				if block.Text != nil {
					fmt.Println(block.Text.Text)
				}
			}
		}
		if event.ParentToolUseID == nil && event.Result != nil {
			if event.Result.IsError {
				return fmt.Errorf("turn failed: %s", event.Result.Subtype)
			}
			return nil
		}
	}
}
