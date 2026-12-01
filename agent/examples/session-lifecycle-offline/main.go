// Run a session from first input through permission, reply and resume with synthetic providers.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/zoumo/agent-sdk-go/agent"
	agentclaude "github.com/zoumo/agent-sdk-go/agent/claude"
	agentcodex "github.com/zoumo/agent-sdk-go/agent/codex"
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
	for _, providerName := range []string{"codex", "claude"} {
		provider := offline.NewCore(providerName)
		capabilities, err := provider.Start(ctx)
		if err != nil {
			return err
		}
		fmt.Printf("%s image_input=%t approval_request=%t\n",
			providerName,
			capabilities.Supports(agent.CapabilityPromptImage),
			capabilities.Supports(agent.CapabilityPermissionApprovalRequest),
		)

		options := agent.OpenOptions{Cwd: "/synthetic"}
		session, err := provider.Open(ctx, options)
		if err != nil {
			return err
		}
		fmt.Printf("%s open=%s\n", providerName, session.ID())

		stream, err := session.Events()
		if err != nil {
			return err
		}
		receipt, err := session.StartOrSteer(ctx, agent.Input{
			Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "Explain the change"}}},
		})
		if err != nil {
			return err
		}
		fmt.Printf("%s start_or_steer=%s\n", providerName, receipt.Submission)

		idle := false
		for !idle {
			event, nextErr := stream.Next(ctx)
			if errors.Is(nextErr, io.EOF) {
				return errors.New("event stream ended before idle")
			}
			if nextErr != nil {
				return nextErr
			}
			switch payload := event.Payload.(type) {
			case agent.UserMessage:
				fmt.Printf("%s event=%s text=%q\n",
					providerName, event.Type(), messageText(payload.Content))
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
				if answerErr != nil {
					return answerErr
				}
				fmt.Printf("%s answer=%s\n", providerName, answerReceipt.Interaction)
			case agent.InteractionClosedPayload:
				fmt.Printf("%s event=%s outcome=%s\n",
					providerName, event.Type(), payload.Outcome)
			case agent.AgentMessage:
				fmt.Printf("%s event=%s text=%q\n",
					providerName, event.Type(), messageText(payload.Content))
			case agent.StateUpdatePayload:
				idle = payload.State != nil && *payload.State == agent.StateIdle
			}
		}
		if err := session.Close(ctx); err != nil {
			return err
		}
		fmt.Printf("%s close=ok\n", providerName)

		resumed, err := provider.Resume(ctx, agent.ResumeOptions{
			SessionID:   session.ID(),
			OpenOptions: options,
		})
		if err != nil {
			return err
		}
		fmt.Printf("%s resume=%s\n", providerName, resumed.ID())
		if err := resumed.Close(ctx); err != nil {
			return err
		}
		if err := provider.Stop(ctx); err != nil {
			return err
		}
		fmt.Printf("%s stop=ok\n", providerName)
	}

	var _ agent.Core = agentcodex.New(agentcodex.Config{})
	var _ agent.Core = agentclaude.New(agentclaude.Config{})
	fmt.Println("codex and claude adapters implement agent.Core")
	return nil
}

func messageText(content []agent.ContentBlock) string {
	if len(content) != 1 {
		return ""
	}
	if content[0].Text == nil {
		return ""
	}
	return content[0].Text.Text
}
