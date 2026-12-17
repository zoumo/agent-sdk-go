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

func TestCoreUnarchiveConflictingResponse(t *testing.T) {
	restored := storedThread("sessions")
	for _, tc := range []struct{ name, thread string }{
		{"still archived", storedThread("archived_sessions")},
		{"child", strings.Replace(restored, `"turns":`, `"parentThreadId":"parent","turns":`, 1)},
		{"session", strings.Replace(restored, `"sessionId": "synthetic"`, `"sessionId": "other"`, 1)},
		{"created", strings.Replace(restored, `"createdAt": 1`, `"createdAt": 2`, 1)},
		{"provider", strings.Replace(restored, `"modelProvider": "synthetic"`, `"modelProvider": "other"`, 1)},
		{"cwd", strings.Replace(restored, `"cwd": "/synthetic"`, `"cwd": "/other"`, 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := historyPeer{frames: append([]string(nil), mockCodexInit...), thread: storedThread("archived_sessions")}
			p.metadata()
			p.rpc("thread/unarchive", `{"threadId":"saved"}`, `{"thread":`+tc.thread+`}`)
			core := newTestProvider(t, prepareCodexPeer(t, p.frames...))
			t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })
			_, err := core.Start(t.Context())
			require.NoError(t, err)
			receipt, err := core.UnarchiveSession(t.Context(), "saved")
			require.ErrorIs(t, err, codex.ErrProtocol)
			require.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(err))
			require.Equal(t, agent.Acceptance{Sent: new(true)}, receipt.Acceptance)
			var call *codex.CallError
			require.ErrorAs(t, err, &call)
			require.Equal(t, "thread/unarchive", call.Method)
			require.Equal(t, codex.Responded, call.Dispatch)
		})
	}
}

func TestResumeMetadataRejection(t *testing.T) {
	frames := append([]string(nil), mockCodexInit...)
	frames = append(frames,
		`>{"id":12,"method":"thread/read","params":`+readParams+`}`,
		`<{"id":12,"error":{"code":-32600,"message":"thread not found"}}`,
	)
	core := newTestProvider(t, prepareCodexPeer(t, frames...))
	t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })
	_, err := core.Start(t.Context())
	require.NoError(t, err)
	s, err := core.Resume(t.Context(), agent.ResumeOptions{SessionID: "saved", OpenOptions: agent.OpenOptions{Cwd: "/synthetic"}})
	require.Nil(t, s)
	var failure *agent.OpenFailure
	require.ErrorAs(t, err, &failure)
	require.True(t, failure.Released)
	var classified *agent.Error
	require.ErrorAs(t, err, &classified)
	require.Equal(t, agent.ErrorNativeRejected, classified.Code)
	require.Equal(t, "resume_native_rejected", classified.Reason)
	var call *codex.CallError
	require.ErrorAs(t, err, &call)
	require.Equal(t, "thread/read", call.Method)
	var rpc *codex.RPCError
	require.ErrorAs(t, err, &rpc)
	require.EqualValues(t, -32600, rpc.Code)
}

func TestResumeRequireUnarchived(t *testing.T) {
	for _, mode := range []string{"resume", "replay"} {
		t.Run(mode, func(t *testing.T) {
			p := historyPeer{frames: append([]string(nil), mockCodexInit...), thread: storedThread("archived_sessions")}
			p.metadata()
			core := newTestProvider(t, prepareCodexPeer(t, p.frames...))
			t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })
			ctx := t.Context()
			_, err := core.Start(ctx)
			require.NoError(t, err)
			options := agent.ResumeOptions{
				SessionID:         "saved",
				RequireUnarchived: true,
				OpenOptions:       agent.OpenOptions{Cwd: "/synthetic"},
			}
			var session agent.Session
			if mode == "replay" {
				session, err = core.ResumeWithReplay(ctx, options)
			} else {
				session, err = core.Resume(ctx, options)
			}
			require.Nil(t, session)
			var failure *agent.OpenFailure
			require.ErrorAs(t, err, &failure)
			require.True(t, failure.Released)
			var rejected *agent.Error
			require.ErrorAs(t, err, &rejected)
			require.Equal(t, agent.ErrorFailedPrecondition, rejected.Code)
			require.Equal(t, "session_archived", rejected.Reason)
		})
	}
}

func TestResumeAutoUnarchiveAndSubmitOnce(t *testing.T) {
	for _, mode := range []string{"sessions", "archived_sessions", "custom", "unsupported read"} {
		t.Run(mode, func(t *testing.T) {
			p := historyPeer{frames: append([]string(nil), mockCodexInit...), thread: storedThread(mode)}
			if mode == "unsupported read" {
				p.frames = append(p.frames,
					`>{"id":12,"method":"thread/read","params":`+readParams+`}`,
					`<{"id":12,"error":{"code":-32601,"message":"Method not found"}}`,
				)
			} else {
				p.metadata()
			}
			if mode == "archived_sessions" {
				p.rpc("thread/unarchive", `{"threadId":"saved"}`, `{"thread":`+storedThread("sessions")+`}`)
			}
			p.rpc("thread/resume", `{"threadId":"saved","cwd":"/synthetic","excludeTurns":true}`, codexThreadResumeResult("saved"))
			p.rpc("turn/start", `{"input":[{"text":"continue","type":"text"}],"threadId":"saved"}`, `{"turn":{"id":"live","items":[],"status":"inProgress"}}`)
			p.rpc("thread/unsubscribe", `{"threadId":"saved"}`, `{"status":"unsubscribed"}`)
			ctx := t.Context()
			core := newTestProvider(t, prepareCodexPeer(t, p.frames...))
			t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })
			_, err := core.Start(ctx)
			require.NoError(t, err)
			s, err := core.Resume(ctx, agent.ResumeOptions{SessionID: "saved", OpenOptions: agent.OpenOptions{Cwd: "/synthetic"}})
			require.NoError(t, err)
			closeSessionOnCleanup(t, s)
			require.Equal(t, "saved", s.ID())
			receipt, err := s.StartOrSteer(ctx, textInput("continue"))
			require.NoError(t, err)
			require.Equal(t, "live", receipt.Submission)
			require.NoError(t, s.Close(ctx))
		})
	}
}

func TestResumeAutoUnarchiveFailsBeforeAttachment(t *testing.T) {
	for _, tc := range []struct {
		name   string
		thread string
		reply  string
	}{
		{"wrong read", codexThread("other", ""), ""},
		{"rejected", storedThread("archived_sessions"), `"error":{"code":-32001,"message":"unarchive refused"}`},
		{"still archived", storedThread("archived_sessions"), `"result":{"thread":` + storedThread("archived_sessions") + `}`},
		{"wrong unarchive", storedThread("archived_sessions"), `"result":{"thread":` + codexThread("other", "") + `}`},
		{"changed session", storedThread("archived_sessions"), `"result":{"thread":` + strings.Replace(storedThread("sessions"), `"sessionId": "synthetic"`, `"sessionId": "other"`, 1) + `}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := historyPeer{frames: append([]string(nil), mockCodexInit...), thread: tc.thread}
			p.metadata()
			if tc.reply != "" {
				p.frames = append(p.frames,
					`>{"id":12,"method":"thread/unarchive","params":{"threadId":"saved"}}`,
					`<{"id":12,`+tc.reply+`}`,
				)
			}
			ctx := t.Context()
			core := newTestProvider(t, prepareCodexPeer(t, p.frames...))
			t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })
			_, err := core.Start(ctx)
			require.NoError(t, err)
			s, err := core.Resume(ctx, agent.ResumeOptions{SessionID: "saved", OpenOptions: agent.OpenOptions{Cwd: "/synthetic"}})
			require.Nil(t, s)
			var failure *agent.OpenFailure
			require.ErrorAs(t, err, &failure)
			require.True(t, failure.Released)
			if tc.name == "rejected" {
				require.Equal(t, agent.ErrorNativeRejected, agent.CodeOf(err))
			} else {
				require.ErrorIs(t, err, codex.ErrProtocol)
			}
		})
	}
}

func TestResumeWithReplayUsesUnarchivedSource(t *testing.T) {
	p := historyPeer{frames: append([]string(nil), mockCodexInit...), thread: storedThread("archived_sessions")}
	p.metadata()
	p.thread = storedThread("sessions")
	p.rpc("thread/unarchive", `{"threadId":"saved"}`, `{"thread":`+p.thread+`}`)
	p.resume("")
	ctx, s := p.open(t)
	require.Contains(t, string(s.ReplaySource().Native), "/synthetic/sessions/saved.jsonl")
	require.NoError(t, s.Close(ctx))
}

func TestResumeAutoUnarchiveReleasesChangedSession(t *testing.T) {
	p := historyPeer{frames: append([]string(nil), mockCodexInit...), thread: storedThread("archived_sessions")}
	p.metadata()
	p.rpc("thread/unarchive", `{"threadId":"saved"}`, `{"thread":`+storedThread("sessions")+`}`)
	changed := strings.Replace(codexThreadResumeResult("saved"), `"sessionId": "synthetic"`, `"sessionId": "other"`, 1)
	p.rpc("thread/resume", `{"threadId":"saved","cwd":"/synthetic","excludeTurns":true}`, changed)
	p.rpc("thread/unsubscribe", `{"threadId":"saved"}`, `{"status":"unsubscribed"}`)
	ctx := t.Context()
	core := newTestProvider(t, prepareCodexPeer(t, p.frames...))
	t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })
	_, err := core.Start(ctx)
	require.NoError(t, err)
	s, err := core.Resume(ctx, agent.ResumeOptions{SessionID: "saved", OpenOptions: agent.OpenOptions{Cwd: "/synthetic"}})
	require.Nil(t, s)
	require.ErrorContains(t, err, "resume changed session identity")
	var failure *agent.OpenFailure
	require.ErrorAs(t, err, &failure)
	require.True(t, failure.Released)
}
