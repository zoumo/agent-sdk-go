package pi_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/client/pi"
)

func TestHistorySnapshotWindows(t *testing.T) {
	scope, path, header := snapshotFixture(t)
	root := `{"type":"message","id":"root","parentId":null}`
	left := `{"type":"label","id":"left","parentId":"root","label":"branch"}`
	right := `{"type":"new_extension","id":"right","parentId":"root","extra":true}`
	writeSavedFile(t, path, header+"\r\n"+root+"\r\n \t\n"+left+"\n"+right)
	snapshot := openSnapshot(t, scope)

	for _, tc := range []struct {
		name   string
		window pi.HistoryWindow
		ids    []string
		next   int
		more   bool
	}{
		{"last first", pi.HistoryWindow{Offset: 2, Limit: 1}, []string{"right"}, 3, false},
		{"first", pi.HistoryWindow{Limit: 1}, []string{"root"}, 1, true},
		{"middle", pi.HistoryWindow{Offset: 1, Limit: 1}, []string{"left"}, 2, true},
		{"to end", pi.HistoryWindow{Offset: 1}, []string{"left", "right"}, 3, false},
		{"huge limit", pi.HistoryWindow{Offset: 1, Limit: math.MaxInt}, []string{"left", "right"}, 3, false},
		{"at end", pi.HistoryWindow{Offset: 3, Limit: 1}, []string{}, 3, false},
		{"past end", pi.HistoryWindow{Offset: math.MaxInt, Limit: math.MaxInt}, []string{}, math.MaxInt, false},
		{"all", pi.HistoryWindow{}, []string{"root", "left", "right"}, 3, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := snapshotPage(t, snapshot, tc.window)
			want, err := pi.ReadSessionHistory(t.Context(), scope, snapshotID, tc.window)
			require.NoError(t, err)
			assert.Equal(t, want, page)
			ids := make([]string, 0, len(page.Entries))
			for _, entry := range page.Entries {
				ids = append(ids, entry.ID)
			}
			assert.Equal(t, tc.ids, ids)
			assert.Equal(t, tc.next, page.NextOffset)
			assert.Equal(t, tc.more, page.HasMore)
			assert.False(t, page.TrailingPartial)
		})
	}

	for _, window := range []pi.HistoryWindow{{Offset: -1}, {Limit: -1}} {
		_, oldErr := pi.ReadSessionHistory(t.Context(), scope, snapshotID, window)
		require.Error(t, oldErr)
		page, err := snapshot.Read(t.Context(), window)
		require.EqualError(t, err, oldErr.Error())
		assert.Equal(t, pi.SessionHistory{}, page)
	}

	// Mutate one page while another page for the same range remains in use.
	window := pi.HistoryWindow{Offset: 1, Limit: 1}
	original := snapshotPage(t, snapshot, window)
	page := snapshotPage(t, snapshot, window)
	require.NotNil(t, original.Entries[0].ParentID)
	require.NotNil(t, page.Entries[0].ParentID)
	page.Info.Raw[0] = '!'
	page.Entries[0].Raw[0] = '!'
	*page.Entries[0].ParentID = "changed"
	page.Entries[0] = pi.HistoryEntry{}
	assert.Equal(t, header, string(original.Info.Raw))
	assert.Equal(t, left, string(original.Entries[0].Raw))
	assert.Equal(t, "left", original.Entries[0].ID)
	assert.Equal(t, "root", *original.Entries[0].ParentID)
	assert.Equal(t, original, snapshotPage(t, snapshot, window))
}

func TestHistorySnapshotValidation(t *testing.T) {
	scope, path, header := snapshotFixture(t)
	entry := `{"type":"message","id":"first"}`
	for _, tc := range []struct {
		name, body string
		entries    int
		partial    bool
	}{
		{name: "header only"},
		{name: "valid tail without newline", body: entry + "\n  \n" + `{"type":"unknown","extra":1}`, entries: 2},
		{name: "partial tail", body: entry + "\n" + `{"type":`, entries: 1, partial: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeSavedFile(t, path, header+"\n"+tc.body)
			snapshot := openSnapshot(t, scope)
			all := snapshotPage(t, snapshot, pi.HistoryWindow{})
			require.Len(t, all.Entries, tc.entries)
			assert.Equal(t, tc.partial, all.TrailingPartial)
			past := snapshotPage(t, snapshot, pi.HistoryWindow{Offset: 5, Limit: 1})
			assert.Empty(t, past.Entries)
			assert.Equal(t, tc.partial, past.TrailingPartial)
		})
	}
	for _, corrupt := range []string{
		"{\n", `{"type":37}`, `{}`, `{"type":"session"}` + "\n",
	} {
		writeSavedFile(t, path, header+"\n"+entry+"\n \t\n"+corrupt)
		_, oldErr := pi.ReadSessionHistory(t.Context(), scope, snapshotID, pi.HistoryWindow{Limit: 1})
		require.ErrorIs(t, oldErr, pi.ErrInvalidHistory)
		snapshot, err := pi.OpenSessionHistorySnapshot(t.Context(), scope, snapshotID)
		require.ErrorIs(t, err, pi.ErrInvalidHistory)
		assert.EqualError(t, err, oldErr.Error())
		assert.ErrorContains(t, err, "saved.jsonl line 4")
		assert.Nil(t, snapshot)
	}
	writeSavedFile(t, filepath.Join(scope.SessionDir, "duplicate.jsonl"), header+"\n")
	for id, want := range map[string]error{snapshotID: pi.ErrAmbiguousSession, "not-found": os.ErrNotExist} {
		snapshot, err := pi.OpenSessionHistorySnapshot(t.Context(), scope, id)
		require.ErrorIs(t, err, want)
		assert.Nil(t, snapshot)
	}
}

func TestHistorySnapshotCancellation(t *testing.T) {
	scope, path, header := snapshotFixture(t)
	writeSavedFile(t, path, historyVersion(header, "old"))

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	snapshot, err := pi.OpenSessionHistorySnapshot(ctx, scope, snapshotID)
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, snapshot)

	// Check the context after scanning a body record under the fixed bound.
	ctx, cancel = context.WithCancel(t.Context())
	defer cancel()
	build := atHistoryCheck(ctx, firstBodyCheck+1, cancel)
	snapshot, err = pi.OpenSessionHistorySnapshot(build, scope, snapshotID)
	require.ErrorIs(t, err, context.Canceled)
	assert.True(t, build.reached())
	assert.Nil(t, snapshot)

	openCtx, cancelOpen := context.WithCancel(t.Context())
	defer cancelOpen()
	snapshot, err = pi.OpenSessionHistorySnapshot(openCtx, scope, snapshotID)
	require.NoError(t, err)
	cancelOpen()
	want := snapshotPage(t, snapshot, pi.HistoryWindow{})

	ctx, cancelRead := context.WithCancel(t.Context())
	defer cancelRead()
	read := atHistoryCheck(ctx, afterFirstPageCopy, cancelRead)
	page, err := snapshot.Read(read, pi.HistoryWindow{})
	require.ErrorIs(t, err, context.Canceled)
	assert.True(t, read.reached())
	assert.Equal(t, pi.SessionHistory{}, page)

	page, err = snapshot.Read(ctx, pi.HistoryWindow{})
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, pi.SessionHistory{}, page)
	assert.Equal(t, want, snapshotPage(t, snapshot, pi.HistoryWindow{}))
}

func TestHistorySnapshotClosesFiles(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("descriptor probe uses /dev/fd on macOS and Linux")
	}
	scope, path, header := snapshotFixture(t)
	body := historyVersion(header, "old")
	writeSavedFile(t, path, body)
	fdCount := func() int {
		files, err := os.ReadDir("/dev/fd")
		require.NoError(t, err)
		return len(files)
	}
	baseline := fdCount()

	// Retain the snapshot so a leaked handle cannot be hidden by dropping it.
	snapshot := openSnapshot(t, scope)
	assert.Equal(t, baseline, fdCount(), "successful build")

	writeSavedFile(t, path, body+"{\n")
	failed, err := pi.OpenSessionHistorySnapshot(t.Context(), scope, snapshotID)
	require.ErrorIs(t, err, pi.ErrInvalidHistory)
	assert.Nil(t, failed)
	assert.Equal(t, baseline, fdCount(), "rejected build")

	writeSavedFile(t, path, body)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	during := 0
	check := atHistoryCheck(ctx, firstBodyCheck, func() {
		during = fdCount()
		cancel()
	})
	canceled, err := pi.OpenSessionHistorySnapshot(check, scope, snapshotID)
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, canceled)
	assert.Greater(t, during, baseline, "probe observes files open during build")
	assert.Equal(t, baseline, fdCount(), "canceled build")

	require.NoError(t, os.Remove(path))
	assert.Len(t, snapshotPage(t, snapshot, pi.HistoryWindow{}).Entries, 4)
}

const (
	snapshotID         = "snapshot"
	firstBodyCheck     = 3 // Open scope, inspect the only directory entry, then scan the first body line.
	afterFirstPageCopy = 3 // Read preflight, before the first copy, then before the second copy.
)

type historyCheckpoint struct {
	context.Context
	calls, at int
	run       func()
}

func atHistoryCheck(ctx context.Context, at int, run func()) *historyCheckpoint {
	return &historyCheckpoint{Context: ctx, at: at, run: run}
}

// Each tested operation calls Err on one goroutine. Use its cancellation
// checkpoints to schedule file changes without production hooks or sleeps.
func (c *historyCheckpoint) Err() error {
	c.calls++
	if c.calls == c.at {
		c.run()
	}
	return c.Context.Err()
}

func (c *historyCheckpoint) reached() bool { return c.calls >= c.at }

func snapshotFixture(t *testing.T) (pi.HistoryScope, string, string) {
	t.Helper()
	scope := pi.HistoryScope{Cwd: t.TempDir(), SessionDir: t.TempDir()}
	return scope, filepath.Join(scope.SessionDir, "saved.jsonl"), savedHeader(t, snapshotID, scope.Cwd, 3, nil)
}

func openSnapshot(t testing.TB, scope pi.HistoryScope) *pi.SessionHistorySnapshot {
	t.Helper()
	snapshot, err := pi.OpenSessionHistorySnapshot(t.Context(), scope, snapshotID)
	require.NoError(t, err)
	return snapshot
}

func snapshotPage(t testing.TB, snapshot *pi.SessionHistorySnapshot, window pi.HistoryWindow) pi.SessionHistory {
	t.Helper()
	page, err := snapshot.Read(t.Context(), window)
	require.NoError(t, err)
	return page
}

func historyVersion(header, version string) string {
	var text strings.Builder
	text.WriteString(header + "\n")
	for i := range 4 {
		// Span the reader's initial buffer so opening and reading are distinct
		// from reading the complete record set.
		fmt.Fprintf(&text, "{\"type\":\"message\",\"id\":\"%s%d\",\"text\":\"%s\"}\n", version, i, strings.Repeat("x", 1500))
	}
	return text.String()
}

func writeHistoryAt(path, data string, offset int64) error {
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = file.WriteAt([]byte(data), offset)
	return errors.Join(err, file.Close())
}

func TestHistorySnapshotBuildFileChanges(t *testing.T) {
	const (
		partial = `{"type":"message","id":"tail`
		suffix  = "\"}\n"
	)
	for _, tc := range []struct {
		name, tail string
		change     func(t *testing.T, path, header string)
		newCount   int
		newLastID  string
	}{
		{"append", "", func(t *testing.T, path, _ string) {
			appendSavedHistory(t, path, partial+suffix)
		}, 5, "tail"},
		{"complete trailing record", partial, func(t *testing.T, path, _ string) {
			appendSavedHistory(t, path, suffix)
		}, 5, "tail"},
		{"atomic replacement", "", func(t *testing.T, path, header string) {
			replaceSavedHistory(t, path, historyVersion(header, "new"))
		}, 4, "new3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scope, path, header := snapshotFixture(t)
			writeSavedFile(t, path, historyVersion(header, "old")+tc.tail)
			want, err := pi.ReadSessionHistory(t.Context(), scope, snapshotID, pi.HistoryWindow{})
			require.NoError(t, err)
			ctx := atHistoryCheck(t.Context(), firstBodyCheck, func() { tc.change(t, path, header) })
			snapshot, err := pi.OpenSessionHistorySnapshot(ctx, scope, snapshotID)
			require.NoError(t, err)
			require.True(t, ctx.reached())
			assert.Equal(t, want, snapshotPage(t, snapshot, pi.HistoryWindow{}))
			assert.Equal(t, tc.tail != "", snapshotPage(t, snapshot, pi.HistoryWindow{Offset: 3}).TrailingPartial)

			fresh := snapshotPage(t, openSnapshot(t, scope), pi.HistoryWindow{})
			require.Len(t, fresh.Entries, tc.newCount)
			assert.False(t, fresh.TrailingPartial)
			assert.Equal(t, tc.newLastID, fresh.Entries[tc.newCount-1].ID)
			if tc.newCount == 4 {
				assertVersion(t, fresh, "new")
			}
		})
	}
}

func TestHistorySnapshotCallerCoordinatesRewrites(t *testing.T) {
	scope, path, header := snapshotFixture(t)
	old := historyVersion(header, "old")
	next := historyVersion(header, "new")
	later := historyVersion(header, "end")
	writeSavedFile(t, path, old)
	split := strings.Index(next, "{\"type\":\"message\",\"id\":\"new1\"")
	require.Positive(t, split)
	var writers sync.RWMutex

	// A logical rewrite takes the writer lock across *both* writes. The
	// intermediate bytes are valid JSONL but would mix versions.
	writers.Lock()
	finishFirstRewrite := sync.OnceFunc(writers.Unlock)
	defer finishFirstRewrite()
	require.NoError(t, writeHistoryAt(path, next[:split], 0))
	intermediate, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, next[:split]+old[split:], string(intermediate))

	entered := make(chan struct{})
	releaseBuild := make(chan struct{})
	finishBuild := sync.OnceFunc(func() { close(releaseBuild) })
	defer finishBuild()
	readerAcquired := make(chan bool, 1)
	type buildResult struct {
		snapshot *pi.SessionHistorySnapshot
		err      error
	}
	built := make(chan buildResult, 1)
	hit := atHistoryCheck(t.Context(), firstBodyCheck, func() {
		close(entered)
		<-releaseBuild
	})
	go func() {
		acquired := writers.TryRLock()
		readerAcquired <- acquired
		if !acquired {
			writers.RLock()
		}
		defer writers.RUnlock()
		snapshot, err := pi.OpenSessionHistorySnapshot(hit, scope, snapshotID)
		built <- buildResult{snapshot, err}
	}()
	require.False(t, <-readerAcquired, "lookup cannot start while a rewrite is in flight")
	require.NoError(t, writeHistoryAt(path, next[split:], int64(split)))
	finishFirstRewrite()

	select {
	case <-entered:
	case result := <-built:
		t.Fatalf("builder returned before reaching the scan barrier: %v", result.err)
	}

	writerAcquired := make(chan bool, 1)
	writerDone := make(chan error, 1)
	go func() {
		acquired := writers.TryLock()
		writerAcquired <- acquired
		if !acquired {
			writers.Lock()
		}
		defer writers.Unlock()
		writerDone <- writeHistoryAt(path, later, 0)
	}()
	require.False(t, <-writerAcquired, "a new rewrite cannot start during the scan")
	inBuild, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, next, string(inBuild))
	finishBuild()
	result := <-built
	require.NoError(t, result.err)
	require.NoError(t, <-writerDone)

	assertVersion(t, snapshotPage(t, result.snapshot, pi.HistoryWindow{}), "new")
	writers.RLock()
	fresh, err := pi.OpenSessionHistorySnapshot(t.Context(), scope, snapshotID)
	writers.RUnlock()
	require.NoError(t, err)
	assertVersion(t, snapshotPage(t, fresh, pi.HistoryWindow{}), "end")
}

func TestHistorySnapshotPageFileChanges(t *testing.T) {
	for _, mutation := range []struct {
		name   string
		change func(t *testing.T, path, header string)
		verify func(t *testing.T, page pi.SessionHistory)
	}{
		{"append", func(t *testing.T, path, _ string) {
			appendSavedHistory(t, path, `{"type":"message","id":"appended"}`+"\n")
		}, func(t *testing.T, page pi.SessionHistory) {
			require.Len(t, page.Entries, 5)
			assert.Equal(t, "appended", page.Entries[4].ID)
		}},
		{"atomic replacement", func(t *testing.T, path, header string) {
			replaceSavedHistory(t, path, historyVersion(header, "new"))
		}, func(t *testing.T, page pi.SessionHistory) {
			assertVersion(t, page, "new")
		}},
		{"in-place rewrite", func(t *testing.T, path, header string) {
			before, err := os.Stat(path)
			require.NoError(t, err)
			require.NoError(t, writeHistoryAt(path, historyVersion(header, "new"), 0))
			after, err := os.Stat(path)
			require.NoError(t, err)
			require.True(t, os.SameFile(before, after))
		}, func(t *testing.T, page pi.SessionHistory) {
			assertVersion(t, page, "new")
		}},
	} {
		for _, phase := range []string{"between pages", "during a page"} {
			t.Run(mutation.name+"/"+phase, func(t *testing.T) {
				scope, path, header := snapshotFixture(t)
				writeSavedFile(t, path, historyVersion(header, "old"))
				snapshot := openSnapshot(t, scope)
				whole := snapshotPage(t, snapshot, pi.HistoryWindow{})
				assertVersion(t, whole, "old")
				first := snapshotPage(t, snapshot, pi.HistoryWindow{Limit: 1})
				require.True(t, first.HasMore)

				ctx := t.Context()
				change := func() { mutation.change(t, path, header) }
				if phase == "between pages" {
					change()
				} else {
					check := atHistoryCheck(ctx, afterFirstPageCopy, change)
					ctx = check
					t.Cleanup(func() { assert.True(t, check.reached()) })
				}
				window := pi.HistoryWindow{Offset: first.NextOffset}
				rest, err := snapshot.Read(ctx, window)
				require.NoError(t, err)
				assert.Equal(t, whole.Entries[1:], rest.Entries)
				assert.Equal(t, whole.Info, rest.Info)
				assert.Equal(t, whole.NextOffset, rest.NextOffset)
				assert.False(t, rest.HasMore)
				mutation.verify(t, snapshotPage(t, openSnapshot(t, scope), pi.HistoryWindow{}))

				require.NoError(t, os.Truncate(path, 0))
				missing, err := pi.OpenSessionHistorySnapshot(t.Context(), scope, snapshotID)
				require.ErrorIs(t, err, os.ErrNotExist)
				assert.Nil(t, missing)
				assert.Equal(t, whole, snapshotPage(t, snapshot, pi.HistoryWindow{}))
			})
		}
	}
}

func assertVersion(t *testing.T, page pi.SessionHistory, version string) {
	t.Helper()
	expected := strings.Split(strings.TrimSuffix(historyVersion(string(page.Info.Raw), version), "\n"), "\n")[1:]
	require.Len(t, page.Entries, len(expected))
	for i, entry := range page.Entries {
		assert.Equal(t, fmt.Sprintf("%s%d", version, i), entry.ID)
		assert.Equal(t, expected[i], string(entry.Raw))
	}
}

func appendSavedHistory(t *testing.T, path, suffix string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	require.NoError(t, err)
	_, err = file.WriteString(suffix)
	require.NoError(t, errors.Join(err, file.Close()))
}

func replaceSavedHistory(t *testing.T, path, replacement string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("requires atomic same-directory replacement")
	}
	temp := path + ".tmp"
	writeSavedFile(t, temp, replacement)
	require.NoError(t, os.Rename(temp, path))
}
