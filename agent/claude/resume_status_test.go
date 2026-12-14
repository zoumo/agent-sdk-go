package agentclaude_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/claude"
)

func resumeStatusBody(id, cwd string) string {
	return fmt.Sprintf(`{"sections":[{"title":"Session","rows":[{"label":"Session ID","value":%q},{"label":"cwd","value":%q}]}]}`, id, cwd)
}

func TestProviderResumeStatusPrivateRowsOnlyInNative(t *testing.T) {
	for _, malformed := range []bool{false, true} {
		t.Run(strconv.FormatBool(malformed), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cwd, config := t.TempDir(), newResumeConfigDir(t)
			writeResumeTranscript(t, config, resumeProjectKey(t, cwd), claudeResumePeerSessionID, cwd)
			body := resumeStatusBody(claudeResumePeerSessionID, cwd)
			body = body[:len(body)-1] + `,"account":{"private":"STATUS_PRIVATE_SENTINEL"}}`
			if malformed {
				body = `{"sections":[],"sections":[],"account":{"private":"STATUS_PRIVATE_SENTINEL"}}`
			}
			peer := newClaudeResumePeer(t, claudeResumePeerScenario{CWD: cwd, StatusResponse: body})
			provider := newResumeProvider(t, peer.CLIPath, peer.Env, config, time.Second)
			session, err := provider.Resume(ctx, agent.ResumeOptions{SessionID: claudeResumePeerSessionID, OpenOptions: agent.OpenOptions{Cwd: cwd}})
			if malformed {
				require.Error(t, err)
				assert.Nil(t, session)
				assert.NotContains(t, err.Error(), "STATUS_PRIVATE_SENTINEL")
				var native *claude.Error
				assert.NotErrorAs(t, err, &native)
				return
			}
			require.NoError(t, err)
			closeSessionOnCleanup(t, session)
			stream, err := session.Events()
			require.NoError(t, err)
			require.NoError(t, session.Close(ctx))
			found := false
			for {
				event, err := stream.Next(ctx)
				if err != nil {
					break
				}
				if event.Native != nil && strings.Contains(string(event.Native.Raw), "STATUS_PRIVATE_SENTINEL") {
					found = true
					assert.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventConsumed}, event.Payload)
				}
				data, err := json.Marshal([]any{event.Payload, event.Meta})
				require.NoError(t, err)
				assert.NotContains(t, string(data), "STATUS_PRIVATE_SENTINEL")
			}
			assert.True(t, found)
		})
	}
}

func TestProviderResumeConfirmsReadOnlyStatus(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cwd, config := t.TempDir(), newResumeConfigDir(t)
	writeResumeTranscript(t, config, resumeProjectKey(t, cwd), claudeResumePeerSessionID, cwd)
	peer := newClaudeResumePeer(t, claudeResumePeerScenario{CWD: cwd, StatusResponse: resumeStatusBody(claudeResumePeerSessionID, cwd)})
	provider := newResumeProvider(t, peer.CLIPath, peer.Env, config, time.Second)
	session, err := provider.Resume(ctx, agent.ResumeOptions{SessionID: claudeResumePeerSessionID, OpenOptions: agent.OpenOptions{Cwd: cwd}})
	require.NoError(t, err)
	closeSessionOnCleanup(t, session)
	assert.Equal(t, claudeResumePeerSessionID, session.ID())
	require.NoError(t, session.Close(ctx))
	observation := readOpenPeerObservation(t, peer.Observation)
	assert.Empty(t, observation.UserFrames)
}

func TestProviderResumeDistinguishesNativeRefusalFromMissingTranscript(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cwd, config := t.TempDir(), newResumeConfigDir(t)
	transcript := writeResumeTranscript(t, config, resumeProjectKey(t, cwd), claudeResumePeerSessionID, cwd)
	envPath := filepath.Join(t.TempDir(), "environment.json")
	peer := newClaudeResumePeer(t, claudeResumePeerScenario{
		CWD:             cwd,
		VersionOutput:   "2.1.341 (Claude Code)\n",
		SessionEnvPath:  envPath,
		EnvironmentKeys: []string{"CLAUDE_CODE_STARTUP_FAILURE_RESULTS"},
		Frames: []string{
			`{"type":"result","subtype":"error_during_execution","is_error":true,"startup_failure_reason":"org_config_refused","errors":["PRIVATE_REFUSAL_DETAIL"],"session_id":"other"}`,
		},
		ExitAfterFrames: new(1),
	})
	provider := newResumeProvider(t, peer.CLIPath, peer.Env, config, time.Second)
	options := agent.ResumeOptions{SessionID: claudeResumePeerSessionID, OpenOptions: agent.OpenOptions{Cwd: cwd}}
	session, err := provider.Resume(ctx, options)
	require.Error(t, err)
	require.Nil(t, session)
	var detail *agent.Error
	require.ErrorAs(t, err, &detail)
	require.Equal(t, agent.ErrorNativeRejected, detail.Code)
	require.Equal(t, agent.ErrorReasonForCode("resume", agent.ErrorNativeRejected), detail.Reason)
	require.NotContains(t, err.Error(), "PRIVATE_REFUSAL_DETAIL")
	var failure *agent.OpenFailure
	require.ErrorAs(t, err, &failure)
	assert.True(t, failure.Released)
	assert.False(t, failure.RecoveryMaterialMissing)
	var native *claude.Error
	require.NotErrorAs(t, err, &native)
	env, err := os.ReadFile(envPath)
	require.NoError(t, err)
	require.JSONEq(t, `{"CLAUDE_CODE_STARTUP_FAILURE_RESULTS":"1"}`, string(env))

	require.NoError(t, os.Remove(transcript))
	session, err = provider.Resume(ctx, options)
	require.Error(t, err)
	require.Nil(t, session)
	require.ErrorAs(t, err, &detail)
	require.Equal(t, agent.ErrorFailedPrecondition, detail.Code)
	require.Equal(t, "resume_preflight_missing", detail.Reason)
	require.ErrorAs(t, err, &failure)
	assert.True(t, failure.Released)
	assert.True(t, failure.RecoveryMaterialMissing)
}

func TestProviderResumeDrainsEachWritesLostFrameAfterSuccess(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cwd, config := t.TempDir(), newResumeConfigDir(t)
	writeResumeTranscript(t, config, resumeProjectKey(t, cwd), claudeResumePeerSessionID, cwd)
	writesLost := `{"type":"system","subtype":"session_writes_lost","session_id":"__SESSION_ID__","lost":["transcript","global_config"],` +
		`"error_code":"ENOSPC","transcript_session_ids":["__SESSION_ID__","prior"],"error":"PRIVATE_DETAIL","path":"/private/config"}`
	peer := newClaudeResumePeer(t, claudeResumePeerScenario{
		CWD:           cwd,
		VersionOutput: "2.1.341 (Claude Code)\n",
		AfterStatus: []string{
			`{"type":"system","subtype":"init","session_id":"__SESSION_ID__","cwd":"__CWD__","claude_code_version":"2.1.341"}`,
			`{"type":"result","subtype":"success","session_id":"__SESSION_ID__","total_cost_usd":0.075357,"modelUsage":{"main":{"inputTokens":4927,"outputTokens":1266,"cacheReadInputTokens":38144,"cacheCreationInputTokens":0}}}`,
		},
		OnEOF: []string{
			`{"type":"keep_alive"}`,
			`{"type":"system","subtype":"init","session_id":"ordinary-output-after-close","cwd":"__CWD__"}`,
			writesLost,
			`{"type":"keep_alive"}`,
			writesLost,
		},
	})
	provider := newResumeProvider(t, peer.CLIPath, peer.Env, config, time.Second)
	session, err := provider.Resume(ctx, agent.ResumeOptions{SessionID: claudeResumePeerSessionID, OpenOptions: agent.OpenOptions{Cwd: cwd}})
	require.NoError(t, err)
	closeSessionOnCleanup(t, session)
	stream, err := session.Events()
	require.NoError(t, err)
	requireStartupForwardingGap(t, ctx, stream)
	completed := nextEvent(t, ctx, stream)
	usage, ok := completed.Payload.(agent.UsageUpdatePayload)
	require.True(t, ok, "expected usage for the successful result")
	require.NotNil(t, usage.Totals)
	require.Equal(t, agent.UsageScopeSession, usage.Totals.Scope)
	require.Equal(t, new(int64(44337)), usage.Totals.TotalTokens)
	require.Equal(t, &agent.UsageCost{Amount: "0.075357", Currency: "USD"}, usage.Totals.Cost)

	require.NoError(t, session.Close(ctx))
	require.NoError(t, session.Wait(ctx))
	expected := strings.ReplaceAll(writesLost, "__SESSION_ID__", claudeResumePeerSessionID)
	diagnostic := nextNativeReason(t, ctx, stream, agent.NativeEventUnsupported)
	require.Equal(t, claudeResumePeerSessionID, diagnostic.SessionID)
	assertClaudeNative(t, diagnostic, expected)
	repeated := nextRawEvent(t, ctx, stream)
	require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventConsumed}, repeated.Payload)
	assertClaudeNative(t, repeated, expected)
	_, err = stream.Next(ctx)
	require.ErrorIs(t, err, io.EOF)
}

func TestProviderResumeRejectsInvalidStatus(t *testing.T) {
	for _, name := range []string{"missing", "duplicate id", "duplicate cwd", "empty id", "wrong id", "wrong cwd", "relative cwd", "wrong type", "duplicate key", "wrong request", "native error"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cwd, config := t.TempDir(), newResumeConfigDir(t)
			writeResumeTranscript(t, config, resumeProjectKey(t, cwd), claudeResumePeerSessionID, cwd)
			body := resumeStatusBody(claudeResumePeerSessionID, cwd)
			code := agent.ErrorNativeRejected
			switch name {
			case "missing":
				body = `{"sections":[]}`
			case "duplicate id":
				body = fmt.Sprintf(`{"sections":[{"rows":[{"label":"Session ID","value":%q},{"label":"Session ID","value":%q},{"label":"cwd","value":%q}]}]}`, claudeResumePeerSessionID, claudeResumePeerSessionID, cwd)
			case "duplicate cwd":
				body = fmt.Sprintf(`{"sections":[{"rows":[{"label":"Session ID","value":%q},{"label":"cwd","value":%q},{"label":"cwd","value":%q}]}]}`, claudeResumePeerSessionID, cwd, cwd)
			case "empty id":
				body = resumeStatusBody("", cwd)
			case "wrong id":
				body = resumeStatusBody("22222222-2222-4222-8222-222222222222", cwd)
			case "wrong cwd":
				body = resumeStatusBody(claudeResumePeerSessionID, t.TempDir())
			case "relative cwd":
				body = resumeStatusBody(claudeResumePeerSessionID, "relative")
			case "wrong type":
				body = `{"sections":[{"rows":[{"label":"Session ID","value":42}]}]}`
			case "duplicate key":
				body = `{"sections":[],"sections":[]}`
			case "wrong request", "native error":
				code = agent.ErrorUnavailable
			}
			peer := newClaudeResumePeer(t, claudeResumePeerScenario{CWD: cwd, StatusResponse: body, StatusWrongID: name == "wrong request", StatusError: name == "native error"})
			provider := newResumeProvider(t, peer.CLIPath, peer.Env, config, 250*time.Millisecond)
			session, err := provider.Resume(ctx, agent.ResumeOptions{SessionID: claudeResumePeerSessionID, OpenOptions: agent.OpenOptions{Cwd: cwd}})
			require.Error(t, err)
			assert.Nil(t, session)
			assert.Equal(t, code, agent.CodeOf(err))
			var failure *agent.OpenFailure
			require.ErrorAs(t, err, &failure)
			assert.True(t, failure.Released)
			assert.False(t, failure.RecoveryMaterialMissing)
		})
	}
}
