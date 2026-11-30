// Attach a W3C trace parent to a single prompt in an offline session.
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/examples/internal/offline"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	ctx := context.Background()
	provider := offline.NewCore("codex")
	if _, err := provider.Start(ctx); err != nil {
		return err
	}
	defer func() { _ = provider.Stop(ctx) }()
	session, err := provider.Open(ctx, agent.OpenOptions{Cwd: "/synthetic"})
	if err != nil {
		return err
	}
	defer func() { _ = session.Close(ctx) }()

	parent := agent.TraceContext{
		Traceparent: "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
	}
	promptCtx := agent.WithTraceContext(ctx, parent)
	receipt, err := session.StartOrSteer(promptCtx, agent.Input{
		Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "Summarize the change."}}},
	})
	if err != nil {
		return err
	}
	fmt.Println("submission sent:", *receipt.Acceptance.Sent)

	_, present := agent.TraceContextFromContext(ctx)
	fmt.Println("parent on original context:", present)
	return nil
}
