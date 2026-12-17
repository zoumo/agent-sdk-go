package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/zoumo/agent-sdk-go/client/codex/types"
)

// Archive requests native archival of the Session's fixed main thread.
// Success is native RPC acceptance, not proof that the thread is already
// archived; observe thread/archived through Receive for that separate fact.
// Archiving does not delete the transcript, close this Session or another
// Session, or select an arbitrary thread. The native server may shut down
// loaded execution and archive spawned descendant threads.
func (s *Session) Archive(ctx context.Context) (types.ThreadArchiveResponse, error) {
	return s.client.archive(ctx, s.root, s)
}

func (c *Client) archive(ctx context.Context, id string, owner *Session) (types.ThreadArchiveResponse, error) {
	var response types.ThreadArchiveResponse
	err := c.archiveCall(ctx, id, owner, "thread/archive", types.ThreadArchiveParams{ThreadID: id}, &response)
	return response, err
}

// Unarchive requests native restoration of the Session's fixed main thread.
// The returned response preserves the native restored Thread and unknown
// fields. Success is RPC acceptance; observe thread/unarchived through Receive
// for the separate native notification. A native response for another thread
// is a protocol failure rather than a replacement main identity.
func (s *Session) Unarchive(ctx context.Context) (types.ThreadUnarchiveResponse, error) {
	return s.client.unarchive(ctx, s.root, s)
}

func (c *Client) unarchive(ctx context.Context, id string, owner *Session) (types.ThreadUnarchiveResponse, error) {
	result := threadUnarchiveResult{expectedID: id}
	err := c.archiveCall(ctx, id, owner, "thread/unarchive", types.ThreadUnarchiveParams{ThreadID: id}, &result)
	return result.response, err
}

type threadUnarchiveResult struct {
	expectedID string
	response   types.ThreadUnarchiveResponse
}

func (r *threadUnarchiveResult) UnmarshalJSON(data []byte) error {
	var response types.ThreadUnarchiveResponse
	if err := json.Unmarshal(data, &response); err != nil {
		return err
	}
	if response.Thread.ID != r.expectedID {
		return errors.New("unarchived thread ID does not match the requested thread ID")
	}
	r.response = response
	return nil
}

func (c *Client) archiveCall(ctx context.Context, id string, owner *Session, method string, params, result any) error {
	if owner != nil {
		return c.callOwned(ctx, method, params, result, false, nil, owner)
	}
	return c.ownership.call(ctx, id, method, params, result)
}

// IsThreadArchived reads the stored main thread without attaching to it.
func (c *Client) IsThreadArchived(ctx context.Context, id string) (bool, error) {
	if strings.TrimSpace(id) == "" || !utf8.ValidString(id) || strings.ContainsRune(id, 0) {
		return false, fmt.Errorf("%w: invalid thread ID", ErrInvalidInput)
	}
	response, err := c.ReadThread(ctx, types.ThreadReadParams{ThreadID: id, IncludeTurns: types.Some(false)})
	if err != nil {
		return false, err
	}
	thread := response.Thread
	if thread.ID != id || thread.SessionID == "" || thread.ParentThreadID.ValueOr("") != "" ||
		thread.AttachedToThreadID.ValueOr("") != "" || thread.Source.Value == nil || *thread.Source.Value == types.SessionSourceValueUnknown {
		return false, fmt.Errorf("%w: expected stored main thread", ErrProtocol)
	}
	// Paths describe the server's storage, which may be on a different host.
	server := c.ServerInfo()
	home, file := server.CodexHome, thread.Path.ValueOr("")
	absolute := path.IsAbs(home)
	if server.PlatformFamily == "windows" {
		home = strings.ReplaceAll(home, `\`, "/")
		file = strings.ReplaceAll(file, `\`, "/")
		absolute = len(home) >= 3 && home[1:3] == ":/"
	}
	if !thread.Ephemeral && absolute && path.Clean(file) == file {
		switch {
		case strings.HasPrefix(file, path.Join(home, "sessions")+"/"):
			return false, nil
		case strings.HasPrefix(file, path.Join(home, "archived_sessions")+"/"):
			return true, nil
		}
	}
	return false, fmt.Errorf("%w: unknown Codex archive location", ErrProtocol)
}

// SetThreadArchived checks the current state before changing an unattached
// main thread. The bool reports whether a mutation was acknowledged.
func (c *Client) SetThreadArchived(ctx context.Context, id string, archived bool) (bool, error) {
	current, err := c.IsThreadArchived(ctx, id)
	if err != nil || current == archived {
		return false, err
	}
	if archived {
		_, err = c.archive(ctx, id, nil)
	} else {
		_, err = c.unarchive(ctx, id, nil)
	}
	return err == nil, err
}
