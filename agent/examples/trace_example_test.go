package examples_test

import (
	"context"
	"fmt"

	"github.com/zoumo/agent-sdk-go/agent"
)

// Example_withTraceContext attaches a W3C parent to a single prompt.
func Example_withTraceContext() {
	ctx := context.Background()
	session := newExampleSession("codex", "offline-session")
	defer func() { mustExample(session.Close(ctx)) }()

	parent := agent.TraceContext{
		Traceparent: "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
	}
	promptCtx := agent.WithTraceContext(ctx, parent)
	receipt, err := session.StartOrSteer(promptCtx, agent.Input{
		Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "Summarize the change."}}},
	})
	mustExample(err)
	fmt.Println("submission sent:", *receipt.Acceptance.Sent)

	_, present := agent.TraceContextFromContext(ctx)
	fmt.Println("parent on original context:", present)
	// Output:
	// submission sent: true
	// parent on original context: false
}
