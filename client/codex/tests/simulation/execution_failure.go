package codexsim

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/zoumo/agent-sdk-go/agent"
)

func runFailureTurn(ctx context.Context, session agent.Session, stream agent.EventStream, prompt string, out *json.Encoder) error {
	receipt, err := session.StartOrSteer(ctx, admissionInput(prompt))
	if err != nil {
		return err
	}
	if receipt.Result != agent.InputApplied || receipt.Submission == "" ||
		receipt.Acceptance.Sent == nil || !*receipt.Acceptance.Sent ||
		receipt.Acceptance.NativeAccepted == nil || !*receipt.Acceptance.NativeAccepted {
		return errors.New("codex: did not accept the failure stimulus")
	}
	if err := out.Encode(struct {
		SessionID string
		agent.InputReceipt
	}{session.ID(), receipt}); err != nil {
		return err
	}
	for {
		event, err := stream.Next(ctx)
		if err != nil {
			return err
		}
		if err := out.Encode(event); err != nil {
			return err
		}
		state, ok := event.Payload.(agent.StateUpdatePayload)
		meta, _ := event.Meta["codex"].(map[string]any)
		if ok && event.SessionID == session.ID() && meta["method"] == "turn/completed" && meta["turnId"] == receipt.Submission {
			if state.StopReason != "failed" || state.Error == nil {
				return errors.New("codex: execution did not end in a model failure")
			}
			return nil
		}
	}
}
