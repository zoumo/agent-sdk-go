package agentclaude

import (
	"context"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/telemetry"
	"github.com/zoumo/agent-sdk-go/client/claude"
	claudetypes "github.com/zoumo/agent-sdk-go/client/claude/types"
)

func (s *session) Inject(ctx context.Context, input agent.Input) (receipt agent.InjectReceipt, err error) {
	ctx, observation := s.provider.telemetry.Begin(ctx, telemetry.Inject)
	defer func() { observation.EndAcceptance(receipt.Acceptance, err) }()
	receipt = agent.InjectReceipt{Acceptance: configNotSent()}
	content, err := promptContent(input)
	if err != nil {
		return receipt, err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return receipt, adapterError(
			agent.ErrorClosed, agent.ErrorReasonSessionClosed, "session is closed", nil,
		)
	}
	if !s.injectSupported {
		s.mu.Unlock()
		return receipt, adapterError(
			agent.ErrorUnsupported, agent.ErrorReasonForCode("inject", agent.ErrorUnsupported),
			"Claude inject requires a confirmed stable CLI version >= "+claude.MinimumSessionDataVersion, nil,
		)
	}
	if s.inputBusyLocked() {
		s.mu.Unlock()
		return receipt, adapterError(
			agent.ErrorFailedPrecondition, agent.ErrorReasonForCode("inject", agent.ErrorFailedPrecondition),
			"another input is in flight", nil,
		)
	}
	s.injecting = true
	s.mu.Unlock()

	shouldQuery := false
	submission, submitErr := s.native.Submit(ctx, claude.Input{User: &claudetypes.UserInput{
		Message: claudetypes.InputMessage{
			Role: "user", Content: content,
		},
		ShouldQuery: &shouldQuery,
	}})
	s.mu.Lock()
	s.injecting = false
	s.mu.Unlock()
	if submitErr != nil {
		receipt.Acceptance = configAcceptance(submitErr)
		return receipt, nativeOperationError("inject", submitErr)
	}
	if !submission.Written {
		receipt.Acceptance = agent.Acceptance{}
		return receipt, adapterError(
			agent.ErrorOutcomeUnknown, agent.ErrorReasonForCode("inject", agent.ErrorOutcomeUnknown),
			"Claude inject returned without write evidence", nil,
		)
	}
	sent := true
	receipt.Acceptance = agent.Acceptance{Sent: &sent}
	return receipt, nil
}

func supportsInject(version string) bool {
	return claude.SupportsSessionDataVersion(version)
}
