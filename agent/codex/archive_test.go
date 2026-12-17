package agentcodex_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/codex"
)

func storedThread(dir string) string {
	return strings.Replace(codexThread("saved", ""), `"turns":`, `"path":"/synthetic/`+dir+`/saved.jsonl","turns":`, 1)
}

func TestCoreArchiveAfterCloseAndUnarchiveIdempotently(t *testing.T) {
	const target = `{"threadId":"saved"}`
	p := historyPeer{frames: append([]string(nil), mockCodexInit...), thread: storedThread("sessions")}
	p.rpc("thread/start", `{"cwd":"/synthetic"}`, codexThreadStartResult("saved"))
	p.rpc("thread/unsubscribe", target, `{"status":"unsubscribed"}`)
	p.metadata()
	p.rpc("thread/archive", target, `{}`)
	p.thread = storedThread("archived_sessions")
	p.metadata()
	p.metadata()
	p.metadata()
	p.rpc("thread/unarchive", target, `{"thread":`+storedThread("sessions")+`}`)
	p.thread = storedThread("sessions")
	p.metadata()
	p.metadata()

	ctx := t.Context()
	core := newTestProvider(t, prepareCodexPeer(t, p.frames...))
	t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })
	var archive agent.SessionArchiver = core
	_, err := core.Start(ctx)
	require.NoError(t, err)
	s, err := core.Open(ctx, agent.OpenOptions{Cwd: "/synthetic"})
	require.NoError(t, err)
	require.NoError(t, s.Close(ctx))

	for _, action := range []struct {
		apply    func(context.Context, string) (agent.ActionReceipt, error)
		archived bool
	}{{archive.ArchiveSession, true}, {archive.UnarchiveSession, false}} {
		receipt, err := action.apply(ctx, s.ID())
		require.NoError(t, err)
		assertAccepted(t, receipt.Acceptance)
		archived, err := archive.IsSessionArchived(ctx, s.ID())
		require.NoError(t, err)
		require.Equal(t, action.archived, archived)
		repeat, err := action.apply(ctx, s.ID())
		require.NoError(t, err)
		require.Equal(t, agent.Acceptance{Sent: new(false)}, repeat.Acceptance)
	}
}

func TestCoreArchiveWithoutAttachmentFailures(t *testing.T) {
	p := historyPeer{frames: append([]string(nil), mockCodexInit...)}
	p.frames = append(p.frames,
		`>{"id":12,"method":"thread/read","params":`+readParams+`}`,
		`<{"id":12,"error":{"code":-32600,"message":"missing thread"}}`,
	)
	invalid := []string{
		codexThread("saved", ""),
		storedThread("other/archived_sessions"),
		strings.Replace(storedThread("sessions"), `"saved"`, `"other"`, 1),
		strings.Replace(storedThread("sessions"), `"turns":`, `"parentThreadId":"parent","turns":`, 1),
	}
	for _, thread := range invalid {
		p.thread = thread
		p.metadata()
	}
	p.thread = storedThread("sessions")
	p.metadata()
	p.frames = append(p.frames,
		`>{"id":13,"method":"thread/archive","params":{"threadId":"saved"}}`,
		`<{"id":13,"error":{"code":-32010,"message":"archive refused"}}`,
	)
	p.thread = storedThread("archived_sessions")
	p.metadata()
	p.rpc("thread/unarchive", `{"threadId":"saved"}`, `{"thread":`+codexThread("wrong", "")+`}`)
	ctx := t.Context()
	core := newTestProvider(t, prepareCodexPeer(t, p.frames...))
	t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })
	_, err := core.Start(ctx)
	require.NoError(t, err)
	_, err = core.IsSessionArchived(ctx, " ")
	require.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
	missing, err := core.ArchiveSession(ctx, "saved")
	require.Equal(t, agent.ErrorNativeRejected, agent.CodeOf(err))
	require.Equal(t, new(false), missing.Acceptance.Sent)
	for range invalid {
		receipt, err := core.ArchiveSession(ctx, "saved")
		require.ErrorIs(t, err, codex.ErrProtocol)
		require.Equal(t, new(false), receipt.Acceptance.Sent)
	}
	rejected, err := core.ArchiveSession(ctx, "saved")
	require.Equal(t, agent.ErrorNativeRejected, agent.CodeOf(err))
	require.Equal(t, agent.Acceptance{Sent: new(true), NativeAccepted: new(false)}, rejected.Acceptance)
	unknown, err := core.UnarchiveSession(ctx, "saved")
	require.ErrorIs(t, err, codex.ErrProtocol)
	require.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(err))
	require.Equal(t, agent.Acceptance{Sent: new(true)}, unknown.Acceptance)
}
