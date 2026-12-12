package agentcodex

import (
	"context"
	"errors"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/codex"
)

var _ agent.TitleSetter = (*session)(nil)

func (s *session) SetTitle(ctx context.Context, title string) error {
	native, err := s.currentNative()
	if err != nil {
		return err
	}
	const operation = "set_title"
	err = native.SetName(ctx, title)
	var callErr *codex.CallError
	if errors.As(err, &callErr) && callErr.Dispatch == codex.Responded {
		var rpcErr *codex.RPCError
		switch {
		case errors.As(callErr.Cause, &rpcErr) && titleMethodNotFound(rpcErr):
			return adapterError(
				agent.ErrorUnsupported, agent.ErrorReasonForCode(operation, agent.ErrorUnsupported),
				"Codex does not support thread/name/set", err,
			)
		case errors.Is(callErr.Cause, codex.ErrProtocol):
			return adapterError(
				agent.ErrorOutcomeUnknown, agent.ErrorReasonForCode(operation, agent.ErrorOutcomeUnknown),
				"set_title result is unknown; do not retry", err,
			)
		}
	}
	return nativeOperationError(operation, err)
}

func titleMethodNotFound(err *codex.RPCError) bool {
	return err.Code == -32601 || (err.Code == -32600 &&
		strings.HasPrefix(err.Message, "Invalid request: unknown variant `thread/name/set`, expected "))
}
