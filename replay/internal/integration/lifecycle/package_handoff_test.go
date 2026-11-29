package lifecycle_test

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/history"
	. "github.com/zoumo/agent-sdk-go/replay/internal/lifecycle"
)

func TestPackageRecordConnectionsCanCaptureConcurrently(t *testing.T) {
	fixtureDir := prepareMultiRecordTransactionFixture(t)
	var packages int
	policy := successfulRecordPolicy(t, &packages)
	capture := policy.capture
	started := make(chan string, 2)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseWorkers := func() { releaseOnce.Do(func() { close(release) }) }
	policy.capture = func(ctx context.Context, run RecordContext) error {
		started <- run.Connection()
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
		return capture(ctx, run)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	var workers sync.WaitGroup
	t.Cleanup(func() {
		cancel()
		releaseWorkers()
		done := make(chan struct{})
		go func() { workers.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("record workers did not stop")
		}
	})
	results := make(chan *RecordResult, 2)
	failures := make(chan error, 2)
	for _, connection := range []string{"main", "probe"} {
		workers.Go(func() {
			request := recordTransactionRequest(fixtureDir, 0)
			request.Connection = connection
			result, err := RunRecord(ctx, request, policy)
			results <- result
			failures <- err
		})
	}
	seen := map[string]bool{}
	for range 2 {
		select {
		case connection := <-started:
			seen[connection] = true
		case <-ctx.Done():
			t.Fatal("connections did not reach capture concurrently")
		}
	}
	require.Len(t, seen, 2)
	releaseWorkers()
	completed := make([]*RecordResult, 0, 2)
	for range 2 {
		select {
		case result := <-results:
			completed = append(completed, result)
		case <-ctx.Done():
			t.Fatal("record workers did not return: ", ctx.Err())
		}
		select {
		case err := <-failures:
			require.NoError(t, err)
		case <-ctx.Done():
			t.Fatal("record workers did not report: ", ctx.Err())
		}
	}
	first, second := completed[0], completed[1]
	require.Equal(t, first.ExecutionID, second.ExecutionID)
	require.Equal(t, first.MaterialID, second.MaterialID)
	require.Equal(t, 1, packages)
	require.FileExists(t, filepath.Join(filepath.Dir(first.ExecutionPath), "result.json"))
	for _, result := range []*RecordResult{first, second} {
		require.FileExists(t, result.ReceiptPath)
		var durable tool.Object
		require.NoError(t, tool.ReadJSON(result.ResultPath, &durable))
		receipt, err := ResolvePackageReference(fixtureDir, result.MaterialID, tool.Str(durable["receipt"]))
		require.NoError(t, err)
		canonical, err := filepath.EvalSymlinks(receipt)
		require.NoError(t, err)
		require.Equal(t, result.ReceiptPath, canonical)
		require.FileExists(t, receipt)
	}
}

func TestPackageCallerCoordinationCoversHostAfterAgentReturn(t *testing.T) {
	fixtureDir := prepareRecordTransactionFixture(t)
	var usage sync.Mutex
	// B obtained an earlier route under caller coordination, before A claimed.
	usage.Lock()
	var stale tool.Object
	require.NoError(t, tool.ReadJSON(filepath.Join(ResourceRoot(fixtureDir), "routes", "record.json"), &stale))
	usage.Unlock()
	var releaseHostOnce sync.Once
	releaseHost := func() { releaseHostOnce.Do(usage.Unlock) }
	usage.Lock() // A owns the complete host lifetime, starting before route reads.
	fixture, err := OpenFixture(fixtureDir)
	require.NoError(t, err)
	_, err = ResolveRoute(fixture, "record")
	require.NoError(t, err)
	var packages int
	policy := successfulRecordPolicy(t, &packages)
	capture := policy.capture
	claimed := make(chan string, 1)
	releaseCapture := make(chan struct{})
	var releaseOnce sync.Once
	releaseCaptureWorker := func() { releaseOnce.Do(func() { close(releaseCapture) }) }
	ctx, cancel := context.WithCancel(t.Context())
	var workers sync.WaitGroup
	t.Cleanup(func() {
		cancel()
		releaseCaptureWorker()
		releaseHost()
		done := make(chan struct{})
		go func() { workers.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("host workers did not stop")
		}
	})
	policy.capture = func(ctx context.Context, run RecordContext) error {
		claimed <- run.OverlayRoot()
		select {
		case <-releaseCapture:
		case <-ctx.Done():
			return ctx.Err()
		}
		return capture(ctx, run)
	}
	type outcome struct {
		result *RecordResult
		err    error
	}
	returned := make(chan outcome, 1)
	workers.Go(func() {
		result, err := RunRecord(ctx, recordTransactionRequest(fixtureDir, 0), policy)
		returned <- outcome{result, err}
	})
	var overlay string
	select {
	case overlay = <-claimed:
	case <-time.After(5 * time.Second):
		t.Fatal("A did not claim")
	}
	before, err := history.HashTree(filepath.Join(overlay, "workspace"))
	require.NoError(t, err)
	nextHostStarted := make(chan string, 1)
	waiting := make(chan struct{})
	workers.Go(func() {
		close(waiting)
		usage.Lock()
		defer usage.Unlock()
		// The previously obtained route can be read, but is never used to launch B.
		// Once admitted, B must obtain the current route again.
		_ = stale["workspace"]
		var snapshot tool.Object
		if err := tool.ReadJSON(filepath.Join(ResourceRoot(fixtureDir), "routes", "mock.json"), &snapshot); err != nil {
			nextHostStarted <- err.Error()
			return
		}
		nextHostStarted <- tool.Str(snapshot["materialId"])
	})
	select {
	case <-waiting:
	case <-time.After(5 * time.Second):
		t.Fatal("B did not start")
	}
	select {
	case <-nextHostStarted:
		t.Fatal("B used its stale route while A was active")
	default:
	}
	after, err := history.HashTree(filepath.Join(overlay, "workspace"))
	require.NoError(t, err)
	require.Equal(t, before, after, "B must not touch the active overlay before its own claim")
	releaseCaptureWorker()
	var completed outcome
	select {
	case completed = <-returned:
	case <-time.After(5 * time.Second):
		t.Fatal("A did not return")
	}
	require.NoError(t, completed.err)
	select {
	case <-nextHostStarted:
		t.Fatal("B entered after protocol return but before A host shutdown")
	default:
	}
	// A's host/peer shutdown and settlement finish after the agent call returns.
	releaseHost()
	select {
	case id := <-nextHostStarted:
		require.Equal(t, completed.result.MaterialID, id)
	case <-time.After(5 * time.Second):
		t.Fatal("B did not enter after caller release")
	}
}
