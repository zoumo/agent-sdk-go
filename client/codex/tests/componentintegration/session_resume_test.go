package componentintegration

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/client/codex"
	"github.com/zoumo/agent-sdk-go/client/codex/types"
	"github.com/zoumo/agent-sdk-go/internal/codexbridge"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestNativeSessionPermissionParamsOnStartAndResume(t *testing.T) {
	for _, tc := range []struct {
		name     string
		policy   types.Optional[types.AskForApproval]
		reviewer types.Optional[types.ApprovalsReviewer]
		sandbox  types.Optional[types.SandboxMode]
		want     string
	}{
		{name: "omitted", want: `{}`},
		{
			name:     "explicit native settings",
			policy:   types.Some(types.AskForApproval{Value: new(types.ApprovalPolicyOnRequest)}),
			reviewer: types.Some(types.ApprovalsReviewerAutoReview),
			sandbox:  types.Some(types.SandboxModeReadOnly),
			want:     `{"approvalPolicy":"on-request","approvalsReviewer":"auto_review","sandbox":"read-only"}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			startPeer := startFake(t, "normal", codex.Limits{})
			started, err := codex.Open(t.Context(), codex.SessionOptions{
				Client: startPeer.c,
				Thread: types.ThreadStartParams{
					ApprovalPolicy:    tc.policy,
					ApprovalsReviewer: tc.reviewer,
					Sandbox:           tc.sandbox,
				},
			})
			require.NoError(t, err)
			t.Cleanup(func() { _ = started.Close() })
			require.JSONEq(t, tc.want, string(requireFrame(t, startPeer, "thread/start").Params))

			resumePeer := startFake(t, "resume-normal", codex.Limits{})
			resumed, err := codex.Open(t.Context(), codex.SessionOptions{
				Client: resumePeer.c,
				Resume: &types.ThreadResumeParams{
					ThreadID:          resumedNativeID,
					ApprovalPolicy:    tc.policy,
					ApprovalsReviewer: tc.reviewer,
					Sandbox:           tc.sandbox,
				},
			})
			require.NoError(t, err)
			t.Cleanup(func() { _ = resumed.Close() })
			var params map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(requireFrame(t, resumePeer, "thread/resume").Params, &params))
			var threadID string
			require.NoError(t, json.Unmarshal(params["threadId"], &threadID))
			require.Equal(t, resumedNativeID, threadID)
			delete(params, "threadId")
			wire, err := json.Marshal(params)
			require.NoError(t, err)
			require.JSONEq(t, tc.want, string(wire))
		})
	}
}

func TestNativeSessionSearchMCPOnStartAndResume(t *testing.T) {
	for _, test := range []struct {
		name  string
		value types.Optional[bool]
		want  string
	}{
		{name: "omitted"},
		{name: "false", value: types.Some(false), want: "false"},
		{name: "true", value: types.Some(true), want: "true"},
		{name: "null", value: types.Null[bool](), want: "null"},
	} {
		t.Run(test.name, func(t *testing.T) {
			start := startFake(t, "normal", codex.Limits{})
			started, err := codex.Open(t.Context(), codex.SessionOptions{
				Client: start.c,
				Thread: types.ThreadStartParams{UseSearchMCP: test.value},
			})
			require.NoError(t, err)
			t.Cleanup(func() { _ = started.Close() })
			want := map[string]json.RawMessage{}
			if test.want != "" {
				want["useSearchMcp"] = json.RawMessage(test.want)
			}
			var params map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(requireFrame(t, start, "thread/start").Params, &params))
			require.Equal(t, want, params)

			resume := startFake(t, "resume-normal", codex.Limits{})
			resumed, err := codex.Open(t.Context(), codex.SessionOptions{
				Client: resume.c,
				Resume: &types.ThreadResumeParams{ThreadID: resumedNativeID, UseSearchMCP: test.value},
			})
			require.NoError(t, err)
			t.Cleanup(func() { _ = resumed.Close() })
			want["threadId"], err = json.Marshal(resumedNativeID)
			require.NoError(t, err)
			var resumedParams map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(requireFrame(t, resume, "thread/resume").Params, &resumedParams))
			require.Equal(t, want, resumedParams)
		})
	}
}

func TestNativeSessionDynamicToolOutputSchemas(t *testing.T) {
	const outputSchema = `{"type":"object","const":9007199254740993}`
	dynamicTools := types.Some([]types.DynamicToolSpec{
		{Function: &types.FunctionDynamicToolSpec{
			Name: "standalone", Description: "Standalone", InputSchema: json.RawMessage(`{}`),
			OutputSchema: types.Some(json.RawMessage(outputSchema)),
		}},
		{Namespace: &types.NamespaceDynamicToolSpec{
			Name: "group", Description: "Group", Tools: []types.DynamicToolNamespaceTool{
				{Function: &types.FunctionDynamicToolNamespaceTool{
					Name: "nested", Description: "Nested", InputSchema: json.RawMessage(`{}`),
					OutputSchema: types.Null[json.RawMessage](),
				}},
			},
		}},
	})
	const startJSON = `{
		"useSearchMcp":false,
		"future":9007199254740993,
		"dynamicTools":[
			{"type":"function","name":"standalone","description":"Standalone","inputSchema":{},"outputSchema":` + outputSchema + `},
			{"type":"namespace","name":"group","description":"Group","tools":[
				{"type":"function","name":"nested","description":"Nested","inputSchema":{},"outputSchema":null}
			]}
		]
	}`

	peer := startFake(t, "normal", codex.Limits{})
	session, err := codex.Open(t.Context(), codex.SessionOptions{
		Client: peer.c,
		Thread: types.ThreadStartParams{
			DynamicTools:  dynamicTools,
			UseSearchMCP:  types.Some(false),
			UnknownFields: map[string]json.RawMessage{"future": json.RawMessage(`9007199254740993`)},
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	params := string(requireFrame(t, peer, "thread/start").Params)
	require.JSONEq(t, startJSON, params)
	require.Contains(t, params, outputSchema)
	require.Contains(t, params, `"future":9007199254740993`)
}

func TestSessionResumePreservesIdentityLiveOrderAndSeparateResponse(t *testing.T) {
	f := startFake(t, "resume-session", codex.Limits{})
	s, err := codex.Open(context.Background(), codex.SessionOptions{Client: f.c, Resume: &types.ThreadResumeParams{ThreadID: resumedNativeID}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	require.Equal(t, resumedNativeID, s.ThreadID())
	_, ok := s.StartResponse()
	require.False(t, ok)
	r, ok := s.ResumeResponse()
	require.True(t, ok)
	require.Equal(t, resumedNativeID, r.Thread.ID)
	require.Len(t, r.Thread.Turns, 1)
	require.Equal(t, "9007199254740993", string(r.UnknownFields["future"]))
	delete(r.UnknownFields, "future")
	r, _ = s.ResumeResponse()
	require.Equal(t, "9007199254740993", string(r.UnknownFields["future"]))
	// The peer emits exactly two notifications. The diagnostic count is read
	// under the same lock that admits them, so the FIFO can be drained after Close.
	require.Eventually(t, func() bool {
		return f.c.Diagnostics().Notifications == 2
	}, time.Second, time.Millisecond, "both resume notifications must reach the reader before Close")
	require.NoError(t, s.Close())
	for _, method := range []string{"future/beforeResume", "future/afterResume"} {
		got, err := s.Receive(context.Background())
		require.NoError(t, err)
		require.Equal(t, method, got.Event.Method)
		require.Equal(t, "live", got.Origin)
		require.Nil(t, got.Request)
	}
	_, err = s.Receive(context.Background())
	require.ErrorIs(t, err, io.EOF)
	assertMethods(t, f, "initialize", "initialized", "thread/resume", "thread/unsubscribe")
}

func TestSessionResumeFailuresReleaseReservationWithoutRetry(t *testing.T) {
	for _, mode := range []string{"resume-session-error", "resume-session-mismatch", "resume-session-wait"} {
		t.Run(mode, func(t *testing.T) {
			f := startFake(t, mode, codex.Limits{Subscriptions: 1})
			ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
			defer cancel()
			s, err := codex.Open(ctx, codex.SessionOptions{Client: f.c, Resume: &types.ThreadResumeParams{ThreadID: resumedNativeID}})
			require.Nil(t, s)
			require.Error(t, err)
			var call *codex.CallError
			require.ErrorAs(t, err, &call)
			if mode == "resume-session-wait" {
				require.Equal(t, codex.OutcomeUnknown, call.Dispatch)
			} else {
				require.Equal(t, codex.Responded, call.Dispatch)
			}
			if mode == "resume-session-mismatch" {
				require.ErrorIs(t, err, codex.ErrProtocol)
			}
			assertMethods(t, f, "initialize", "initialized", "thread/resume", "thread/unsubscribe")
			// The shared connection and single Session slot remain usable.
			started, err := codex.Open(context.Background(), codex.SessionOptions{Client: f.c})
			require.NoError(t, err)
			require.NoError(t, started.Close())
		})
	}
}

func TestSessionResumeValidationAndOwnershipBeforeDispatch(t *testing.T) {
	f := startFake(t, "resume-normal", codex.Limits{})
	waitTrace(t, f.trace, "initialized")
	for _, options := range []codex.SessionOptions{
		{Client: f.c, Resume: &types.ThreadResumeParams{}},
		{Client: f.c, Thread: types.ThreadStartParams{Model: types.Some("conflict")}, Resume: &types.ThreadResumeParams{ThreadID: resumedNativeID}},
	} {
		_, err := codex.Open(context.Background(), options)
		require.ErrorIs(t, err, codex.ErrInvalidInput)
	}
	assertMethods(t, f, "initialize", "initialized")
	s, err := codex.Open(context.Background(), codex.SessionOptions{Client: f.c, Resume: &types.ThreadResumeParams{ThreadID: resumedNativeID}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	_, err = codex.Open(context.Background(), codex.SessionOptions{Client: f.c, Resume: &types.ThreadResumeParams{ThreadID: resumedNativeID}})
	require.ErrorIs(t, err, codex.ErrOwnershipConflict)
	_, err = f.c.ResumeThread(context.Background(), types.ThreadResumeParams{ThreadID: resumedNativeID})
	require.ErrorIs(t, err, codex.ErrOwnershipConflict)
	require.NoError(t, s.Close())
	assertMethods(t, f, "initialize", "initialized", "thread/resume", "thread/unsubscribe")
}

func TestSessionResumeDiscoveryDoesNotRestoreChildAuthority(t *testing.T) {
	f := startFake(t, "resume-config", codex.Limits{})
	s, err := codex.Open(context.Background(), codex.SessionOptions{Client: f.c, Resume: &types.ThreadResumeParams{ThreadID: resumedNativeID}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	children, err := s.ListSubagents(context.Background(), codex.SubagentQuery{})
	require.NoError(t, err)
	require.True(t, children.Coverage.EnumerationComplete)
	require.Equal(t, "old-child", children.Pages[0].Data[0].ID)
	sub, err := s.Submit(context.Background(), codex.Input{Input: []types.UserInput{}})
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	got, err := s.Receive(ctx)
	require.NoError(t, err)
	require.Nil(t, got.Request)
	require.Equal(t, "turn/completed", got.Event.Method)
	require.Equal(t, sub.Response.Turn.ID, got.Source.TurnID)
	require.NoError(t, s.Close())
	_, err = s.Receive(ctx)
	require.ErrorIs(t, err, io.EOF)
	require.NotEmpty(t, f.c.Unattributed().Records)
	require.NoError(t, f.c.Call(context.Background(), "echo", json.RawMessage(`{}`), nil))
}

func TestSessionResumeOwnedProcessReaped(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	dir := t.TempDir()
	pid := filepath.Join(dir, "pid")
	s, err := codex.Open(context.Background(), codex.SessionOptions{
		Stdio: &codex.StdioOptions{
			Executable: exe, Args: []string{"-test.run=^TestFakeChild$"},
			Env:        processenv.Complete(append(os.Environ(), "CODEX_SDK_HELPER=resume-normal", "CODEX_SDK_PID="+pid, "CODEX_SDK_TRACE="+filepath.Join(dir, "trace"))),
			Initialize: types.InitializeParams{ClientInfo: types.ClientInfo{Name: "resume-test", Version: "1"}},
		},
		Resume: &types.ThreadResumeParams{ThreadID: resumedNativeID},
	})
	require.NoError(t, err)
	require.NoError(t, s.Close())
	assertReaped(t, pid)
	require.NoError(t, s.Close())
	select {
	case <-s.Done():
	default:
		t.Fatal("owned session not closed")
	}
}

func TestSessionResumeFailedDetachRetainsOwnershipFence(t *testing.T) {
	f := startFake(t, "resume-error", codex.Limits{})
	options := codex.SessionOptions{Client: f.c, Resume: &types.ThreadResumeParams{ThreadID: resumedNativeID}}
	s, err := codex.Open(context.Background(), options)
	require.Nil(t, s)
	require.Error(t, err)
	assertMethods(t, f, "initialize", "initialized", "thread/resume", "thread/unsubscribe")
	_, err = codex.Open(context.Background(), options)
	require.ErrorIs(t, err, codex.ErrOwnershipConflict)
	assertMethods(t, f, "initialize", "initialized", "thread/resume", "thread/unsubscribe")
	require.NoError(t, f.c.Call(context.Background(), "echo", json.RawMessage(`{}`), nil))
}

func TestRecoveryOwnershipAfterUnsentRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer := newLateStartPeer(t, codex.Limits{})
		rejectClosing := func(method string) {
			t.Helper()
			frame := peer.next(t, method)
			peer.send(t, fmt.Sprintf(`{"id":%s,"error":{"code":-32001,"message":"thread is closing"}}`, frame.ID))
		}
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		ctx = context.WithValue(ctx, codexbridge.RecoveryKey{}, true)
		options := codex.SessionOptions{Client: peer.client, Resume: &types.ThreadResumeParams{ThreadID: "1"}}
		result := make(chan error, 1)
		attempt := func() {
			_, err := codex.Open(ctx, options)
			result <- err
		}
		go attempt()
		rejectClosing("thread/resume")
		rejectClosing("thread/unsubscribe")
		var released *codex.ResumeReleasedError
		require.NotErrorAs(t, <-result, &released)

		options.Resume.Config = types.Some(map[string]json.RawMessage{"invalid": json.RawMessage("{")})
		go attempt()
		rejectClosing("thread/unsubscribe")
		require.Empty(t, peer.frames)
		var call *codex.CallError
		require.ErrorAs(t, <-result, &call)
		require.Equal(t, "thread/resume", call.Method)
		require.Equal(t, codex.NotSent, call.Dispatch)
		_, err := codex.Open(ctx, options)
		require.ErrorIs(t, err, codex.ErrOwnershipConflict)
		require.Empty(t, peer.frames)
	})
}
