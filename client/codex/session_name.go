package codex

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/zoumo/agent-sdk-go/client/codex/types"
)

// SetName sends a display name for the Session's fixed main thread. Success
// confirms RPC acceptance, not the thread's observed name.
func (s *Session) SetName(ctx context.Context, name string) error {
	if !utf8.ValidString(name) || strings.ContainsRune(name, 0) || strings.TrimSpace(name) == "" {
		return fmt.Errorf("%w: thread name must be nonblank UTF-8 without NUL", ErrInvalidInput)
	}
	var response types.ThreadSetNameResponse
	return s.client.callOwned(ctx, "thread/name/set", types.ThreadSetNameParams{
		ThreadID: s.root,
		Name:     name,
	}, &response, false, nil, s)
}
