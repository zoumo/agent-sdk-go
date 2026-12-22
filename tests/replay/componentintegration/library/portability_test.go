package library_test

import (
	"bytes"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	agenttestify "github.com/zoumo/agent-sdk-go/replay"
)

func TestLibraryCallerCoordinatesBeforeClaimThroughHostShutdown(t *testing.T) {
	prepared := prepareStartMockFixture(t, "conversation.follow-up")
	frames := mainClientFrames(t, prepared)
	var usage sync.Mutex
	// An old route remains readable. The caller owns SDK/discovery admission,
	// beginning before route reads and ending after all its host/peer work.
	stale := prepared.Routes["mock"]
	usage.Lock()
	held := true
	stopped := make(chan struct{})
	defer func() {
		if held {
			usage.Unlock()
		}
		select {
		case <-stopped:
		case <-time.After(10 * time.Second):
			t.Error("B remained active during cleanup")
		}
	}()
	requested, entered, finished := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		defer close(stopped)
		close(requested)
		usage.Lock()
		defer usage.Unlock()
		close(entered)
		// Refresh after admission; do not launch from the previously read route.
		fixture, err := agenttestify.Open(prepared.FixtureDir)
		if err != nil {
			finished <- err
			return
		}
		input := newControlledInput(frames)
		run, err := fixture.StartMockAgent(t.Context(), agenttestify.MockAgentOptions{}, agenttestify.StartMockAgentStreams{
			Reader: input, Writer: &testWriteCloser{}, Stderr: &bytes.Buffer{},
		})
		if err != nil {
			finished <- err
			return
		}
		_ = input.CloseEOF()
		_, err = run.Wait(t.Context())
		finished <- err
	}()
	<-requested
	assertWaiting := func() {
		t.Helper()
		select {
		case <-entered:
			t.Fatal("B started discovery/SDK before A host shutdown")
		default:
		}
	}
	assertWaiting() // A has read its route but has not claimed yet.
	workspace, err := filepath.EvalSymlinks(stale.Workspace)
	require.NoError(t, err)
	require.DirExists(t, workspace)
	templateBefore := treeHashes(t, filepath.Join(prepared.FixtureDir, "runtime", "templates"))
	assertWaiting()
	require.Equal(t, templateBefore, treeHashes(t, filepath.Join(prepared.FixtureDir, "runtime", "templates")))
	sourceBefore := treeHashes(t, filepath.Join(prepared.FixtureDir, "source"))
	input := newControlledInput(frames)
	run, err := prepared.StartMockAgent(t.Context(), agenttestify.MockAgentOptions{}, agenttestify.StartMockAgentStreams{
		Reader: input, Writer: &testWriteCloser{}, Stderr: &bytes.Buffer{},
	})
	require.NoError(t, err)
	cleanupMockRun(t, run)
	awaitFullConsumption(t, run)
	overlayBefore := treeHashes(t, filepath.Dir(run.Start.Config))
	assertWaiting() // The old route is still readable after A claims.
	_, err = filepath.EvalSymlinks(stale.Workspace)
	require.NoError(t, err)
	require.Equal(t, overlayBefore, treeHashes(t, filepath.Dir(run.Start.Config)))
	require.Equal(t, sourceBefore, treeHashes(t, filepath.Join(prepared.FixtureDir, "source")))
	require.NoError(t, input.CloseEOF())
	_, err = run.Wait(testContext(t))
	require.NoError(t, err)
	assertWaiting() // Agent return alone does not end A's host lifetime.
	usage.Unlock()  // A has now stopped its host and every peer.
	held = false
	select {
	case err := <-finished:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("B did not finish after caller release")
	}
}
