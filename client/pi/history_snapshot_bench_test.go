package pi_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/client/pi"
)

const (
	benchmarkSessionID = "pi191"
	historyRecords     = 10000
	historyPageSize    = 100
)

func largeSavedHistory(t testing.TB) pi.HistoryScope {
	t.Helper()
	// Keep the same data and warm-cache workload as the #191 comparison.
	cwd, err := filepath.Abs("/pi191")
	require.NoError(t, err)
	scope := pi.HistoryScope{Cwd: cwd, SessionDir: t.TempDir()}
	var data bytes.Buffer
	fmt.Fprintf(&data, "{\"type\":\"session\",\"version\":3,\"id\":%q,\"cwd\":%q,\"timestamp\":\"2026-12-26T00:00:00Z\"}\n", benchmarkSessionID, cwd)
	content := strings.Repeat("x", 128)
	for i := range historyRecords {
		parent := "null"
		if i > 0 {
			parent = fmt.Sprintf("\"%06d\"", i-1)
		}
		fmt.Fprintf(&data, "{\"type\":\"message\",\"id\":\"%06d\",\"parentId\":%s,\"message\":{\"role\":\"user\",\"content\":\"%s\"}}\n", i, parent, content)
	}
	path := filepath.Join(scope.SessionDir, "a.jsonl")
	require.NoError(t, os.WriteFile(path, data.Bytes(), 0o600))
	warm, err := os.ReadFile(path)
	require.NoError(t, err)
	require.True(t, bytes.Equal(data.Bytes(), warm))
	return scope
}

func TestHistorySnapshotMatchesTraversal(t *testing.T) {
	scope := largeSavedHistory(t)
	snapshot, err := pi.OpenSessionHistorySnapshot(t.Context(), scope, benchmarkSessionID)
	require.NoError(t, err)
	want, err := pi.ReadSessionHistory(t.Context(), scope, benchmarkSessionID, pi.HistoryWindow{})
	require.NoError(t, err)
	require.Len(t, want.Entries, historyRecords)
	window := pi.HistoryWindow{Limit: historyPageSize}
	for i := 1; i <= historyRecords/historyPageSize; i++ {
		got := snapshotPage(t, snapshot, window)
		end := i * historyPageSize
		assert.Equal(t, want.Entries[(i-1)*historyPageSize:end], got.Entries)
		assert.Equal(t, want.Info, got.Info)
		assert.Equal(t, want.TrailingPartial, got.TrailingPartial)
		assert.Equal(t, i < historyRecords/historyPageSize, got.HasMore)
		require.Equal(t, end, got.NextOffset)
		window.Offset = got.NextOffset
	}
}

// BenchmarkSavedHistoryPaging includes lookup, the full validation scan and the
// first copy for each snapshot. The All case follows offsets through 100 pages.
func BenchmarkSavedHistoryPaging(b *testing.B) {
	scope := largeSavedHistory(b)
	for _, tc := range []struct {
		name  string
		first bool
	}{
		{name: "First", first: true},
		{name: "All"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			for _, snapshot := range []bool{false, true} {
				name := "Disk"
				if snapshot {
					name = "Snapshot"
				}
				b.Run(name, func(b *testing.B) {
					b.ReportAllocs()
					ctx := b.Context()
					for b.Loop() {
						read := func(ctx context.Context, window pi.HistoryWindow) (pi.SessionHistory, error) {
							return pi.ReadSessionHistory(ctx, scope, benchmarkSessionID, window)
						}
						if snapshot {
							s, err := pi.OpenSessionHistorySnapshot(ctx, scope, benchmarkSessionID)
							require.NoError(b, err)
							read = s.Read
						}
						for window := (pi.HistoryWindow{Limit: historyPageSize}); ; {
							page, err := read(ctx, window)
							require.NoError(b, err)
							require.Len(b, page.Entries, historyPageSize)
							if tc.first || !page.HasMore {
								if !tc.first {
									require.Equal(b, historyRecords, page.NextOffset)
								}
								break
							}
							window.Offset = page.NextOffset
						}
					}
				})
			}
		})
	}
}
