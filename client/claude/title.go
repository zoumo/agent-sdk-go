package claude

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/zoumo/agent-sdk-go/internal/queue"
)

// SetTitle sends rename_session to the current main session. Success is an
// acknowledgement, not a readback or a persistence guarantee.
func (s *Session) SetTitle(ctx context.Context, title string) error {
	const subtype = "rename_session"
	if ctx == nil {
		return dispatchFailure(subtype, queue.ErrNilContext)
	}
	if !utf8.ValidString(title) || strings.ContainsRune(title, 0) || strings.TrimSpace(title) == "" {
		return dispatchFailure(subtype, fmt.Errorf("%w: invalid session title", ErrInvalidInput))
	}
	sessionID, known := s.SessionID()
	if !known {
		return dispatchFailure(subtype, fmt.Errorf("%w: unconfirmed main session identity", ErrProtocol))
	}
	request := map[string]string{
		"subtype": subtype, "title": title, "session_id": sessionID, "source": "host",
	}
	_, err := s.client.controlWithAdmission(ctx, subtype, request, false, nil, func() error {
		s.client.mu.Lock()
		defer s.client.mu.Unlock()
		if s.client.stopped {
			return ErrClosed
		}
		return nil
	})
	var rejected *ControlError
	if errors.As(err, &rejected) {
		switch rejected.Message {
		case "Unsupported control request subtype", "Unsupported control request subtype: rename_session":
			return fmt.Errorf("%w: %w", ErrUnsupported, rejected)
		}
	}
	return dispatchFailure(subtype, err)
}
