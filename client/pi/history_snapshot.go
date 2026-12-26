package pi

import (
	"context"
	"slices"
)

// SessionHistorySnapshot stores the validated saved history of one session for
// short-term reuse. Obtain it with OpenSessionHistorySnapshot. It owns no open
// files. Drop references to the snapshot to let the garbage collector reclaim
// its data. Pages returned by Read have independent storage.
type SessionHistorySnapshot struct {
	info            SessionInfo
	entries         []HistoryEntry
	trailingPartial bool
}

// OpenSessionHistorySnapshot finds the exact session and decodes its entire
// saved history before returning. Under the caller's coordination described
// below, a successful snapshot contains one logical version. The selected
// file and its initial length bound the read. Prefix-preserving appends past
// that length are not seen, and a whole-file atomic replacement after opening
// does not change the opened file.
//
// Before calling, ensure that no in-place rewrite is underway. Exclude all
// in-place rewrites (including truncation, overwrite and migration) from
// before session lookup until this call returns. All writers must honor this
// coordination. Prefix-preserving appends and atomic publication of complete
// files may proceed. The SDK neither locks writers nor detects violations of
// this precondition. Reading the fixed prefix twice could detect observed
// changes or short reads, but matching bytes would not establish that the
// writer had finished publishing a complete logical version.
//
// Opening incurs full-history decode cost before the first page and retains
// all entries and their raw JSON in memory. All files are closed before return.
func OpenSessionHistorySnapshot(ctx context.Context, scope HistoryScope, sessionID string) (*SessionHistorySnapshot, error) {
	history, err := ReadSessionHistory(ctx, scope, sessionID, HistoryWindow{})
	if err != nil {
		return nil, err
	}
	return &SessionHistorySnapshot{
		info:            history.Info,
		entries:         history.Entries,
		trailingPartial: history.TrailingPartial,
	}, nil
}

// Read copies the requested page without reading files or decoding JSON.
// It is safe to read the same snapshot concurrently. The context applies only
// to this read. Disk changes and changes to other returned pages do not affect
// the result.
func (s *SessionHistorySnapshot) Read(ctx context.Context, window HistoryWindow) (SessionHistory, error) {
	if err := window.validate(); err != nil {
		return SessionHistory{}, err
	}
	if err := ctx.Err(); err != nil {
		return SessionHistory{}, err
	}

	start := min(window.Offset, len(s.entries))
	count := len(s.entries) - start
	if window.Limit > 0 {
		count = min(count, window.Limit)
	}
	end := start + count
	history := SessionHistory{
		Info:            s.info,
		Entries:         make([]HistoryEntry, count),
		NextOffset:      max(window.Offset, end),
		HasMore:         end < len(s.entries),
		TrailingPartial: s.trailingPartial,
	}
	history.Info.Raw = slices.Clone(s.info.Raw)
	for i, entry := range s.entries[start:end] {
		err := ctx.Err()
		if err != nil {
			return SessionHistory{}, err
		}
		entry.Raw = slices.Clone(entry.Raw)
		if entry.ParentID != nil {
			parent := *entry.ParentID
			entry.ParentID = &parent
		}
		history.Entries[i] = entry
	}
	err := ctx.Err()
	if err != nil {
		return SessionHistory{}, err
	}
	return history, nil
}
