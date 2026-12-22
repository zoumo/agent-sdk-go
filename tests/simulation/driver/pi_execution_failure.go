package main

import (
	"errors"
	"io"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
)

func (f piAdmissionFlow) runFailureTurn(session agent.Session, stream agent.EventStream) error {
	receipt, err := session.StartOrSteer(f.ctx, piInput(f.plan.Prompts[0]))
	if err != nil {
		return err
	}
	if receipt.Result != agent.InputApplied || receipt.Submission == "" ||
		receipt.Acceptance.Sent == nil || !*receipt.Acceptance.Sent ||
		receipt.Acceptance.NativeAccepted == nil || !*receipt.Acceptance.NativeAccepted {
		return errors.New("pi: did not accept the failure stimulus")
	}
	if err := f.output.Encode(struct {
		SessionID string
		agent.InputReceipt
	}{session.ID(), receipt}); err != nil {
		return err
	}
	for {
		event, err := stream.Next(f.ctx)
		if err != nil {
			return err
		}
		if err := f.output.Encode(event); err != nil {
			return err
		}
		state, ok := event.Payload.(agent.StateUpdatePayload)
		meta, _ := event.Meta["pi"].(map[string]any)
		if ok && event.SessionID == session.ID() && meta["nativeType"] == "agent_settled" {
			if state.State != agent.StateIdle || state.StopReason != "error" || state.Error == nil {
				return errors.New("pi: execution did not settle in a model failure")
			}
			return nil
		}
	}
}

func (f piAdmissionFlow) closeFailure(session agent.Session, stream agent.EventStream) error {
	if err := session.Close(f.ctx); err != nil {
		return err
	}
	if err := session.Wait(f.ctx); err != nil {
		return err
	}
	if err := f.core.Stop(f.ctx); err != nil {
		return err
	}
	if err := f.core.Wait(f.ctx); err != nil {
		return err
	}
	for {
		event, err := stream.Next(f.ctx)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := f.output.Encode(event); err != nil {
			return err
		}
	}
}

// Pi's recorded launch can spell the provider as a separate flag or as the
// leading component of a fully qualified --model.
func piFailureModel(plan piAdmissionPlan) (string, string, error) {
	provider := piLaunchOption(plan.Args, "--provider")
	model := piLaunchOption(plan.Args, "--model")
	if provider == "" {
		provider, model, _ = strings.Cut(model, "/")
	}
	if provider != "fixture065" || model != "group/free-worker" || (plan.Model != model && plan.Model != provider+"/"+model) {
		return "", "", errors.New("pi: execution failure launch does not select the frozen model")
	}
	return provider, model, nil
}
