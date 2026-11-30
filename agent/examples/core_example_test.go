package examples_test

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/zoumo/agent-sdk-go/agent"
	agentclaude "github.com/zoumo/agent-sdk-go/agent/claude"
	agentcodex "github.com/zoumo/agent-sdk-go/agent/codex"
)

// Example_core shows one application flow over two synthetic adapters.
// The production adapter constructors are agentcodex.New and agentclaude.New.
// This example keeps both providers offline so it never launches a native CLI.
func Example_core() {
	ctx := context.Background()
	for _, providerName := range []string{"codex", "claude"} {
		provider := newExampleProvider(providerName)
		capabilities, err := provider.Start(ctx)
		mustExample(err)
		fmt.Printf("%s text_input=%t\n", providerName, capabilities.Supports(agent.CapabilityTextInput))

		options := agent.OpenOptions{Cwd: "/synthetic"}
		session, err := provider.Open(ctx, options)
		mustExample(err)
		fmt.Printf("%s open=%s\n", providerName, session.ID())

		stream, err := session.Events()
		mustExample(err)
		receipt, err := session.StartOrSteer(ctx, agent.Input{
			Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "Explain the change"}}},
		})
		mustExample(err)
		fmt.Printf("%s start_or_steer=%s\n", providerName, receipt.Submission)

		idle := false
		for !idle {
			event, nextErr := stream.Next(ctx)
			if errors.Is(nextErr, io.EOF) {
				panic("event stream ended before idle")
			}
			mustExample(nextErr)
			switch payload := event.Payload.(type) {
			case agent.UserMessage:
				fmt.Printf("%s event=%s text=%q\n",
					providerName, event.Type(), exampleMessageText(payload.Content))
			case agent.InteractionRequestedPayload:
				fmt.Printf("%s interaction=%s tool=%s\n",
					providerName, payload.Interaction, payload.Request.ToolCallID)
				answerReceipt, answerErr := session.Answer(
					ctx,
					payload.Interaction,
					agent.PermissionAnswer{
						Outcome:  agent.PermissionSelected,
						OptionID: "allow-once",
					},
				)
				mustExample(answerErr)
				fmt.Printf("%s answer=%s\n", providerName, answerReceipt.Interaction)
			case agent.InteractionClosedPayload:
				fmt.Printf("%s event=%s outcome=%s\n",
					providerName, event.Type(), payload.Outcome)
			case agent.AgentMessage:
				fmt.Printf("%s event=%s text=%q\n",
					providerName, event.Type(), exampleMessageText(payload.Content))
			case agent.StateUpdatePayload:
				idle = payload.State != nil && *payload.State == agent.StateIdle
			}
		}
		mustExample(session.Close(ctx))
		fmt.Printf("%s close=ok\n", providerName)

		resumed, err := provider.Resume(ctx, agent.ResumeOptions{
			SessionID:   session.ID(),
			OpenOptions: options,
		})
		mustExample(err)
		fmt.Printf("%s resume=%s\n", providerName, resumed.ID())
		mustExample(resumed.Close(ctx))
		mustExample(provider.Stop(ctx))
		fmt.Printf("%s stop=ok\n", providerName)
	}

	var _ agent.Core = agentcodex.New(agentcodex.Config{})
	var _ agent.Core = agentclaude.New(agentclaude.Config{})
	fmt.Println("codex and claude adapters implement agent.Core")

	// Output:
	// codex text_input=true
	// codex open=codex-session
	// codex start_or_steer=codex-submission
	// codex event=user.message text="Explain the change"
	// codex interaction=codex/interaction-1 tool=codex-tool
	// codex answer=codex/interaction-1
	// codex event=session.interaction_closed outcome=answered
	// codex event=agent.message text="Offline reply for codex"
	// codex close=ok
	// codex resume=codex-session
	// codex stop=ok
	// claude text_input=true
	// claude open=claude-session
	// claude start_or_steer=claude-submission
	// claude event=user.message text="Explain the change"
	// claude interaction=claude/interaction-1 tool=claude-tool
	// claude answer=claude/interaction-1
	// claude event=session.interaction_closed outcome=answered
	// claude event=agent.message text="Offline reply for claude"
	// claude close=ok
	// claude resume=claude-session
	// claude stop=ok
	// codex and claude adapters implement agent.Core
}
