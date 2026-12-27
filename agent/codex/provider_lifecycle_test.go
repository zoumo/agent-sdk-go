package agentcodex_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentcodex "github.com/zoumo/agent-sdk-go/agent/codex"
	"github.com/zoumo/agent-sdk-go/client/codex"
	codextypes "github.com/zoumo/agent-sdk-go/client/codex/types"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/codexstream"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/mocktest"
	"github.com/zoumo/agent-sdk-go/processenv"
)

var mockCodexInit = []string{
	`>{"id":91,"method":"initialize","params":{"capabilities":{"experimentalApi":true},"clientInfo":{"name":"agent-codex-test","version":"1"}}}`,
	`<{"id":91,"result":{"userAgent":"synthetic","codexHome":"/synthetic","platformFamily":"unix","platformOs":"linux"}}`,
	`>{"method":"initialized"}`,
}

func TestProviderStartOwnsOneConnectionAndStopIsTerminal(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	peerSession := prepareCodexPeer(t, mockCodexInit...)
	provider := newTestProvider(t, peerSession)
	t.Cleanup(func() { assert.NoError(t, provider.Stop(context.Background())) })

	capabilities, err := provider.Start(ctx)
	require.NoError(t, err)
	process, ok := provider.LocalProcess()
	require.False(t, ok)
	require.Nil(t, process)
	assert.True(t, capabilities.Supports(agent.CapabilityPromptImage))
	assert.True(t, capabilities.Supports(agent.CapabilityPromptAudio))
	assert.True(t, capabilities.Supports(agent.CapabilityPromptResourceLink))
	assert.False(t, capabilities.Supports(agent.CapabilityPromptResource))
	assert.True(t, capabilities.Supports(agent.CapabilityPermissionApprovalRequest))
	assert.True(t, capabilities.Supports(agent.CapabilityElicitationForm))
	assert.True(t, capabilities.Supports(agent.CapabilityElicitationURL))
	assert.True(t, capabilities.Supports(agent.CapabilityToolElicitation))
	assert.True(t, capabilities.Supports(agent.CapabilityToolRestrictLocal))
	assert.True(t, capabilities.Supports(agent.CapabilityInjectEnvShell))
	assert.False(t, capabilities.Supports(agent.CapabilityInjectEnvProcess))
	assert.True(t, capabilities.Supports(agent.CapabilityTracePrompt))
	assert.False(t, capabilities.Supports(agent.CapabilityWorkspaceAdditionalDirs))
	assert.True(t, capabilities.Supports(agent.CapabilityPermissionPresetFullAccess))
	assert.True(t, capabilities.Supports(agent.CapabilityPermissionPresetManualReview))
	assert.True(t, capabilities.Supports(agent.CapabilityPermissionPresetAutoReview))

	repeated, err := provider.Start(ctx)
	require.NoError(t, err)
	assert.Equal(t, capabilities, repeated)

	client, err := provider.NativeClient()
	require.NoError(t, err)
	require.NotNil(t, client)
	same, err := provider.NativeClient()
	require.NoError(t, err)
	assert.Same(t, client, same)

	require.NoError(t, provider.Stop(ctx))
	_, err = provider.NativeClient()
	require.Error(t, err)
	assert.Equal(t, agent.ErrorClosed, agent.CodeOf(err))
	require.NoError(t, provider.Stop(ctx))
	_, err = provider.Start(ctx)
	require.Error(t, err)
	assert.Equal(t, agent.ErrorClosed, agent.CodeOf(err))
}

func TestProviderOpenHasOneEventStreamAndCloseKeepsProviderHealthy(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	frames := append([]string(nil), mockCodexInit...)
	frames = append(frames,
		`>{"id":92,"method":"thread/start","params":{"cwd":"/synthetic"}}`,
		`<{"id":92,"result":`+codexThreadStartResult("root-a")+`}`,
		`>{"id":93,"method":"thread/unsubscribe","params":{"threadId":"root-a"}}`,
		`<{"id":93,"result":{"status":"unsubscribed"}}`,
	)
	peerSession := prepareCodexPeer(t, frames...)
	// Finishing the session script must leave the shared peer alive until Core.Stop.
	provider := newTestProviderWithWrappers(t, peerSession, testCodexInitialize(true), testStreamWrappers{keepInputOpen: true})
	t.Cleanup(func() { assert.NoError(t, provider.Stop(context.Background())) })

	_, err := provider.Start(ctx)
	require.NoError(t, err)
	session, err := provider.Open(ctx, agent.OpenOptions{Cwd: "/synthetic"})
	require.NoError(t, err)
	closeSessionOnCleanup(t, session)
	assert.Equal(t, "root-a", session.ID())
	assert.True(t, session.Capabilities().Supports(agent.CapabilityPromptImage))
	assert.True(t, session.Capabilities().Supports(agent.CapabilityPermissionApprovalRequest))
	assert.True(t, session.Capabilities().Supports(agent.CapabilityElicitationForm))
	assert.True(t, session.Capabilities().Supports(agent.CapabilityToolElicitation))
	assert.Equal(t, agent.EffectiveTools{Elicitation: true}, session.EffectiveTools())

	stream, err := session.Events()
	require.NoError(t, err)
	require.NotNil(t, stream)
	_, err = session.Events()
	require.Error(t, err)
	assert.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(err))

	require.NoError(t, session.Close(ctx))
	_ = session.Wait(ctx)
	require.NoError(t, ctx.Err())
	assert.NoError(t, session.Wait(ctx))
	_, err = stream.Next(ctx)
	require.ErrorIs(t, err, io.EOF)
	require.NoError(t, session.Close(ctx))
	_, err = session.Events()
	require.Error(t, err)
	assert.Equal(t, agent.ErrorClosed, agent.CodeOf(err))

	client, err := provider.NativeClient()
	require.NoError(t, err)
	require.NotNil(t, client)
	require.NoError(t, provider.Stop(ctx))
}

func TestProviderStopRejectsOpenSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	frames := append([]string(nil), mockCodexInit...)
	frames = append(frames,
		`>{"id":92,"method":"thread/start","params":{"cwd":"/synthetic"}}`,
		`<{"id":92,"result":`+codexThreadStartResult("root-a")+`}`,
		`>{"id":93,"method":"thread/unsubscribe","params":{"threadId":"root-a"}}`,
		`<{"id":93,"result":{"status":"unsubscribed"}}`,
	)
	peerSession := prepareCodexPeer(t, frames...)
	provider := newTestProvider(t, peerSession)
	t.Cleanup(func() { assert.NoError(t, provider.Stop(context.Background())) })

	_, err := provider.Start(ctx)
	require.NoError(t, err)
	session, err := provider.Open(ctx, agent.OpenOptions{Cwd: "/synthetic"})
	require.NoError(t, err)
	closeSessionOnCleanup(t, session)
	err = provider.Stop(ctx)
	require.Error(t, err)
	assert.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(err))
	require.NoError(t, session.Close(ctx))
	require.NoError(t, provider.Stop(ctx))
}

func TestNaturalTerminationReleasesProviderLeaseAndKeepsEventsDrainable(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	frames := append([]string(nil), mockCodexInit...)
	frames = append(frames,
		`>{"id":92,"method":"thread/start","params":{"cwd":"/synthetic"}}`,
		`<{"id":92,"result":`+codexThreadStartResult("root-a")+`}`,
		`<{"method":"item/agentMessage/delta","params":{"threadId":"root-a","turnId":"turn-a","itemId":"item-a","delta":"kept"}}`,
		`<{"method":"item/agentMessage/delta","params":{"threadId":"root-a","turnId":"turn-a","itemId":"item-a"}}`,
		`>{"id":93,"method":"thread/unsubscribe","params":{"threadId":"root-a"}}`,
		`<{"id":93,"result":{"status":"unsubscribed"}}`,
	)
	peerSession := prepareCodexPeer(t, frames...)
	provider := newTestProvider(t, peerSession)

	_, err := provider.Start(ctx)
	require.NoError(t, err)
	session, err := provider.Open(ctx, agent.OpenOptions{Cwd: "/synthetic"})
	require.NoError(t, err)
	_ = session.Wait(ctx)
	require.NoError(t, ctx.Err())

	require.NoError(t, provider.Stop(ctx))
	stream, err := session.Events()
	require.NoError(t, err)
	event, err := stream.Next(ctx)
	require.NoError(t, err)
	assert.Equal(t, agent.EventAgentMessageChunk, event.Type())
	source := nextEvent(t, ctx, stream)
	require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventUnsupported}, source.Payload)
	require.NotNil(t, source.Native)
	_, err = stream.Next(ctx)
	require.Error(t, err)
	assert.Equal(t, agent.ErrorUnavailable, agent.CodeOf(err))
	assert.Same(t, session.Wait(ctx), err)

	require.NoError(t, session.Close(ctx))
}

func codexThreadStartResult(threadID string) string {
	return codexPermissionResult(threadID, "never", "user", "dangerFullAccess")
}

func codexPermissionResult(threadID, approvalPolicy, reviewer, sandbox string) string {
	return `{
		"thread": {
			"id": "` + threadID + `",
			"sessionId": "synthetic",
			"cliVersion": "0.162.1",
			"createdAt": 1,
			"updatedAt": 1,
			"cwd": "/synthetic",
			"ephemeral": false,
			"modelProvider": "synthetic",
			"preview": "",
			"projectId": null,
			"source": "appServer",
			"status": {"type": "idle"},
			"turns": []
		},
		"approvalPolicy": "` + approvalPolicy + `",
		"approvalsReviewer": "` + reviewer + `",
		"cwd": "/synthetic",
		"model": "synthetic",
		"modelProvider": "synthetic",
		"sandbox": {"type": "` + sandbox + `"}
	}`
}

func newTestProvider(t *testing.T, peerSession *mocktest.Session) *agentcodex.Core {
	return newTestProviderWithExperimentalAPI(t, peerSession, true)
}

func newTestProviderWithExperimentalAPI(
	t *testing.T,
	peerSession *mocktest.Session,
	enabled bool,
) *agentcodex.Core {
	t.Helper()
	return newTestProviderWithInitialize(t, peerSession, testCodexInitialize(enabled))
}

func testCodexInitialize(experimental bool) codextypes.InitializeParams {
	return codextypes.InitializeParams{
		ClientInfo: codextypes.ClientInfo{Name: "agent-codex-test", Version: "1"},
		Capabilities: codextypes.Some(codextypes.InitializeCapabilities{
			ExperimentalAPI: codextypes.Some(experimental),
		}),
	}
}

func newTestProviderWithInitialize(
	t *testing.T,
	peerSession *mocktest.Session,
	initialize codextypes.InitializeParams,
) *agentcodex.Core {
	t.Helper()
	return newTestProviderWithWrappers(
		t,
		peerSession,
		initialize,
		testStreamWrappers{},
	)
}

type testStreamWrappers struct {
	keepInputOpen bool
	reader        func(io.ReadCloser) io.ReadCloser
	writer        func(io.WriteCloser) io.WriteCloser
	tracer        agent.Tracer
	configure     func(*agentcodex.Config)
}

func newTestProviderWithWrappers(
	t *testing.T,
	peerSession *mocktest.Session,
	initialize codextypes.InitializeParams,
	wrappers testStreamWrappers,
) *agentcodex.Core {
	t.Helper()
	runCtx, cancelRun := context.WithTimeout(
		context.WithoutCancel(t.Context()),
		30*time.Second,
	)
	// This is an embedded synthetic fixture, not a native agent process.
	args := []string{"app-server", "--listen", "stdio://"}
	run, err := peerSession.NewRun(runCtx, mocktest.RunOptions{NativeArgs: args})
	require.NoError(t, err)
	require.Equal(t, args, run.Start.NativeArgs)
	reader, writer := run.Reader, run.Writer
	if wrappers.reader != nil {
		reader = wrappers.reader(reader)
	}
	if wrappers.writer != nil {
		writer = wrappers.writer(writer)
	}
	var completion <-chan error
	config := agentcodex.Config{
		Launch:     &agentcodex.LaunchOptions{Env: processenv.Complete(run.Environment()), Dir: run.Start.ProtocolCwd},
		Initialize: initialize,
		Tracer:     wrappers.tracer,
	}
	if wrappers.configure != nil {
		wrappers.configure(&config)
	}
	provider := codexstream.NewCore(config, codexstream.Transport{
		Reader: reader,
		Writer: writer,
		Stderr: run.Stderr,
		Wait:   run.WaitError,
	}, func(client *codex.Client) {
		if !wrappers.keepInputOpen {
			completion = run.CloseInputWhenComplete(client.CloseInput)
		}
	})
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = provider.Stop(stopCtx)
		_ = run.CloseSDK()
		waitCtx, stopWait := context.WithTimeout(context.Background(), 5*time.Second)
		defer stopWait()
		_, _ = run.Wait(waitCtx)
		if completion != nil {
			select {
			case err := <-completion:
				if err != nil {
					assert.ErrorIs(t, err, codex.ErrInputClosed, "provider Stop may close input before the watcher")
				}
			case <-waitCtx.Done():
				t.Error("input completion watcher did not finish")
			}
		}
		cancelRun()
	})
	return provider
}

func prepareCodexPeer(t *testing.T, frames ...string) *mocktest.Session {
	t.Helper()
	return prepareCodexPeerWithStatus(t, "passed", frames...)
}

func prepareCodexPeerWithStatus(
	t *testing.T,
	wantStatus string,
	frames ...string,
) *mocktest.Session {
	t.Helper()
	return prepareCodexPeerWithFrameDelays(t, wantStatus, nil, frames...)
}

func prepareCodexPeerWithFrameDelays(
	t *testing.T,
	wantStatus string,
	delays map[int]time.Duration,
	frames ...string,
) *mocktest.Session {
	t.Helper()
	withDefaults := make([]string, len(frames))
	for index, frame := range frames {
		withDefaults[index] = expectDefaultCodexPermissions(t, frame)
	}
	return prepareCodexPeerWithConfiguredFeature(t, wantStatus, delays, withDefaults...)
}

// expectDefaultCodexPermissions adds the fixed unified defaults to fixtures
// for tests that exercise other session settings. The peer still compares all
// arguments. Permission-specific tests supply their complete wire frames.
func expectDefaultCodexPermissions(t *testing.T, frame string) string {
	t.Helper()
	if frame[0] != '>' {
		return frame
	}
	var request map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(frame[1:]), &request))
	switch string(request["method"]) {
	case `"thread/start"`, `"thread/resume"`:
		request["params"] = withDefaultCodexPermissionParams(t, request["params"])
		data, err := json.Marshal(request)
		require.NoError(t, err)
		return ">" + string(data)
	default:
		return frame
	}
}

func withDefaultCodexPermissionParams(t *testing.T, data json.RawMessage) json.RawMessage {
	t.Helper()
	var params map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data, &params))
	for field, value := range map[string]json.RawMessage{
		"approvalPolicy": json.RawMessage(`"never"`),
		"sandbox":        json.RawMessage(`"danger-full-access"`),
	} {
		require.NotContains(t, params, field)
		params[field] = value
	}
	expected, err := json.Marshal(params)
	require.NoError(t, err)
	return expected
}

func resumeReadFrames(id int, threadID string) []string {
	return []string{
		fmt.Sprintf(`>{"id":%d,"method":"thread/read","params":{"threadId":%q,"includeTurns":false}}`, id, threadID),
		fmt.Sprintf(`<{"id":%d,"result":{"thread":%s}}`, id, codexThread(threadID, "")),
	}
}

// Most synthetic scenarios focus on settings other than the feature default.
// Give those peers an explicit native value and keep strict matching of the
// thread requests they already describe.
func prepareCodexPeerWithConfiguredFeature(
	t *testing.T,
	wantStatus string,
	delays map[int]time.Duration,
	frames ...string,
) *mocktest.Session {
	t.Helper()
	expanded := make([]string, 0, len(frames))
	expandedDelays := make(map[int]time.Duration, len(delays))
	var previousMethod string
	for index, frame := range frames {
		if frame[0] == '>' {
			var request struct {
				Method string
				Params struct{ Cwd, ThreadID string }
			}
			require.NoError(t, json.Unmarshal([]byte(frame[1:]), &request))
			if request.Method == "thread/resume" && previousMethod != "thread/read" && previousMethod != "thread/unarchive" {
				expanded = append(expanded, resumeReadFrames(20000+index, request.Params.ThreadID)...)
			}
			previousMethod = request.Method
			if request.Method == "thread/start" || request.Method == "thread/resume" {
				id := 10000 + index
				expanded = append(expanded,
					fmt.Sprintf(`>{"id":%d,"method":"config/read","params":{"cwd":%q}}`, id, request.Params.Cwd),
					fmt.Sprintf(`<{"id":%d,"result":%s}`, id, configuredCodexFeature),
				)
			}
		}
		if delay := delays[index]; delay != 0 {
			expandedDelays[len(expanded)] = delay
		}
		expanded = append(expanded, frame)
	}
	return prepareCodexPeerWithExactFrames(t, wantStatus, expandedDelays, expanded...)
}

const configuredCodexFeature = `{"config":{"features":{"multi_agent_v2":false}},"origins":{}}`

func prepareCodexPeerWithExactFrames(
	t *testing.T,
	wantStatus string,
	delays map[int]time.Duration,
	frames ...string,
) *mocktest.Session {
	t.Helper()
	scenario := make([]map[string]any, 0, len(frames))
	for index, frame := range frames {
		direction, data := frame[:1], frame[1:]
		item := map[string]any{
			"ordinal":   index + 1,
			"epoch":     1,
			"channel":   "protocol",
			"direction": "s2c",
		}
		if direction == ">" {
			item["direction"] = "c2s"
		}
		if direction == "!" {
			item["disconnect"] = true
		} else {
			item["wire"] = json.RawMessage(data)
		}
		if delay := delays[index]; delay > 0 {
			item["delayMs"] = delay.Milliseconds()
		}
		scenario = append(scenario, item)
	}
	data, err := json.Marshal(map[string]any{
		"version":    1,
		"provenance": "synthetic",
		"frames":     scenario,
	})
	require.NoError(t, err)
	peerSession, err := mocktest.Prepare(t.TempDir(), "codex", data, mocktest.Options{})
	require.NoError(t, err)
	t.Cleanup(func() {
		report, reportErr := peerSession.Report()
		require.NoError(t, reportErr)
		require.NotNil(t, report)
		assert.Equal(t, wantStatus, report.Status)
		require.NoError(t, peerSession.Close())
	})
	return peerSession
}

func closeSessionOnCleanup(t *testing.T, session agent.Session) {
	t.Helper()
	t.Cleanup(func() {
		assert.NoError(t, session.Close(context.Background()))
	})
}
