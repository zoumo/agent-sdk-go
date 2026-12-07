package agentclaude

import (
	"context"
	"errors"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/claude"
)

var _ agent.TitleSetter = (*session)(nil)

func (s *session) SetTitle(ctx context.Context, title string) error {
	if err := s.requireOpen(); err != nil {
		return err
	}
	const operation = "set_title"
	err := s.native.SetTitle(ctx, title)
	var dispatch *claude.DispatchError
	if errors.As(err, &dispatch) && dispatch.State == claude.OutcomeUnknown {
		return adapterError(
			agent.ErrorOutcomeUnknown, agent.ErrorReasonForCode(operation, agent.ErrorOutcomeUnknown),
			"set_title result is unknown; do not retry", err,
		)
	}
	return nativeOperationError(operation, err)
}
