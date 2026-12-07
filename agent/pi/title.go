package agentpi

import (
	"context"
	"errors"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/pi"
)

var (
	_ agent.TitleSetter = (*session)(nil)
	_ agent.TitleSetter = (*injectSession)(nil)
	_ agent.TitleSetter = (*replaySession)(nil)
	_ agent.TitleSetter = (*replayInjectSession)(nil)
)

func (s *session) SetTitle(ctx context.Context, title string) error {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return closedError()
	}
	const operation = "set_title"
	if !utf8.ValidString(title) || strings.ContainsRune(title, 0) || strings.TrimSpace(title) == "" {
		return &agent.Error{
			Code: agent.ErrorInvalidArgument, Reason: agent.ErrorReasonForCode(operation, agent.ErrorInvalidArgument),
			Message: "Pi title must be nonblank UTF-8 without NUL",
		}
	}
	err := s.native.SetSessionName(ctx, title)
	var rejected *pi.CommandError
	if errors.As(err, &rejected) && rejected.Message == "Unknown command: set_session_name" {
		return &agent.Error{
			Code: agent.ErrorUnsupported, Reason: agent.ErrorReasonForCode(operation, agent.ErrorUnsupported),
			Message: "Pi does not support set_session_name", Cause: err,
		}
	}
	var dispatched *pi.DispatchError
	if !errors.As(err, &dispatched) && errors.Is(err, io.ErrClosedPipe) {
		s.mu.Lock()
		closed = s.closed
		s.mu.Unlock()
		if closed {
			return closedError()
		}
	}
	return operationError(operation, err)
}
