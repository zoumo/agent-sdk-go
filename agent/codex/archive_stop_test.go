package agentcodex_test

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	codextypes "github.com/zoumo/agent-sdk-go/client/codex/types"
)

func TestCoreIsSessionArchivedStop(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	p := historyPeer{frames: append([]string(nil), mockCodexInit...), thread: storedThread("archived_sessions")}
	p.metadata()
	var read *gatedFrameReader
	core := newTestProviderWithWrappers(t, prepareCodexPeer(t, p.frames...), codextypes.InitializeParams{
		ClientInfo:   codextypes.ClientInfo{Name: "agent-codex-test", Version: "1"},
		Capabilities: codextypes.Some(codextypes.InitializeCapabilities{ExperimentalAPI: codextypes.Some(true)}),
	}, testStreamWrappers{
		reader: func(reader io.ReadCloser) io.ReadCloser {
			read = newGatedFrameReader(reader, []byte("/synthetic/archived_sessions/"))
			return read
		},
	})
	t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })
	_, err := core.Start(ctx)
	require.NoError(t, err)
	defer read.releaseOnce()

	done := make(chan struct{})
	var archived bool
	go func() {
		defer close(done)
		archived, err = core.IsSessionArchived(ctx, "saved")
	}()
	awaitSignal(t, read.entered, "thread/read")
	stopErr := core.Stop(ctx)
	read.releaseOnce()
	awaitSignal(t, done, "archive query completion")
	assert.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(stopErr))
	assert.NoError(t, err)
	assert.True(t, archived)
	require.NoError(t, core.Stop(ctx))
}

func TestCoreArchiveStop(t *testing.T) {
	for _, tc := range []struct {
		method, dir, result, marker string
	}{
		{"thread/archive", "sessions", `{}`, `"result":{}`},
		{"thread/unarchive", "archived_sessions", `{"thread":` + storedThread("sessions") + `}`, "/synthetic/sessions/"},
	} {
		t.Run(tc.method, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			p := historyPeer{frames: append([]string(nil), mockCodexInit...), thread: storedThread(tc.dir)}
			p.metadata()
			p.rpc(tc.method, `{"threadId":"saved"}`, tc.result)
			var read, write *gatedFrameReader
			core := newTestProviderWithWrappers(t, prepareCodexPeer(t, p.frames...), codextypes.InitializeParams{
				ClientInfo:   codextypes.ClientInfo{Name: "agent-codex-test", Version: "1"},
				Capabilities: codextypes.Some(codextypes.InitializeCapabilities{ExperimentalAPI: codextypes.Some(true)}),
			}, testStreamWrappers{
				reader: func(reader io.ReadCloser) io.ReadCloser {
					read = newGatedFrameReader(reader, []byte("/synthetic/"+tc.dir+"/"))
					write = newGatedFrameReader(read, []byte(tc.marker))
					return write
				},
			})
			t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })
			_, err := core.Start(ctx)
			require.NoError(t, err)
			defer read.releaseOnce()
			defer write.releaseOnce()

			apply := core.ArchiveSession
			if tc.method == "thread/unarchive" {
				apply = core.UnarchiveSession
			}
			done := make(chan struct{})
			var receipt agent.ActionReceipt
			go func() {
				defer close(done)
				receipt, err = apply(ctx, "saved")
			}()
			awaitSignal(t, read.entered, "thread/read")
			require.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(core.Stop(ctx)))
			read.releaseOnce()
			awaitSignal(t, write.entered, tc.method)
			require.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(core.Stop(ctx)))
			write.releaseOnce()
			awaitSignal(t, done, tc.method+" completion")
			require.NoError(t, err)
			assertAccepted(t, receipt.Acceptance)
			require.NoError(t, core.Stop(ctx))
		})
	}
}

func TestCoreArchiveStopAfterFailure(t *testing.T) {
	for _, method := range []string{"thread/archive", "thread/unarchive"} {
		t.Run(method, func(t *testing.T) {
			dir := "sessions"
			if method == "thread/unarchive" {
				dir = "archived_sessions"
			}
			p := historyPeer{frames: append([]string(nil), mockCodexInit...), thread: storedThread(dir)}
			p.metadata()
			p.frames = append(p.frames,
				`>{"id":13,"method":"`+method+`","params":{"threadId":"saved"}}`,
				`<{"id":13,"error":{"code":-32010,"message":"refused"}}`,
			)
			core := newTestProvider(t, prepareCodexPeer(t, p.frames...))
			ctx := t.Context()
			_, err := core.Start(ctx)
			require.NoError(t, err)
			apply := core.ArchiveSession
			if method == "thread/unarchive" {
				apply = core.UnarchiveSession
			}
			_, err = apply(ctx, "saved")
			assert.Equal(t, agent.ErrorNativeRejected, agent.CodeOf(err))
			require.NoError(t, core.Stop(ctx))
		})
	}
}
