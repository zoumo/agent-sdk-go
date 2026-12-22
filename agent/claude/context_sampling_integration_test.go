package agentclaude_test

import (
	"context"
	"encoding/json"
	"fmt"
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

func TestClaudeNativeCompactionBatch(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("disabled=%t", disabled), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			peer, session, stream := openContextPeerWithNativeOption(t, ctx, disabled)
			_ = expectContextSummary(t, peer)
			raw := fmt.Sprintf(`{"type":"system","subtype":"compact_boundary","session_id":%q,"future":null}`, session.ID())
			peer.send("%s", raw)
			if !disabled {
				for range 3 {
					consumed := nextRawEvent(t, ctx, stream)
					require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventConsumed}, consumed.Payload)
				}
				event := nextRawEvent(t, ctx, stream)
				require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventUnsupported}, event.Payload)
				assertClaudeNative(t, event, raw)
			}
			usage := nextRawEvent(t, ctx, stream)
			require.Nil(t, usage.Native)
			assert.Equal(t, agent.ContextUsageUnknown, usage.Payload.(agent.UsageUpdatePayload).Context.State)
			peer.send(`{"type":"system","subtype":"commands_changed","session_id":%q,"commands":[]}`, session.ID())
			require.Equal(t, agent.EventSessionCommandsUpdate, nextRawEvent(t, ctx, stream).Type())
		})
	}
}

func TestClaudeNativeContextResponseBatch(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("disabled=%t", disabled), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			peer, session, stream := openContextPeerWithNativeOption(t, ctx, disabled)
			initial := expectContextSummary(t, peer)
			if !disabled {
				// Claim startup responses precede the sampling response.
				for range 3 {
					event := nextRawEvent(t, ctx, stream)
					require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventConsumed}, event.Payload)
				}
			}
			raw := fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"totalTokens":60,"future":null}}}`, initial.RequestID)
			peer.send("%s", raw)
			peer.send("%s", raw)
			peer.send(`{"type":"system","subtype":"commands_changed","session_id":%q,"commands":[]}`, session.ID())
			event := nextRawEvent(t, ctx, stream)
			require.IsType(t, agent.UsageUpdatePayload{}, event.Payload)
			assert.Equal(t, new(int64(60)), event.Payload.(agent.UsageUpdatePayload).Context.UsedTokens)
			if disabled {
				require.Nil(t, event.Native)
			} else {
				assertClaudeNative(t, event, raw)
				duplicate := nextRawEvent(t, ctx, stream)
				require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventConsumed}, duplicate.Payload)
				assertClaudeNative(t, duplicate, raw)
			}
			require.Equal(t, agent.EventSessionCommandsUpdate, nextRawEvent(t, ctx, stream).Type())
		})
	}
}

func TestClaudeContextRefreshAfterMalformedAndDuplicateReply(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("disableNative=%t", disabled), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			peer, session, stream := openContextPeerWithNativeOption(t, ctx, disabled)
			initial := expectContextSummary(t, peer)
			drainContextStartup(t, ctx, stream, disabled)
			peer.reply(initial.RequestID, `{"totalTokens":"invalid"}`)
			peer.reply(initial.RequestID, `{"totalTokens":"invalid"}`)
			if !disabled {
				for _, reason := range []agent.NativeEventReason{agent.NativeEventUnsupported, agent.NativeEventConsumed} {
					require.Equal(t, agent.NativeEventPayload{Reason: reason}, nextRawEvent(t, ctx, stream).Payload)
				}
			}

			input := submitContextInput(t, ctx, peer, session)
			result := fmt.Sprintf(`{"type":"result","subtype":"success","session_id":%q,"user_message_uuids":[%q],"usage":{"input_tokens":10,"output_tokens":4,"cache_read_input_tokens":6,"cache_creation_input_tokens":3}}`, session.ID(), input.Submission)
			peer.send("%s", result)
			refresh := expectContextSummary(t, peer)
			require.NotEqual(t, initial.RequestID, refresh.RequestID)
			response := fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"totalTokens":75}}}`, refresh.RequestID)
			peer.send("%s", response)

			turn := nextRawEvent(t, ctx, stream)
			require.IsType(t, agent.UsageUpdatePayload{}, turn.Payload)
			require.Equal(t, &agent.TurnUsagePayload{TurnID: input.Submission, TotalTokens: 23, CacheReadTokens: new(int64(6)), CacheWriteTokens: new(int64(3)), Coverage: agent.UsageCoverageMain}, turn.Payload.(agent.UsageUpdatePayload).Turn)
			sample := nextRawEvent(t, ctx, stream)
			require.IsType(t, agent.UsageUpdatePayload{}, sample.Payload)
			usage := sample.Payload.(agent.UsageUpdatePayload).Context
			require.NotNil(t, usage)
			assert.Equal(t, agent.ContextUsageAvailable, usage.State)
			assert.Equal(t, new(int64(75)), usage.UsedTokens)
			if disabled {
				assert.Nil(t, turn.Native)
				assert.Nil(t, sample.Native)
			} else {
				assertClaudeNative(t, turn, result)
				assertClaudeNative(t, sample, response)
			}
		})
	}
}

func TestClaudeCloseWithContextSampleInFlight(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	peer, session, stream := openContextPeer(t, ctx)
	expectContextSummary(t, peer)
	peer.send(`{"type":"system","subtype":"compact_boundary","session_id":%q}`, session.ID())
	require.Equal(t, agent.ContextUsageUnknown, nextClaudeUsage(t, ctx, stream).Context.State)
	require.NoError(t, session.Close(ctx))
	require.NoError(t, session.Wait(ctx))
}

func TestClaudeContextSummarySeparatesForegroundAndCumulativeUsage(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	peer, session, stream := openContextPeer(t, ctx)
	initial := expectContextSummary(t, peer)
	peer.reply(initial.RequestID, `{"totalTokens":60,"maxTokens":100,"percentage":61,"model":"main"}`)
	sample := nextClaudeUsage(t, ctx, stream).Context
	require.NotNil(t, sample)
	assert.Equal(t, new(int64(60)), sample.UsedTokens)
	assert.Equal(t, new(float64(61)), sample.UsedPercent)
	assert.Equal(t, new("main"), sample.Model)
	assert.False(t, sample.ObservedAt.IsZero())

	first := submitContextInput(t, ctx, peer, session)
	steer := submitContextInput(t, ctx, peer, session)
	id := session.ID()
	peer.send(`{"type":"stream_event","session_id":%q,"event":{"type":"message_start","message":{"id":"lookup"}}}`, id)
	peer.send(`{"type":"stream_event","session_id":%q,"event":{"type":"message_stop"}}`, id)
	peer.send(`{"type":"stream_event","session_id":%q,"event":{"type":"message_start","message":{"id":"answer"}}}`, id)
	peer.send(`{"type":"stream_event","session_id":%q,"event":{"type":"message_stop"}}`, id)
	peer.send(`{"type":"result","subtype":"success","session_id":%q,"parent_tool_use_id":"child-tool","agent_id":"child","total_cost_usd":100}`, id)
	gap := nextEvent(t, ctx, stream).Payload
	require.IsType(t, agent.SessionErrorPayload{}, gap)
	assert.Equal(t, "native_relationship_gap", gap.(agent.SessionErrorPayload).Reason)
	firstResult := `{"type":"result","subtype":"success","session_id":%q,"result_index":0,"uuid":"first-result",
		"user_message_uuids":[%q,%q],"usage":{"input_tokens":10,"output_tokens":4,"cache_read_input_tokens":6,"cache_creation_input_tokens":3},
		"modelUsage":{"main":{"inputTokens":10,"outputTokens":4,"cacheReadInputTokens":6,"cacheCreationInputTokens":3},
		"auxiliary":{"inputTokens":1,"outputTokens":2,"cacheReadInputTokens":0,"cacheCreationInputTokens":0}},"total_cost_usd":0.3}`
	sendContextFrame(peer, firstResult, id, first.Submission, steer.Submission)
	firstUsage := nextClaudeUsage(t, ctx, stream)
	require.Equal(t, &agent.TurnUsagePayload{TurnID: first.Submission, TotalTokens: 23, CacheReadTokens: new(int64(6)), CacheWriteTokens: new(int64(3)), Coverage: agent.UsageCoverageMain}, firstUsage.Turn)
	assert.Equal(t, &agent.TotalsPayload{
		Scope: agent.UsageScopeAttachment, Coverage: agent.UsageCoverageNative,
		TotalTokens: new(int64(26)), CacheReadTokens: new(int64(6)), CacheWriteTokens: new(int64(3)), Cost: &agent.UsageCost{Amount: json.Number("0.3"), Currency: "USD"},
	}, firstUsage.Totals)
	assert.Nil(t, firstUsage.Context)
	afterFirst := expectContextSummary(t, peer)
	peer.reply(afterFirst.RequestID, `{"totalTokens":75,"maxTokens":0,"percentage":9}`)
	sample = nextClaudeUsage(t, ctx, stream).Context
	require.NotNil(t, sample)
	assert.Equal(t, new(int64(75)), sample.UsedTokens)
	assert.Nil(t, sample.WindowTokens)
	assert.Nil(t, sample.UsedPercent)
	assert.Nil(t, sample.Model)

	second := submitContextInput(t, ctx, peer, session)
	sendContextFrame(peer, firstResult, id, first.Submission, steer.Submission)
	peer.send(`{"type":"result","subtype":"success","session_id":%q,"uuid":"background","origin":{"kind":"task-notification"},"usage":{"input_tokens":100,"output_tokens":0,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}`, id)
	sendContextFrame(peer, `{"type":"result","subtype":"success","session_id":%q,"result_index":1,"uuid":"second-result",
		"usage":{"input_tokens":2,"output_tokens":1,"cache_read_input_tokens":0,"cache_creation_input_tokens":0},
		"modelUsage":{"main":{"inputTokens":12,"outputTokens":5,"cacheReadInputTokens":6,"cacheCreationInputTokens":3},
		"auxiliary":{"inputTokens":1,"outputTokens":2,"cacheReadInputTokens":0,"cacheCreationInputTokens":0}},"total_cost_usd":0.4}`, id)
	secondUsage := nextClaudeUsage(t, ctx, stream)
	assert.Equal(t, &agent.TurnUsagePayload{TurnID: second.Submission, TotalTokens: 3, CacheReadTokens: new(int64(0)), CacheWriteTokens: new(int64(0)), Coverage: agent.UsageCoverageMain}, secondUsage.Turn)
	require.NotNil(t, secondUsage.Totals)
	assert.Equal(t, new(int64(29)), secondUsage.Totals.TotalTokens)
	assert.Equal(t, json.Number("0.4"), secondUsage.Totals.Cost.Amount)
	afterSecond := expectContextSummary(t, peer)
	peer.reply(afterSecond.RequestID, `{"totalTokens":null}`)
	sample = nextClaudeUsage(t, ctx, stream).Context
	require.NotNil(t, sample)
	assert.Equal(t, agent.ContextUsageUnknown, sample.State)
	assert.Nil(t, sample.UsedTokens)

	submitContextInput(t, ctx, peer, session)
	sendContextFrame(peer, `{"type":"result","subtype":"error_during_execution","session_id":%q,"result_index":2,"is_error":true,
		"usage":{"input_tokens":0,"output_tokens":0,"cache_read_input_tokens":0,"cache_creation_input_tokens":0},"modelUsage":{},"total_cost_usd":0}`, id)
	assert.IsType(t, agent.SessionErrorPayload{}, nextEvent(t, ctx, stream).Payload)
	peer.reply(expectContextSummary(t, peer).RequestID, `{}`)
}

func TestClaudeContextSummaryDropsLateSamplesWithoutBlockingForeground(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	peer, session, stream := openContextPeer(t, ctx)
	initial := expectContextSummary(t, peer)
	id := session.ID()
	submitContextInput(t, ctx, peer, session)
	peer.send(`{"type":"system","subtype":"session_state_changed","session_id":%q,"state":"running"}`, id)
	assert.IsType(t, agent.StateUpdatePayload{}, nextEvent(t, ctx, stream).Payload)
	peer.send(`{"type":"system","subtype":"compact_boundary","session_id":%q}`, id)
	peer.reply(initial.RequestID, `{"totalTokens":999}`)
	assert.IsType(t, agent.NativeEventPayload{}, nextNativeReason(t, ctx, stream, agent.NativeEventUnsupported).Payload)
	assert.Equal(t, agent.ContextUsageUnknown, nextClaudeUsage(t, ctx, stream).Context.State)
	compacted := expectContextSummary(t, peer)

	modelChanged := make(chan error, 1)
	go func() {
		_, err := session.(agent.ConfigController).SetConfig(ctx, agent.ConfigChange{ID: agent.ConfigModel, Value: "unknown-model"})
		modelChanged <- err
	}()
	setModel := peer.expectControl("set_model")
	peer.reply(compacted.RequestID, `{"totalTokens":998,"model":"previous"}`)
	peer.reply(setModel.RequestID, `{}`)
	require.NoError(t, <-modelChanged)
	assert.Equal(t, agent.ContextUsageUnknown, nextClaudeUsage(t, ctx, stream).Context.State)
	timedOut := expectContextSummary(t, peer)

	interrupted := make(chan error, 1)
	go func() {
		_, err := session.Interrupt(ctx, agent.InterruptOptions{})
		interrupted <- err
	}()
	peer.reply(peer.expectControl("interrupt").RequestID, `{}`)
	require.NoError(t, <-interrupted)
	sendContextFrame(peer, `{"type":"result","subtype":"success","session_id":%q,"terminal_reason":"aborted_tools",
		"usage":{"input_tokens":0,"output_tokens":0,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}`, id)
	peer.send(`{"type":"system","subtype":"session_state_changed","session_id":%q,"state":"idle"}`, id)
	assert.IsType(t, agent.StateUpdatePayload{}, nextEvent(t, ctx, stream).Payload)
	refreshed := expectContextSummary(t, peer)
	peer.reply(timedOut.RequestID, `{"totalTokens":997}`)
	peer.reply(refreshed.RequestID, `{"totalTokens":0,"maxTokens":100,"percentage":0,"model":"unknown-model"}`)
	sample := nextClaudeUsage(t, ctx, stream).Context
	require.NotNil(t, sample)
	assert.Equal(t, agent.ContextUsageAvailable, sample.State)
	assert.Equal(t, new(int64(0)), sample.UsedTokens)
	assert.Equal(t, new(float64(0)), sample.UsedPercent)
	assert.Equal(t, new("unknown-model"), sample.Model)
}

func TestClaudeContextSummaryOnResumeKeepsPartialCumulativeEvidence(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cwd, configDir := t.TempDir(), newResumeConfigDir(t)
	versionPeer := newClaudeResumePeer(t, claudeResumePeerScenario{CWD: cwd})
	config := agentclaude.Config{
		Launch: &agentclaude.LaunchOptions{Executable: versionPeer.CLIPath, Env: processenv.Complete(withClaudeConfigDir(versionPeer.Env, configDir))},
	}
	history := strings.NewReplacer("SID", claudeResumePeerSessionID, `"CWD"`, jsonString(t, cwd)).Replace(retainedRoot + "\n")
	writeResumeSource(t, configDir, resumeProjectKey(t, cwd), claudeResumePeerSessionID, history)
	peer := newDynamicToolsPeer(t, ctx)
	core := dynamicToolsCore(t, ctx, config, "resume", peer)
	open := attachDynamicTools(ctx, core, "resume", dynamicReadOptions(cwd, func(context.Context, json.RawMessage) (string, error) {
		return "", nil
	}))
	peer.start("resume", cwd)
	peer.send(`{"type":"system","subtype":"init","session_id":%q,"cwd":%q,"claude_code_version":"2.1.293"}`, claudeResumePeerSessionID, cwd)
	session := finishDynamicAttachment(t, ctx, open)
	stream, err := session.Events()
	require.NoError(t, err)
	requireStartupForwardingGap(t, ctx, stream)
	peer.reply(expectContextSummary(t, peer).RequestID, `{"totalTokens":8}`)
	require.Equal(t, new(int64(8)), nextClaudeUsage(t, ctx, stream).Context.UsedTokens)

	submitContextInput(t, ctx, peer, session)
	peer.send(`{"type":"result","subtype":"success","session_id":%q,"total_cost_usd":0.5,"modelUsage":{"main":{"inputTokens":null}}}`, session.ID())
	usage := nextClaudeUsage(t, ctx, stream)
	assert.Nil(t, usage.Turn)
	assert.Equal(t, &agent.TotalsPayload{
		Scope: agent.UsageScopeSession, Coverage: agent.UsageCoverageNative,
		Cost: &agent.UsageCost{Currency: "USD", Amount: json.Number("0.5")},
	}, usage.Totals)
	peer.reply(expectContextSummary(t, peer).RequestID, `{}`)
}

func openContextPeer(t *testing.T, ctx context.Context) (*dynamicToolsPeer, agent.Session, agent.EventStream) {
	t.Helper()
	return openConfiguredContextPeer(t, ctx, false, agentclaude.Config{})
}

func openContextPeerWithNativeOption(t *testing.T, ctx context.Context, disableNative bool) (*dynamicToolsPeer, agent.Session, agent.EventStream) {
	t.Helper()
	return openConfiguredContextPeer(t, ctx, disableNative, agentclaude.Config{})
}

func openConfiguredContextPeer(t *testing.T, ctx context.Context, disableNative bool, config agentclaude.Config) (*dynamicToolsPeer, agent.Session, agent.EventStream) {
	t.Helper()
	peer := newDynamicToolsPeer(t, ctx)
	session, stream := openContextSession(t, ctx, peer, disableNative, config)
	return peer, session, stream
}

func openContextSession(t *testing.T, ctx context.Context, peer *dynamicToolsPeer, disableNative bool, config agentclaude.Config) (agent.Session, agent.EventStream) {
	t.Helper()
	cwd := t.TempDir()
	core := agentclaude.NewWithStream(config, func(context.Context, claude.SessionOptions) (agentclaude.TestStreamOpen, error) {
		return agentclaude.TestStreamOpen{Transport: peer.transport}, nil
	})
	agentclaude.SetSessionIDGeneratorForTest(core, nil)
	_, err := core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })
	open := attachDynamicTools(ctx, core, "claim", agent.OpenOptions{Cwd: cwd, DisableNativeEvents: disableNative})
	peer.reply(peer.expectControl("initialize").RequestID, `{"current_permission_mode":"bypassPermissions"}`)
	claim := peer.expectControl("claim_session")
	peer.reply(claim.RequestID, `{"status":"ok","session_id":"`+claudeResumePeerSessionID+`","cwd":`+jsonString(t, cwd)+`}`)
	peer.confirmPermissions()
	session := finishDynamicAttachment(t, ctx, open)
	assert.Equal(t, claudeResumePeerSessionID, session.ID())
	stream, err := session.Events()
	require.NoError(t, err)
	requireStartupForwardingGap(t, ctx, stream)
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		_ = session.Close(cleanup)
		for {
			if _, err := stream.Next(cleanup); err != nil {
				return
			}
		}
	})
	return session, stream
}

func expectContextSummary(t *testing.T, peer *dynamicToolsPeer) dynamicPeerFrame {
	t.Helper()
	request := peer.expectControl("get_context_usage")
	assert.JSONEq(t, `{"subtype":"get_context_usage","detail":"summary"}`, string(request.Request))
	return request
}

func sendContextFrame(peer *dynamicToolsPeer, format string, args ...any) {
	peer.send(strings.ReplaceAll(format, "\n", ""), args...)
}

func submitContextInput(t *testing.T, ctx context.Context, peer *dynamicToolsPeer, session agent.Session) agent.InputReceipt {
	t.Helper()
	type submitted struct {
		receipt agent.InputReceipt
		err     error
	}
	done := make(chan submitted, 1)
	go func() {
		receipt, err := session.StartOrSteer(ctx, claudeTextInput("foreground"))
		done <- submitted{receipt, err}
	}()
	peer.expectFrame("user")
	result := <-done
	require.NoError(t, result.err)
	require.NotEmpty(t, result.receipt.Submission)
	return result.receipt
}

func nextClaudeUsage(t *testing.T, ctx context.Context, stream agent.EventStream) agent.UsageUpdatePayload {
	t.Helper()
	event := nextEvent(t, ctx, stream)
	payload, ok := event.Payload.(agent.UsageUpdatePayload)
	require.True(t, ok, "expected usage, got %s (%+v)", event.Type(), event.Payload)
	return payload
}
