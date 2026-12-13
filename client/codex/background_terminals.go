package codex

import (
	"context"
	"errors"
	"regexp"
	"strconv"

	"github.com/zoumo/agent-sdk-go/client/codex/types"
)

// ErrUnsupportedBackgroundTerminals indicates that the connection did not
// opt into the experimental API or that the server does not implement the RPC.
var ErrUnsupportedBackgroundTerminals = errors.New("codex: background terminal method unavailable")

const (
	backgroundTerminalsList      = "thread/backgroundTerminals/list"
	backgroundTerminalsTerminate = "thread/backgroundTerminals/terminate"
)

var appServerVersion = regexp.MustCompile(`^[^/]+/(\d+)\.(\d+)\.(\d+)(?: |$)`)

// ShouldProbeBackgroundTerminals reports whether automatic discovery is
// eligible on this connection. Explicit native calls can also probe other
// versions. An eligible server can still reject the experimental methods.
func (s *Session) ShouldProbeBackgroundTerminals() bool {
	if !s.client.experimentalAPI {
		return false
	}
	version := appServerVersion.FindStringSubmatch(s.client.ServerInfo().UserAgent)
	if version == nil {
		return false
	}
	major, majorErr := strconv.Atoi(version[1])
	minor, minorErr := strconv.Atoi(version[2])
	patch, patchErr := strconv.Atoi(version[3])
	return majorErr == nil && minorErr == nil && patchErr == nil &&
		(major > 0 || minor > 177 || minor == 177 && patch >= 3)
}

// ListBackgroundTerminals reads all pages for this Session's own thread.
// Incomplete or inconsistent listings return an error without any entries.
func (s *Session) ListBackgroundTerminals(ctx context.Context) ([]types.ThreadBackgroundTerminal, error) {
	params := types.ThreadBackgroundTerminalsListParams{ThreadID: s.root}
	seenCursors := make(map[string]bool)
	seenProcesses := make(map[string]bool)
	terminals := make([]types.ThreadBackgroundTerminal, 0)
	for range 128 {
		var page types.ThreadBackgroundTerminalsListResponse
		if err := s.callBackgroundTerminals(ctx, backgroundTerminalsList, params, &page); err != nil {
			return nil, err
		}
		if page.Data == nil {
			return nil, ErrProtocol
		}
		for _, terminal := range page.Data {
			if terminal.ProcessID == "" || terminal.ItemID == "" || seenProcesses[terminal.ProcessID] {
				return nil, ErrProtocol
			}
			seenProcesses[terminal.ProcessID] = true
			terminals = append(terminals, terminal)
		}
		cursor, more := page.NextCursor.Get()
		if !more {
			return terminals, nil
		}
		if cursor == "" || seenCursors[cursor] {
			return nil, ErrProtocol
		}
		seenCursors[cursor] = true
		params.Cursor = types.Some(cursor)
	}
	return nil, ErrLimit
}

// TerminateBackgroundTerminal submits a stop for one native process ID in
// this Session's own thread. The server can reuse process IDs and does not
// accept an item ID or generation precondition. The response is the native
// acknowledgement.
func (s *Session) TerminateBackgroundTerminal(ctx context.Context, processID string) (bool, error) {
	if processID == "" {
		return false, &CallError{Method: backgroundTerminalsTerminate, Dispatch: NotSent, Cause: ErrInvalidInput}
	}
	params := types.ThreadBackgroundTerminalsTerminateParams{ThreadID: s.root, ProcessID: processID}
	var response types.ThreadBackgroundTerminalsTerminateResponse
	err := s.callBackgroundTerminals(ctx, backgroundTerminalsTerminate, params, &response)
	return response.Terminated, err
}

func (s *Session) callBackgroundTerminals(ctx context.Context, method string, params, result any) error {
	if !s.client.experimentalAPI {
		return &CallError{Method: method, Dispatch: NotSent, Cause: ErrUnsupportedBackgroundTerminals}
	}
	err := s.client.callOwned(ctx, method, params, result, false, nil, s)
	if rejection, ok := errors.AsType[*RPCError](err); ok && (rejection.Code == -32601 || rejection.Code == -32600 &&
		rejection.Message == method+" requires experimentalApi capability") {
		return errors.Join(err, ErrUnsupportedBackgroundTerminals)
	}
	return err
}
