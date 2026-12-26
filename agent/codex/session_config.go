package agentcodex

import (
	"context"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/codex"
	codextypes "github.com/zoumo/agent-sdk-go/client/codex/types"
)

func optionalString(value string) codextypes.Optional[string] {
	if value == "" {
		return codextypes.Optional[string]{}
	}
	return codextypes.Some(value)
}

func (s *session) SetConfig(
	ctx context.Context,
	change agent.ConfigChange,
) (agent.ConfigReceipt, error) {
	receipt := agent.ConfigReceipt{
		Change:     change,
		Acceptance: notSentAcceptance(),
	}
	if err := change.Validate(); err != nil {
		return receipt, err
	}
	native, err := s.currentNative()
	if err != nil {
		return receipt, err
	}

	switch change.ID {
	case agent.ConfigModel:
		_, err = native.SetModel(ctx, change.Value)
	case agent.ConfigEffort:
		_, err = native.SetThinking(ctx, codex.ThinkingChange{
			Effort: codextypes.Some[codextypes.ReasoningEffort](change.Value),
		})
	default:
		panic("agent.ConfigChange.Validate admitted an unknown ID")
	}
	receipt.Acceptance = mapRPCOutcome(err).acceptance
	return receipt, nativeOperationError("set_config", err)
}
