package agentclaude_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentclaude "github.com/zoumo/agent-sdk-go/agent/claude"
	"github.com/zoumo/agent-sdk-go/client/claude"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/mocktest"
	"github.com/zoumo/agent-sdk-go/processenv"
)

var mockClaudeInit = []string{
	`>{"type":"control_request","request_id":"init","request":{"subtype":"initialize","hooks":null,"forwardSubagentText":true}}`,
	`<{"type":"control_response","response":{"subtype":"success","request_id":"init","response":{"current_permission_mode":"bypassPermissions","mcp_servers_applied":true}}}`,
	`>{"type":"control_request","request_id":"startup_settings","request":{"subtype":"get_settings"}}`,
	`<{"type":"control_response","response":{"subtype":"success","request_id":"startup_settings","response":` + mockClaudeStartupSettings + `}}`,
}

const mockClaudeStartupSettings = `{"effective":{"sandbox":{"enabled":false}}}`

var claudePeerSessionIDs sync.Map

func TestOpenConfirmsInitAndCloseKeepsProviderHealthy(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cwd := t.TempDir()
	frames := append([]string(nil), mockClaudeInit...)
	frames = append(frames,
		`<{"type":"system","subtype":"init","session_id":"native-open","cwd":`+
			jsonString(t, cwd)+`,"claude_code_version":"2.1.293","future":{"precise":9007199254740993}}`,
	)
	peerSession := prepareClaudePeer(t, "passed", frames...)
	provider := newTestClaudeProvider(t, peerSession)
	t.Cleanup(func() { assert.NoError(t, provider.Stop(context.Background())) })

	_, err := provider.Start(ctx)
	require.NoError(t, err)
	session, err := provider.Open(ctx, agent.OpenOptions{Cwd: cwd})
	require.NoError(t, err)
	closeSessionOnCleanup(t, session)
	assert.Equal(t, "native-open", session.ID())
	assert.True(t, session.Capabilities().Supports(agent.CapabilityPromptImage))
	assert.True(t, session.Capabilities().Supports(agent.CapabilityPermissionApprovalRequest))
	assert.True(t, session.Capabilities().Supports(agent.CapabilityElicitationForm))
	assert.Equal(t, agent.EffectiveTools{Elicitation: true}, session.EffectiveTools())
	owner, ok := session.(agent.LocalProcessOwner)
	require.True(t, ok)
	process, local := owner.LocalProcess()
	require.False(t, local)
	require.Nil(t, process)

	stream, err := session.Events()
	require.NoError(t, err)
	_, err = session.Events()
	require.Error(t, err)
	assert.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(err))

	err = provider.Stop(ctx)
	require.Error(t, err)
	assert.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(err))

	require.NoError(t, session.Close(ctx))
	_ = session.Wait(ctx)
	require.NoError(t, ctx.Err())
	assert.NoError(t, session.Wait(ctx))
	_, err = nextBusiness(ctx, stream)
	require.ErrorIs(t, err, io.EOF)
	require.NoError(t, session.Close(ctx))

	repeated, err := provider.Start(ctx)
	require.NoError(t, err)
	assert.True(t, repeated.Supports(agent.CapabilityPromptImage))
	require.NoError(t, provider.Stop(ctx))
}

func TestClosingOneSessionKeepsOtherSessionAndProviderHealthy(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cwd := t.TempDir()
	firstFrames := append([]string(nil), mockClaudeInit...)
	firstFrames = append(firstFrames,
		`<{"type":"system","subtype":"init","session_id":"native-first","cwd":`+
			jsonString(t, cwd)+`,"claude_code_version":"2.1.293"}`,
		`<{"type":"assistant","session_id":"native-first","message":{"id":"first-message","content":[{"type":"text","text":"first","apiBlockIndex":0}]}}`,
	)
	secondFrames := append([]string(nil), mockClaudeInit...)
	secondFrames = append(secondFrames,
		`<{"type":"system","subtype":"init","session_id":"native-second","cwd":`+
			jsonString(t, cwd)+`,"claude_code_version":"2.1.293"}`,
		`<{"type":"assistant","session_id":"native-second","message":{"id":"second-message","content":[{"type":"text","text":"second","apiBlockIndex":0}]}}`,
	)
	firstPeer := prepareClaudePeer(t, "passed", firstFrames...)
	secondPeer := prepareClaudePeer(t, "passed", secondFrames...)
	provider := newTestClaudeProviderSequence(t, firstPeer, secondPeer)
	t.Cleanup(func() { assert.NoError(t, provider.Stop(context.Background())) })

	_, err := provider.Start(ctx)
	require.NoError(t, err)
	first, err := provider.Open(ctx, agent.OpenOptions{Cwd: cwd})
	require.NoError(t, err)
	second, err := provider.Open(ctx, agent.OpenOptions{Cwd: cwd})
	require.NoError(t, err)
	closeSessionOnCleanup(t, second)
	assert.Equal(t, "native-first", first.ID())
	assert.Equal(t, "native-second", second.ID())

	stream, err := second.Events()
	require.NoError(t, err)
	require.NoError(t, first.Close(ctx))
	probe, cancelProbe := context.WithCancel(t.Context())
	cancelProbe()
	require.ErrorIs(t, second.Wait(probe), context.Canceled)

	event, err := nextBusiness(ctx, stream)
	require.NoError(t, err)
	assert.Equal(t, agent.EventAgentMessage, event.Type())
	assert.Equal(t, "second-message:0", event.ItemID)

	stopErr := provider.Stop(ctx)
	require.Error(t, stopErr)
	assert.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(stopErr))
	require.NoError(t, second.Close(ctx))
}

func TestOpenReturnsAssignedIdentityWithoutSystemInit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cwd := t.TempDir()
	peerSession := prepareClaudePeerWithReplayTimeout(
		t,
		"passed",
		30*time.Second,
		mockClaudeInit...,
	)
	provider := newTestClaudeProviderWithConfig(t, agentclaude.Config{
		InitializeTimeout: 10 * time.Second,
	}, peerSession)
	t.Cleanup(func() { assert.NoError(t, provider.Stop(context.Background())) })

	_, err := provider.Start(ctx)
	require.NoError(t, err)
	session, err := provider.Open(ctx, agent.OpenOptions{Cwd: cwd})
	require.NoError(t, err)
	assert.NotEmpty(t, session.ID())
	require.NoError(t, session.Close(ctx))
}

func newTestClaudeProvider(
	t *testing.T,
	peerSession *mocktest.Session,
) *agentclaude.Core {
	t.Helper()
	return newTestClaudeProviderWithConfig(t, agentclaude.Config{}, peerSession)
}

func newTestClaudeProviderWithConfig(
	t *testing.T,
	config agentclaude.Config,
	peers ...*mocktest.Session,
) *agentclaude.Core {
	t.Helper()
	return newTestClaudeProviderWithObserver(t, config, nil, peers...)
}

func newTestClaudeProviderWithObserver(
	t *testing.T,
	config agentclaude.Config,
	observe func(claude.SessionOptions),
	peers ...*mocktest.Session,
) *agentclaude.Core {
	t.Helper()
	return newTestClaudeProviderWithStreamHook(t, config, observe, nil, peers...)
}

type claudeTestStreamHook func(claude.StreamTransport) claude.StreamTransport

type claudeTestStreamOptions struct {
	transport       claudeTestStreamHook
	closeInputAfter <-chan struct{}
}

func newTestClaudeProviderWithStreamHook(
	t *testing.T,
	config agentclaude.Config,
	observe func(claude.SessionOptions),
	hook claudeTestStreamHook,
	peers ...*mocktest.Session,
) *agentclaude.Core {
	t.Helper()
	streamOpts := claudeTestStreamOptions{transport: hook}
	return newTestClaudeProviderWithStreamOptions(t, config, observe, streamOpts, peers...)
}

func newTestClaudeProviderWithStreamOptions(
	t *testing.T,
	config agentclaude.Config,
	observe func(claude.SessionOptions),
	streamOpts claudeTestStreamOptions,
	peers ...*mocktest.Session,
) *agentclaude.Core {
	t.Helper()
	config.DisableContextSampling = true
	var mu sync.Mutex
	next := 0
	provider := agentclaude.NewWithStream(config, func(ctx context.Context, options claude.SessionOptions) (agentclaude.TestStreamOpen, error) {
		mu.Lock()
		if observe != nil {
			observe(options)
		}
		if next >= len(peers) {
			mu.Unlock()
			return agentclaude.TestStreamOpen{}, errors.New("unexpected Claude session")
		}
		peer := peers[next]
		next++
		mu.Unlock()
		runCtx, cancelRun := context.WithTimeout(
			context.WithoutCancel(ctx),
			30*time.Second,
		)
		args, err := agentclaude.TestifyNativeArgs(options)
		if err != nil {
			cancelRun()
			return agentclaude.TestStreamOpen{}, err
		}
		run, err := peer.NewRun(runCtx, mocktest.RunOptions{NativeArgs: args})
		if err != nil {
			cancelRun()
			return agentclaude.TestStreamOpen{}, err
		}
		// Register run cleanup before SDK construction, including initialize failures.
		t.Cleanup(func() {
			_ = run.CloseSDK()
			waitCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = run.Wait(waitCtx)
			cancelRun()
		})
		requestedWorkspace := options.WorkDir
		options.WorkDir, options.Env = run.Start.Workspace, processenv.Complete(run.Environment())
		actualArgs, err := agentclaude.TestifyNativeArgs(options)
		if err != nil || !slices.Equal(actualArgs, run.Start.NativeArgs) {
			_ = run.Abort()
			cancelRun()
			return agentclaude.TestStreamOpen{}, errors.New("execution native arguments differ from SDK options")
		}
		transport := claude.StreamTransport{
			Reader: run.Reader,
			Writer: run.Writer,
			Stderr: run.Stderr,
			Wait:   run.WaitError,
		}
		if streamOpts.transport != nil {
			transport = streamOpts.transport(transport)
		}
		return agentclaude.TestStreamOpen{
			Transport: transport,
			Workspace: requestedWorkspace,
			Env:       run.Environment(),
			Started: func(session *claude.Session) {
				// Some tests still need a live session after the last replay frame.
				completion := run.CloseInputWhenComplete(func() error {
					if streamOpts.closeInputAfter != nil {
						select {
						case <-streamOpts.closeInputAfter:
						case <-runCtx.Done():
							return runCtx.Err()
						}
					}
					return session.CloseInput()
				})
				t.Cleanup(func() {
					_ = session.Close()
					select {
					case err := <-completion:
						if err != nil {
							assert.ErrorIs(t, err, claude.ErrInputClosed, "session Close may precede the watcher")
						}
					case <-time.After(5 * time.Second):
						t.Error("input completion watcher did not finish")
					}
				})
				if options.Initialize == nil ||
					options.Initialize.ForwardSubagentText != nil && *options.Initialize.ForwardSubagentText {
					record, err := session.Receive(ctx)
					if assert.NoError(t, err) && assert.NotNil(t, record.Observation) {
						assert.Equal(t, claude.ReceivedObservation, record.Kind)
						assert.Equal(t, "forwarding-not-confirmed", record.Observation.Reason)
						assert.Equal(t, "initialize-forwardSubagentText-is-a-request", record.Observation.Evidence)
					}
				}
			},
		}, nil
	})
	var submissionCount atomic.Uint64
	agentclaude.SetSubmissionIDGeneratorForTest(provider, func() (string, error) {
		return claudeFixtureSubmissionID(submissionCount.Add(1)), nil
	})
	agentclaude.SetSessionIDGeneratorForTest(provider, func() (string, error) {
		mu.Lock()
		defer mu.Unlock()
		if next < len(peers) {
			if sessionID, ok := claudePeerSessionIDs.Load(peers[next]); ok {
				return sessionID.(string), nil
			}
		}
		return "11111111-1111-4111-8111-111111111111", nil
	})
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = provider.Stop(stopCtx)
	})
	return provider
}

func newTestClaudeProviderSequence(t *testing.T, peers ...*mocktest.Session) *agentclaude.Core {
	t.Helper()
	return newTestClaudeProviderWithConfig(t, agentclaude.Config{}, peers...)
}

func prepareClaudePeer(
	t *testing.T,
	wantStatus string,
	frames ...string,
) *mocktest.Session {
	return prepareClaudePeerWithReplayTimeout(t, wantStatus, 0, frames...)
}

func prepareClaudePeerWithReplayTimeout(
	t *testing.T,
	wantStatus string,
	timeout time.Duration,
	frames ...string,
) *mocktest.Session {
	t.Helper()
	return prepareClaudePeerWithTiming(t, wantStatus, timeout, nil, frames...)
}

func prepareClaudePeerWithTiming(
	t *testing.T,
	wantStatus string,
	timeout time.Duration,
	delays map[int]time.Duration,
	frames ...string,
) *mocktest.Session {
	t.Helper()
	scenario := make([]map[string]any, 0, len(frames))
	for index, frame := range frames {
		direction, data := frame[:1], frame[1:]
		item := map[string]any{"ordinal": index + 1, "channel": "protocol"}
		item["direction"] = map[string]string{
			">": "client",
			"<": "server",
			"!": "disconnect",
		}[direction]
		if direction != "!" {
			item["data"] = json.RawMessage(data)
		}
		if delay := delays[index]; delay > 0 {
			item["delay_ms"] = delay.Milliseconds()
		}
		scenario = append(scenario, item)
	}
	envelope := map[string]any{
		"version":    1,
		"provenance": "synthetic",
		"frames":     scenario,
	}
	if timeout > 0 {
		envelope["timeoutMs"] = timeout.Milliseconds()
	}
	data, err := json.Marshal(envelope)
	require.NoError(t, err)
	peerSession, err := mocktest.Prepare(t.TempDir(), "claude", data, mocktest.Options{})
	require.NoError(t, err)
	for _, frame := range frames {
		if frame[0] != '<' {
			continue
		}
		var identity struct {
			SessionID       string `json:"session_id"`
			ParentToolUseID string `json:"parent_tool_use_id"`
			AgentID         string `json:"agent_id"`
		}
		if json.Unmarshal([]byte(frame[1:]), &identity) == nil && identity.SessionID != "" &&
			identity.ParentToolUseID == "" && identity.AgentID == "" {
			claudePeerSessionIDs.Store(peerSession, identity.SessionID)
			break
		}
	}
	t.Cleanup(func() {
		claudePeerSessionIDs.Delete(peerSession)
		report, reportErr := peerSession.Report()
		require.NoError(t, reportErr)
		require.NotNil(t, report)
		assert.Equalf(t, wantStatus, report.Status, "mock report: %+v", report)
		require.NoError(t, peerSession.Close())
	})
	return peerSession
}

func jsonString(t *testing.T, value string) string {
	t.Helper()
	data, err := json.Marshal(value)
	require.NoError(t, err)
	return string(data)
}

func closeSessionOnCleanup(t *testing.T, session agent.Session) {
	t.Helper()
	t.Cleanup(func() {
		err := session.Close(context.Background())
		assert.NoErrorf(t, err, "native cause: %v", errors.Unwrap(err))
	})
}
