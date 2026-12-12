package agentclaude_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentclaude "github.com/zoumo/agent-sdk-go/agent/claude"
	"github.com/zoumo/agent-sdk-go/client/claude"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestClaudeTitleOnClaimAndResume(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cwd, configDir := t.TempDir(), newResumeConfigDir(t)
	id := claudeResumePeerSessionID
	probe := newClaudeResumePeer(t, claudeResumePeerScenario{CWD: cwd})
	config := agentclaude.Config{
		Launch:                 &agentclaude.LaunchOptions{Executable: probe.CLIPath, Env: processenv.Complete(withClaudeConfigDir(probe.Env, configDir))},
		DisableContextSampling: true,
	}
	options := claude.SessionInfoOptions{Scope: claude.SessionQueryScope{ConfigDir: configDir, ProjectDir: cwd}}

	created, opening := openTitlePeer(t, ctx, config, cwd, "claim")
	require.Equal(t, id, created.ID())
	initial := "  中文  标题  "
	result := setTitleAsync(ctx, created, initial)
	control := expectTitleRequest(t, opening, id, initial)
	opening.send(`{"type":"control_response","response":{"subtype":"success","request_id":"unrelated"}}`)
	select {
	case err := <-result:
		t.Fatalf("unrelated response resolved rename: %v", err)
	default:
	}
	ackTitle(opening, control.RequestID)
	require.NoError(t, <-result)
	_, err := claude.GetSessionInfo(ctx, id, options)
	require.Error(t, err)
	require.NoError(t, created.Close(ctx))
	requireTitlePeerEOF(t, opening)

	transcript := writeResumeTranscript(t, configDir, resumeProjectKey(t, cwd), id, cwd)
	writeTitleMetadata := func(title string) {
		t.Helper()
		record, err := json.Marshal(map[string]string{"type": "custom-title", "sessionId": id, "customTitle": strings.TrimSpace(title)})
		require.NoError(t, err)
		file, err := os.OpenFile(transcript, os.O_WRONLY|os.O_APPEND, 0o600)
		require.NoError(t, err)
		_, err = file.Write(append(record, '\n'))
		require.NoError(t, errors.Join(err, file.Close()))
	}
	readTitle := func(expected string) {
		t.Helper()
		info, err := claude.GetSessionInfo(ctx, id, options)
		require.NoError(t, err)
		require.Equal(t, id, info.Info.SessionID)
		require.Equal(t, new(expected), info.Info.CustomTitle)
	}
	writeTitleMetadata(initial)
	resumed, resuming := openTitlePeer(t, ctx, config, cwd, "resume")
	require.Equal(t, id, resumed.ID())
	readTitle("中文  标题")
	updated := "  恢复  后  "
	result = setTitleAsync(ctx, resumed, updated)
	control = expectTitleRequest(t, resuming, id, updated)
	readTitle("中文  标题")
	writeTitleMetadata(updated)
	ackTitle(resuming, control.RequestID)
	require.NoError(t, <-result)
	readTitle("恢复  后")
	require.NoError(t, resumed.Close(ctx))
	requireTitlePeerEOF(t, resuming)
	readTitle("恢复  后")
}

func TestClaudeTitleRejectsWithoutRetryAndFencesClose(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	session, peer := openTitlePeer(t, ctx, agentclaude.Config{DisableContextSampling: true}, t.TempDir(), "claim")
	for _, invalid := range []string{" \t\u3000 ", "title\x00", string([]byte{255})} {
		err := session.(agent.TitleSetter).SetTitle(ctx, invalid)
		require.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
		var dispatch *claude.DispatchError
		require.ErrorAs(t, err, &dispatch)
		require.Equal(t, claude.NotSent, dispatch.State)
	}
	for _, test := range []struct {
		title, response string
		code            agent.ErrorCode
	}{
		{"rejected", "session_id is not the current session", agent.ErrorNativeRejected},
		{"missing", "Unsupported control request subtype", agent.ErrorUnsupported},
		{"missing (named)", "Unsupported control request subtype: rename_session", agent.ErrorUnsupported},
		{"policy", "rename_session is disabled by policy", agent.ErrorNativeRejected},
	} {
		result := setTitleAsync(ctx, session, test.title)
		control := expectTitleRequest(t, peer, session.ID(), test.title)
		peer.send(`{"type":"control_response","response":{"subtype":"error","request_id":%q,"error":%q}}`, control.RequestID, test.response)
		err := <-result
		require.Equal(t, test.code, agent.CodeOf(err))
		var rejection *claude.ControlError
		require.ErrorAs(t, err, &rejection)
		require.Equal(t, control.RequestID, rejection.RequestID)
	}
	caller, cancelCall := context.WithCancel(ctx)
	defer cancelCall()
	lost := setTitleAsync(caller, session, "lost response")
	control := expectTitleRequest(t, peer, session.ID(), "lost response")
	inFlight := setTitleAsync(ctx, session, "awaiting close")
	expectTitleRequest(t, peer, session.ID(), "awaiting close")
	cancelCall()
	require.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(<-lost))
	ackTitle(peer, control.RequestID)
	require.NoError(t, session.Close(ctx))
	require.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(<-inFlight))
	err := session.(agent.TitleSetter).SetTitle(ctx, "after close")
	require.Equal(t, agent.ErrorClosed, agent.CodeOf(err))
	requireTitlePeerEOF(t, peer)
}

func openTitlePeer(t *testing.T, ctx context.Context, config agentclaude.Config, cwd, mode string) (agent.Session, *dynamicToolsPeer) {
	t.Helper()
	peer := newDynamicToolsPeer(t, ctx)
	core := agentclaude.NewWithStream(config, func(_ context.Context, opts claude.SessionOptions) (agentclaude.TestStreamOpen, error) {
		if mode == "claim" {
			assert.True(t, opts.ClaimSession)
			assert.Empty(t, opts.ResumeID)
		} else {
			assert.Equal(t, claudeResumePeerSessionID, opts.ResumeID)
		}
		return agentclaude.TestStreamOpen{Transport: peer.transport}, nil
	})
	agentclaude.SetSessionIDGeneratorForTest(core, nil)
	_, err := core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, core.Stop(context.Background())) })
	attachment := attachDynamicTools(ctx, core, mode, agent.OpenOptions{Cwd: cwd})
	peer.reply(peer.expectControl("initialize").RequestID, `{"current_permission_mode":"bypassPermissions"}`)
	if mode == "claim" {
		claim := peer.expectControl("claim_session")
		peer.reply(claim.RequestID, `{"status":"ok","cwd":`+jsonString(t, cwd)+`,"session_id":`+jsonString(t, claudeResumePeerSessionID)+`}`)
	}
	peer.confirmPermissions()
	if mode == "resume" {
		peer.reply(peer.expectControl("get_status").RequestID, resumeStatusBody(claudeResumePeerSessionID, cwd))
	}
	return finishDynamicAttachment(t, ctx, attachment), peer
}

func setTitleAsync(ctx context.Context, session agent.Session, title string) <-chan error {
	result := make(chan error, 1)
	go func() { result <- session.(agent.TitleSetter).SetTitle(ctx, title) }()
	return result
}

func expectTitleRequest(t *testing.T, peer *dynamicToolsPeer, id, title string) dynamicPeerFrame {
	t.Helper()
	control := peer.expectControl("rename_session")
	raw, err := json.Marshal(map[string]string{"subtype": "rename_session", "title": title, "session_id": id, "source": "host"})
	require.NoError(t, err)
	require.JSONEq(t, string(raw), string(control.Request))
	return control
}

func ackTitle(peer *dynamicToolsPeer, requestID string) {
	peer.send(`{"type":"control_response","response":{"subtype":"success","request_id":%q}}`, requestID)
}

func requireTitlePeerEOF(t *testing.T, peer *dynamicToolsPeer) {
	t.Helper()
	trailing, err := io.ReadAll(peer.read)
	require.NoError(t, err)
	require.Empty(t, trailing)
}
