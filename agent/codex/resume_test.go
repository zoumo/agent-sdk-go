package agentcodex_test

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/codex"
	codextypes "github.com/zoumo/agent-sdk-go/client/codex/types"
)

func TestResumeDoesNotReplaySavedHistoryAndNativeClientUsesSameConnection(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	frames := append([]string(nil), mockCodexInit...)
	frames = append(frames,
		`>{"id":92,"method":"thread/resume","params":{"cwd":"/synthetic","excludeTurns":true,"threadId":"root-resume"}}`,
		`<{"id":92,"result":`+codexThreadResumeResult("root-resume")+`}`,
		`>{"id":93,"method":"thread/read","params":{"includeTurns":false,"threadId":"root-resume"}}`,
		`<{"id":93,"result":{"thread":`+codexThread("root-resume", "")+`}}`,
		`<{"method":"thread/tokenUsage/updated","params":{"threadId":"root-resume","tokenUsage":{"total":{"totalTokens":11971},"last":{"totalTokens":11971},"modelContextWindow":258400}}}`,
		`<{"method":"item/agentMessage/delta","params":{"threadId":"root-resume","turnId":"live-turn","itemId":"live-item","delta":"live"}}`,
		`>{"id":94,"method":"thread/unsubscribe","params":{"threadId":"root-resume"}}`,
		`<{"id":94,"result":{"status":"unsubscribed"}}`,
	)
	peerSession := prepareCodexPeer(t, frames...)
	provider := newTestProvider(t, peerSession)
	t.Cleanup(func() { assert.NoError(t, provider.Stop(context.Background())) })

	_, err := provider.Start(ctx)
	require.NoError(t, err)
	session, err := provider.Resume(ctx, agent.ResumeOptions{
		SessionID:   "root-resume",
		OpenOptions: agent.OpenOptions{Cwd: "/synthetic"},
	})
	require.NoError(t, err)
	closeSessionOnCleanup(t, session)
	assert.Equal(t, "root-resume", session.ID())

	client, err := provider.NativeClient()
	require.NoError(t, err)
	read, err := client.ReadThread(ctx, codextypes.ThreadReadParams{
		ThreadID:     "root-resume",
		IncludeTurns: codextypes.Some(false),
	})
	require.NoError(t, err)
	assert.Equal(t, "root-resume", read.Thread.ID)

	stream, err := session.Events()
	require.NoError(t, err)
	event, err := stream.Next(ctx)
	require.NoError(t, err)
	assert.Equal(t, agent.EventSessionUsageUpdate, event.Type())
	usage := event.Payload.(agent.UsageUpdatePayload)
	require.NotNil(t, usage.Context)
	assert.Equal(t, int64(11971), *usage.Context.UsedTokens)
	assert.Equal(t, int64(258400), *usage.Context.WindowTokens)
	require.NotNil(t, usage.Totals)
	assert.Equal(t, agent.UsageScopeSession, usage.Totals.Scope)
	assert.Equal(t, int64(11971), *usage.Totals.TotalTokens)

	event, err = stream.Next(ctx)
	require.NoError(t, err)
	assert.Equal(t, agent.EventAgentMessageChunk, event.Type())
	assert.Equal(t, agent.MessageChunk{
		MessageID: "live-item",
		Content:   []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "live"}}},
	}, event.Payload)

	interrupt, err := session.Interrupt(ctx, agent.InterruptOptions{})
	require.NoError(t, err)
	assert.Equal(t, agent.InterruptReceipt{Result: agent.InterruptNoActiveWork, Acceptance: agent.Acceptance{Sent: new(false)}}, interrupt)
	require.NoError(t, session.Close(ctx))
	_, err = stream.Next(ctx)
	require.ErrorIs(t, err, io.EOF)
}

func TestResumeReleaseProofReachesAgentAndAllowsSameIDRetry(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	frames := append([]string(nil), mockCodexInit...)
	frames = append(frames,
		`>{"id":92,"method":"thread/resume","params":{"cwd":"/synthetic","excludeTurns":true,"threadId":"root-resume"}}`,
		`<{"id":92,"error":{"code":-32603,"message":"synthetic rejection","data":{"detail":"retained"}}}`,
		`>{"id":93,"method":"thread/unsubscribe","params":{"threadId":"root-resume"}}`,
		`<{"id":93,"result":{"status":"notSubscribed"}}`,
		`>{"id":94,"method":"thread/resume","params":{"cwd":"/synthetic","excludeTurns":true,"threadId":"root-resume"}}`,
		`<{"id":94,"result":`+codexThreadResumeResult("root-resume")+`}`,
		`>{"id":95,"method":"thread/unsubscribe","params":{"threadId":"root-resume"}}`,
		`<{"id":95,"result":{"status":"unsubscribed"}}`,
	)
	provider := newTestProvider(t, prepareCodexPeer(t, frames...))
	t.Cleanup(func() { assert.NoError(t, provider.Stop(context.Background())) })
	_, err := provider.Start(ctx)
	require.NoError(t, err)

	options := agent.ResumeOptions{SessionID: "root-resume", OpenOptions: agent.OpenOptions{Cwd: "/synthetic"}}
	session, err := provider.Resume(ctx, options)
	require.Nil(t, session)
	var released *codex.ResumeReleasedError
	require.ErrorAs(t, err, &released)
	var failure *agent.OpenFailure
	require.ErrorAs(t, err, &failure)
	assert.True(t, failure.Released)
	assert.False(t, failure.RecoveryMaterialMissing)
	var classified *agent.Error
	require.ErrorAs(t, err, &classified)
	assert.Equal(t, agent.ErrorNativeRejected, classified.Code)
	assert.Equal(t, "resume_native_rejected", classified.Reason)
	var call *codex.CallError
	require.ErrorAs(t, released, &call)
	assert.Equal(t, "thread/resume", call.Method)
	assert.Equal(t, codex.Responded, call.Dispatch)
	var rpc *codex.RPCError
	require.ErrorAs(t, call, &rpc)
	assert.EqualValues(t, -32603, rpc.Code)
	assert.Equal(t, "synthetic rejection", rpc.Message)
	assert.JSONEq(t, `{"detail":"retained"}`, string(rpc.Data))

	session, err = provider.Resume(ctx, options)
	require.NoError(t, err)
	closeSessionOnCleanup(t, session)
	assert.Equal(t, options.SessionID, session.ID())
	require.NoError(t, session.Close(ctx))
}

func TestResumeReleaseProofNotDerivedFromResponded(t *testing.T) {
	const rejection = `"error":{"code":-32603,"message":"synthetic rejection"}`
	for _, test := range []struct {
		name, resumeReply, unsubscribeReply string
		resumeRejected                      bool
	}{
		{"detach rejected", rejection, `"error":{"code":-32602,"message":"unsubscribe rejected"}`, true},
		{"unknown detach status", rejection, `"result":{"status":"futureStatus"}`, true},
		{"malformed resume result", `"result":{}`, `"result":{"status":"notLoaded"}`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			frames := append([]string(nil), mockCodexInit...)
			frames = append(frames,
				`>{"id":92,"method":"thread/resume","params":{"cwd":"/synthetic","excludeTurns":true,"threadId":"root-resume"}}`,
				`<{"id":92,`+test.resumeReply+`}`,
				`>{"id":93,"method":"thread/unsubscribe","params":{"threadId":"root-resume"}}`,
				`<{"id":93,`+test.unsubscribeReply+`}`,
			)
			provider := newTestProvider(t, prepareCodexPeer(t, frames...))
			t.Cleanup(func() { assert.NoError(t, provider.Stop(context.Background())) })
			_, err := provider.Start(ctx)
			require.NoError(t, err)
			session, err := provider.Resume(ctx, agent.ResumeOptions{
				SessionID: "root-resume", OpenOptions: agent.OpenOptions{Cwd: "/synthetic"},
			})
			require.Error(t, err)
			assert.Nil(t, session)
			var released *codex.ResumeReleasedError
			assert.NotErrorAs(t, err, &released)
			var failure *agent.OpenFailure
			require.ErrorAs(t, err, &failure)
			assert.False(t, failure.Released)
			assert.False(t, failure.RecoveryMaterialMissing)
			var call *codex.CallError
			require.ErrorAs(t, err, &call)
			assert.Equal(t, "thread/resume", call.Method)
			assert.Equal(t, codex.Responded, call.Dispatch)
			if test.resumeRejected {
				assert.Equal(t, agent.ErrorNativeRejected, agent.CodeOf(err))
				var rpc *codex.RPCError
				require.ErrorAs(t, err, &rpc)
				assert.EqualValues(t, -32603, rpc.Code)
				assert.Equal(t, "synthetic rejection", rpc.Message)
			} else {
				assert.ErrorIs(t, err, codex.ErrProtocol)
			}
		})
	}
}

func codexThreadResumeResult(threadID string) string {
	const savedTurns = `[
		{
			"id": "saved-turn",
			"items": [
				{"type": "agentMessage", "id": "saved-item", "text": "saved history"}
			],
			"status": "completed",
			"startedAt": 1699999990,
			"completedAt": 1699999991
		}
	]`
	return strings.Replace(
		codexThreadStartResult(threadID),
		`"turns": []`,
		`"turns": `+savedTurns,
		1,
	)
}

func codexThread(threadID, turns string) string {
	if turns == "" {
		turns = "[]"
	}
	return `{
		"id": "` + threadID + `",
		"sessionId": "synthetic",
		"cliVersion": "0.162.1",
		"createdAt": 1,
		"updatedAt": 2,
		"cwd": "/synthetic",
		"ephemeral": false,
		"modelProvider": "synthetic",
		"preview": "",
		"projectId": null,
		"source": "appServer",
		"status": {"type": "idle"},
		"turns": ` + turns + `
	}`
}
