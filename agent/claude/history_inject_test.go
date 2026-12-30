package agentclaude_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentclaude "github.com/zoumo/agent-sdk-go/agent/claude"
	"github.com/zoumo/agent-sdk-go/client/claude"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestClaudeReadinessBeforeInitDistinguishesStartupModesWithoutProbeWrites(t *testing.T) {
	t.Run("await-claim before init is unknown", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		cwd := t.TempDir()
		peer := newClaudeResumePeer(t, claudeResumePeerScenario{
			CWD:         cwd,
			WaitForUser: true,
			Frames: []string{
				`{"type":"system","subtype":"init","session_id":"__SESSION_ID__","cwd":"__CWD__","claude_code_version":"2.1.341"}`,
			},
		})
		provider := agentclaude.New(agentclaude.Config{
			Launch:                 &agentclaude.LaunchOptions{Executable: peer.CLIPath, Env: processenv.Complete(peer.Env)},
			DisableContextSampling: true,
		})
		_, err := provider.Start(ctx)
		require.NoError(t, err)
		t.Cleanup(func() { _ = provider.Stop(context.Background()) })
		session, err := provider.Open(ctx, agent.OpenOptions{Cwd: cwd, DisableNativeEvents: true})
		require.NoError(t, err)
		t.Cleanup(func() { _ = session.Close(context.Background()) })

		_, hasHistory := session.(agent.HistoryInjector)
		assert.False(t, hasHistory, "Claude must not advertise mixed-role batch HistoryInjector")

		rr := session.(agent.InjectReadinessReader)
		info := rr.InjectReadiness()
		assert.Equal(t, agent.InjectReadinessUnknown, info.Status)
		assert.Equal(t, agent.InjectChannelSingle, info.Channel)
		assert.False(t, info.RequiresFirstInputForInit)
		assert.Equal(t, "init_behavior_unknown", info.Reason)

		// Read-only readiness check must not send any user frame or probe.
		assert.Empty(t, readOpenPeerObservation(t, peer.Observation).UserFrames)
		require.NoError(t, session.Close(ctx))
	})

	t.Run("assigned session id before init is not_ready independent", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		cwd := t.TempDir()
		streamOpts, releaseInput := holdClaudeInput()
		defer releaseInput()
		session, _ := openClaudeInteractionSessionWithStreamOptions(t, ctx, cwd, "passed", agent.ToolOptions{}, streamOpts)
		info := session.(agent.InjectReadinessReader).InjectReadiness()
		assert.Equal(t, agent.InjectReadinessNotReady, info.Status)
		assert.Equal(t, agent.InjectChannelSingle, info.Channel)
		assert.False(t, info.RequiresFirstInputForInit)
		assert.Equal(t, "awaiting_init", info.Reason)
		releaseInput()
	})
}

func TestClaudeReadinessSupportedUnsupportedMissingAndIgnoresDisableNativeEvents(t *testing.T) {
	t.Run("supported ignores DisableNativeEvents", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		cwd := t.TempDir()
		peerSession := prepareClaudePeer(t, "passed", append(append([]string(nil), mockClaudeInit...),
			claudeSessionInitFrame(t, "native-disable-echo", cwd),
			claudeInjectFrame(t, "context"),
		)...)
		provider := newTestClaudeProviderWithStreamOptions(t, agentclaude.Config{}, nil, claudeTestStreamOptions{}, peerSession)
		t.Cleanup(func() { assert.NoError(t, provider.Stop(context.Background())) })
		_, err := provider.Start(ctx)
		require.NoError(t, err)
		session, err := provider.Open(ctx, agent.OpenOptions{Cwd: cwd, DisableNativeEvents: true})
		require.NoError(t, err)
		t.Cleanup(func() { _ = session.Close(context.Background()) })

		rr := session.(agent.InjectReadinessReader)
		require.Eventually(t, func() bool {
			return rr.InjectReadiness().Status == agent.InjectReadinessSupported
		}, 3*time.Second, time.Millisecond)
		info := rr.InjectReadiness()
		assert.Equal(t, agent.InjectChannelSingle, info.Channel)
		assert.Equal(t, "init_version_supported", info.Reason)

		receipt, err := session.(agent.Injector).Inject(ctx, claudeTextInput("context"))
		require.NoError(t, err)
		assert.Equal(t, agent.Acceptance{Sent: new(true)}, receipt.Acceptance)
		assert.Nil(t, receipt.Acceptance.NativeAccepted)
		assert.Nil(t, receipt.Acceptance.NativeRecorded)
	})

	for _, tc := range []struct {
		version    string
		wantStatus agent.InjectReadinessStatus
		wantChan   agent.InjectChannel
		wantReason string
	}{
		{"", agent.InjectReadinessUnknown, agent.InjectChannelSingle, "init_version_missing"},
		{"2.1.258", agent.InjectReadinessUnsupported, agent.InjectChannelNone, "init_version_unsupported"},
		{"2.1.292", agent.InjectReadinessUnsupported, agent.InjectChannelNone, "init_version_unsupported"},
		{"2.1.341-beta", agent.InjectReadinessUnsupported, agent.InjectChannelNone, "init_version_unsupported"},
	} {
		t.Run("version="+tc.version, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cwd := t.TempDir()
			init := strings.Replace(claudeSessionInitFrame(t, "native-ver", cwd),
				`"claude_code_version":"2.1.341"`, `"claude_code_version":"`+tc.version+`"`, 1)
			streamOpts, releaseInput := holdClaudeInput()
			defer releaseInput()
			session, _ := openClaudeInteractionSessionWithStreamOptions(t, ctx, cwd, "passed", agent.ToolOptions{}, streamOpts, init)
			rr := session.(agent.InjectReadinessReader)
			require.Eventually(t, func() bool {
				return rr.InjectReadiness().Reason == tc.wantReason
			}, 3*time.Second, time.Millisecond)
			got := rr.InjectReadiness()
			assert.Equal(t, tc.wantStatus, got.Status)
			assert.Equal(t, tc.wantChan, got.Channel)
			assert.False(t, got.RequiresFirstInputForInit)

			receipt, err := session.(agent.Injector).Inject(ctx, claudeTextInput("ctx"))
			require.Error(t, err)
			assert.Equal(t, agent.ErrorUnsupported, agent.CodeOf(err))
			assert.Equal(t, agent.Acceptance{Sent: new(false)}, receipt.Acceptance)
		})
	}

	t.Run("replay init does not enable inject", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		cwd := t.TempDir()
		replayInit := strings.Replace(claudeSessionInitFrame(t, "native-replay", cwd),
			`"subtype":"init"`, `"subtype":"init","isReplay":true`, 1)
		release := make(chan struct{})
		releaseInput := sync.OnceFunc(func() { close(release) })
		defer releaseInput()

		var mu sync.Mutex
		var userFrames [][]byte
		var buf bytes.Buffer
		streamOpts := claudeTestStreamOptions{
			closeInputAfter: release,
			transport: func(base claude.StreamTransport) claude.StreamTransport {
				return claude.StreamTransport{
					Reader: base.Reader,
					Writer: &capturingWriteCloser{
						WriteCloser: base.Writer,
						onWrite: func(p []byte) {
							mu.Lock()
							defer mu.Unlock()
							buf.Write(p)
							for {
								idx := bytes.IndexByte(buf.Bytes(), '\n')
								if idx < 0 {
									break
								}
								line := append([]byte(nil), buf.Bytes()[:idx]...)
								buf.Next(idx + 1)
								var header struct {
									Type string `json:"type"`
								}
								if json.Unmarshal(line, &header) == nil && header.Type == "user" {
									userFrames = append(userFrames, line)
								}
							}
						},
					},
				}
			},
		}
		session, stream := openClaudeInteractionSessionWithStreamOptions(t, ctx, cwd, "passed", agent.ToolOptions{}, streamOpts,
			replayInit,
		)
		// Drain the stream deterministically until liveAdmission rejects the
		// replay init instead of relying on a fixed sleep.
		var streamErr error
		for {
			_, streamErr = stream.Next(ctx)
			if streamErr != nil {
				break
			}
		}
		assert.Equal(t, agent.ErrorNativeRejected, agent.CodeOf(streamErr))
		var agentErr *agent.Error
		require.ErrorAs(t, streamErr, &agentErr)
		assert.Equal(t, agentclaude.ErrorReasonInitializeReplayed, agentErr.Reason)

		rr := session.(agent.InjectReadinessReader)
		got := rr.InjectReadiness()
		assert.NotEqual(t, agent.InjectReadinessSupported, got.Status)
		assert.Equal(t, agent.InjectReadinessUnknown, got.Status)
		assert.Equal(t, agent.InjectChannelNone, got.Channel)
		assert.Equal(t, "session_closed", got.Reason)

		mu.Lock()
		assert.Empty(t, userFrames, "replay init rejection must send zero user frames")
		mu.Unlock()

		receipt, err := session.(agent.Injector).Inject(ctx, claudeTextInput("ctx"))
		require.Error(t, err)
		assert.Equal(t, agent.ErrorClosed, agent.CodeOf(err))
		assert.Equal(t, agent.Acceptance{Sent: new(false)}, receipt.Acceptance)

		mu.Lock()
		assert.Empty(t, userFrames, "rejected inject after replay init must send zero user frames")
		mu.Unlock()

		releaseInput()
	})
}

func TestClaudeInjectVersionConflictsStayUnknownAndRejectWrites(t *testing.T) {
	const sessionID = "claude-inject"
	type initSpec struct {
		version string
		agentID string
	}
	cases := []struct {
		name              string
		inits             []initSpec
		injectText        string
		wantStatus        agent.InjectReadinessStatus
		wantChannel       agent.InjectChannel
		wantReason        string
		wantEchoStatus    agent.UserCapabilityStatus
		wantEchoBasis     string
		wantInjectWritten bool
	}{
		{
			name:           "same supported class distinct versions",
			inits:          []initSpec{{"2.1.341", ""}, {"2.1.342", ""}},
			injectText:     "blocked-supported",
			wantStatus:     agent.InjectReadinessUnknown,
			wantChannel:    agent.InjectChannelSingle,
			wantReason:     "init_version_conflict",
			wantEchoStatus: agent.UserCapabilityUnknown,
			wantEchoBasis:  "init_version_conflict",
		},
		{
			name:           "same unsupported class distinct versions",
			inits:          []initSpec{{"2.1.258", ""}, {"2.1.292", ""}},
			injectText:     "blocked-unsupported",
			wantStatus:     agent.InjectReadinessUnknown,
			wantChannel:    agent.InjectChannelSingle,
			wantReason:     "init_version_conflict",
			wantEchoStatus: agent.UserCapabilityUnknown,
			wantEchoBasis:  "init_version_conflict",
		},
		{
			name:           "conflict persists after repeated versions",
			inits:          []initSpec{{"2.1.341", ""}, {"2.1.342", ""}, {"2.1.341", ""}, {"2.1.342", ""}},
			injectText:     "blocked-repeat",
			wantStatus:     agent.InjectReadinessUnknown,
			wantChannel:    agent.InjectChannelSingle,
			wantReason:     "init_version_conflict",
			wantEchoStatus: agent.UserCapabilityUnknown,
			wantEchoBasis:  "init_version_conflict",
		},
		{
			name:              "same supported version repeated stays supported",
			inits:             []initSpec{{"2.1.341", ""}, {"2.1.341", ""}},
			injectText:        "positive",
			wantStatus:        agent.InjectReadinessSupported,
			wantChannel:       agent.InjectChannelSingle,
			wantReason:        "init_version_supported",
			wantEchoStatus:    agent.UserCapabilityUnsupported,
			wantEchoBasis:     "claude_2_1_341_default_stream_json_no_replay",
			wantInjectWritten: true,
		},
		{
			name:           "same unsupported version repeated stays unsupported",
			inits:          []initSpec{{"2.1.258", ""}, {"2.1.258", ""}},
			injectText:     "blocked-same-unsupported",
			wantStatus:     agent.InjectReadinessUnsupported,
			wantChannel:    agent.InjectChannelNone,
			wantReason:     "init_version_unsupported",
			wantEchoStatus: agent.UserCapabilityUnknown,
			wantEchoBasis:  "unverified_init_cli_version",
		},
		{
			name: "child init versions stay isolated from main",
			inits: []initSpec{
				{"2.1.342", "child-1"},
				{"2.1.341", ""},
				{"2.1.258", "child-1"},
			},
			injectText:        "child-isolated",
			wantStatus:        agent.InjectReadinessSupported,
			wantChannel:       agent.InjectChannelSingle,
			wantReason:        "init_version_supported",
			wantEchoStatus:    agent.UserCapabilityUnsupported,
			wantEchoBasis:     "claude_2_1_341_default_stream_json_no_replay",
			wantInjectWritten: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cwd := t.TempDir()
			frames := make([]string, 0, len(tc.inits)+2)
			for _, init := range tc.inits {
				frames = append(frames, claudeInjectVersionInitFrame(t, sessionID, cwd, init.version, init.agentID))
			}
			frames = append(frames, claudeInjectMarkerFrame(sessionID))
			if tc.wantInjectWritten {
				frames = append(frames, claudeInjectFrame(t, tc.injectText))
			}
			capture := &claudeInjectWriteCapture{}
			session, stream := openClaudeInjectSessionWithCapture(t, ctx, cwd, capture, frames...)
			drainClaudeInjectMarker(t, ctx, stream)

			info := session.(agent.InjectReadinessReader).InjectReadiness()
			assert.Equal(t, tc.wantStatus, info.Status)
			assert.Equal(t, tc.wantChannel, info.Channel)
			assert.Equal(t, tc.wantReason, info.Reason)
			caps := session.(agent.UserCapabilityReporter).UserCapabilities(agent.UserInputOperationSubmit)
			assert.Equal(t, tc.wantEchoStatus, caps.Echo.Status)
			assert.Equal(t, tc.wantEchoBasis, caps.Echo.Basis)

			receipt, err := session.(agent.Injector).Inject(ctx, claudeTextInput(tc.injectText))
			if tc.wantInjectWritten {
				require.NoError(t, err)
				assert.Equal(t, agent.Acceptance{Sent: new(true)}, receipt.Acceptance)
				out := capture.userFrames()
				require.Len(t, out, 1)
				assert.Contains(t, string(out[0]), tc.injectText)
				return
			}
			require.Error(t, err)
			assert.Equal(t, agent.ErrorUnsupported, agent.CodeOf(err))
			assert.Equal(t, agent.Acceptance{Sent: new(false)}, receipt.Acceptance)
			assert.Empty(t, capture.userFrames())
		})
	}
}

func TestClaudeInjectNewConnectionResetsVersionConflict(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cwd := t.TempDir()
	firstFrames := append(append([]string(nil), mockClaudeInit...),
		claudeInjectVersionInitFrame(t, "claude-first", cwd, "2.1.341", ""),
		claudeInjectVersionInitFrame(t, "claude-first", cwd, "2.1.342", ""),
		claudeInjectMarkerFrame("claude-first"),
	)
	secondFrames := append(append([]string(nil), mockClaudeInit...),
		claudeInjectVersionInitFrame(t, "claude-second", cwd, "2.1.341", ""),
		claudeInjectMarkerFrame("claude-second"),
		claudeInjectFrame(t, "fresh"),
	)
	firstPeer := prepareClaudePeer(t, "passed", firstFrames...)
	secondPeer := prepareClaudePeer(t, "passed", secondFrames...)
	capture := &claudeInjectWriteCapture{}
	provider := newTestClaudeProviderWithStreamOptions(
		t,
		agentclaude.Config{},
		nil,
		claudeTestStreamOptions{transport: claudeInjectCaptureTransport(capture)},
		firstPeer,
		secondPeer,
	)
	_, err := provider.Start(ctx)
	require.NoError(t, err)

	first, err := provider.Open(ctx, agent.OpenOptions{Cwd: cwd})
	require.NoError(t, err)
	t.Cleanup(func() { _ = first.Close(context.Background()) })
	firstStream, err := first.Events()
	require.NoError(t, err)
	drainClaudeInjectMarker(t, ctx, firstStream)
	firstReadiness := first.(agent.InjectReadinessReader).InjectReadiness()
	assert.Equal(t, agent.InjectReadinessUnknown, firstReadiness.Status)
	assert.Equal(t, agent.InjectChannelSingle, firstReadiness.Channel)
	assert.Equal(t, "init_version_conflict", firstReadiness.Reason)
	receipt, err := first.(agent.Injector).Inject(ctx, claudeTextInput("blocked-first"))
	require.Error(t, err)
	assert.Equal(t, agent.ErrorUnsupported, agent.CodeOf(err))
	assert.Equal(t, agent.Acceptance{Sent: new(false)}, receipt.Acceptance)
	assert.Empty(t, capture.userFrames())
	require.NoError(t, first.Close(ctx))

	second, err := provider.Open(ctx, agent.OpenOptions{Cwd: cwd})
	require.NoError(t, err)
	t.Cleanup(func() { _ = second.Close(context.Background()) })
	secondStream, err := second.Events()
	require.NoError(t, err)
	drainClaudeInjectMarker(t, ctx, secondStream)
	secondReadiness := second.(agent.InjectReadinessReader).InjectReadiness()
	assert.Equal(t, agent.InjectReadinessSupported, secondReadiness.Status)
	assert.Equal(t, agent.InjectChannelSingle, secondReadiness.Channel)
	assert.Equal(t, "init_version_supported", secondReadiness.Reason)
	receipt, err = second.(agent.Injector).Inject(ctx, claudeTextInput("fresh"))
	require.NoError(t, err)
	assert.Equal(t, agent.Acceptance{Sent: new(true)}, receipt.Acceptance)
	out := capture.userFrames()
	require.Len(t, out, 1)
	assert.Contains(t, string(out[0]), "fresh")
	require.NoError(t, second.Close(ctx))
}

type claudeInjectWriteCapture struct {
	mu      sync.Mutex
	partial []byte
	frames  [][]byte
}

func (c *claudeInjectWriteCapture) record(p []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.partial = append(c.partial, p...)
	for {
		idx := bytes.IndexByte(c.partial, '\n')
		if idx < 0 {
			return
		}
		line := append([]byte(nil), c.partial[:idx]...)
		c.partial = c.partial[idx+1:]
		var header struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(line, &header) == nil && header.Type == "user" {
			c.frames = append(c.frames, line)
		}
	}
}

func (c *claudeInjectWriteCapture) userFrames() [][]byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([][]byte(nil), c.frames...)
}

func claudeInjectCaptureTransport(capture *claudeInjectWriteCapture) claudeTestStreamHook {
	return func(base claude.StreamTransport) claude.StreamTransport {
		base.Writer = &capturingWriteCloser{WriteCloser: base.Writer, onWrite: capture.record}
		return base
	}
}

func openClaudeInjectSessionWithCapture(
	t *testing.T,
	ctx context.Context,
	cwd string,
	capture *claudeInjectWriteCapture,
	frames ...string,
) (agent.Session, agent.EventStream) {
	t.Helper()
	streamOpts := claudeTestStreamOptions{transport: claudeInjectCaptureTransport(capture)}
	return openClaudeInteractionSessionWithStreamOptions(
		t,
		ctx,
		cwd,
		"passed",
		agent.ToolOptions{},
		streamOpts,
		frames...,
	)
}

func claudeInjectVersionInitFrame(t *testing.T, sessionID, cwd, version, agentID string) string {
	t.Helper()
	frame := claudeSessionInitFrame(t, sessionID, cwd)
	frame = strings.Replace(frame, `"claude_code_version":"2.1.341"`, `"claude_code_version":"`+version+`"`, 1)
	if agentID != "" {
		frame = strings.Replace(frame,
			`"session_id":"`+sessionID+`"`,
			`"session_id":"`+sessionID+`","agent_id":"`+agentID+`"`,
			1)
	}
	return frame
}

func claudeInjectMarkerFrame(sessionID string) string {
	return `<{"type":"user","session_id":"` + sessionID +
		`","uuid":"inject-marker","origin":{"kind":"human"},"message":{"role":"user","content":"BARRIER"}}`
}

func drainClaudeInjectMarker(t *testing.T, ctx context.Context, stream agent.EventStream) {
	t.Helper()
	for {
		event, err := stream.Next(ctx)
		require.NoError(t, err)
		if msg, ok := event.Payload.(agent.UserMessage); ok && msg.MessageID == "inject-marker" {
			return
		}
	}
}

func TestClaudeInjectEmptyResultAndLateIdleDoNotSettleNextQuery(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cwd := t.TempDir()
	frames := []string{
		claudeSessionInitFrame(t, "native-seq", cwd),
		claudeStateFrame("native-seq", "idle", "2026-11-11T10:00:00Z"),
		claudeInjectFrame(t, "history context"),
		`<{"type":"result","subtype":"success","session_id":"native-seq","num_turns":0,"is_error":false,"result":""}`,
		claudeStartOrSteerFrame(t, "question"),
		claudeStateFrame("native-seq", "idle", "2026-11-11T10:00:01Z"),
		claudeStateFrame("native-seq", "running", "2026-11-11T10:00:02Z"),
		`<{"type":"assistant","session_id":"native-seq","message":{"id":"ans","content":[{"type":"text","text":"10 minutes","apiBlockIndex":0}]}}`,
		`<{"type":"result","subtype":"success","session_id":"native-seq","num_turns":1,"is_error":false,"result":"10 minutes"}`,
		claudeStateFrame("native-seq", "idle", "2026-11-11T10:00:03Z"),
	}
	session, stream := openClaudeInteractionSession(t, ctx, cwd, "passed", agent.ToolOptions{}, frames...)
	require.Eventually(t, func() bool {
		return session.(agent.InjectReadinessReader).InjectReadiness().Status == agent.InjectReadinessSupported
	}, 3*time.Second, time.Millisecond)
	require.Equal(t, agent.StateIdle, nextStateValue(t, ctx, stream))

	receipt, err := session.(agent.Injector).Inject(ctx, claudeTextInput("history context"))
	require.NoError(t, err)
	assert.Equal(t, agent.Acceptance{Sent: new(true)}, receipt.Acceptance)
	assert.Nil(t, receipt.Acceptance.NativeAccepted)

	submitted, err := session.StartOrSteer(ctx, claudeTextInput("question"))
	require.NoError(t, err)
	assert.Equal(t, agent.InputApplied, submitted.Result)

	// Duplicate late idle after StartOrSteer must NOT emit StateIdle before running.
	assert.Equal(t, agent.StateRunning, nextStateValue(t, ctx, stream))
	var sawAnswer, sawIdle bool
	for !sawIdle {
		event, err := stream.Next(ctx)
		require.NoError(t, err)
		switch payload := event.Payload.(type) {
		case agent.AgentMessage:
			assert.Equal(t, "10 minutes", payload.Content[0].Text.Text)
			sawAnswer = true
		case agent.StateUpdatePayload:
			if payload.State == agent.StateIdle {
				sawIdle = true
			}
		}
	}
	assert.True(t, sawAnswer)
}

func TestClaudeMeasureInjectMatchesWireFrameAndEnforcesExactFrameBytes(t *testing.T) {
	input := claudeTextInput("<>&\"\\\n\x00\u2028\u2029 你好🚀 " + strings.Repeat("背景", 512))

	runCase := func(t *testing.T, frameLimit int, expectSent bool) (agent.InjectEncodingMeasurement, []byte, agent.InjectReceipt, error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		cwd := t.TempDir()
		peerFrames := append(append([]string(nil), mockClaudeInit...), claudeSessionInitFrame(t, "native-measure", cwd))
		if expectSent {
			peerFrames = append(peerFrames, claudeInjectFrame(t, input.Content[0].Text.Text))
		}
		peerSession := prepareClaudePeer(t, "passed", peerFrames...)

		var mu sync.Mutex
		var captured []byte
		var buf bytes.Buffer
		var closeAfter <-chan struct{}
		releaseInput := func() {}
		if !expectSent {
			release := make(chan struct{})
			closeAfter = release
			releaseInput = sync.OnceFunc(func() { close(release) })
			defer releaseInput()
		}
		streamOpts := claudeTestStreamOptions{
			closeInputAfter: closeAfter,
			transport: func(base claude.StreamTransport) claude.StreamTransport {
				return claude.StreamTransport{
					Reader: base.Reader,
					Writer: &capturingWriteCloser{
						WriteCloser: base.Writer,
						onWrite: func(p []byte) {
							mu.Lock()
							defer mu.Unlock()
							buf.Write(p)
							for {
								idx := bytes.IndexByte(buf.Bytes(), '\n')
								if idx < 0 {
									break
								}
								line := append([]byte(nil), buf.Bytes()[:idx]...)
								buf.Next(idx + 1)
								var header struct {
									Type string `json:"type"`
								}
								if json.Unmarshal(line, &header) == nil && header.Type == "user" {
									captured = line
								}
							}
						},
					},
				}
			},
		}
		cfg := agentclaude.Config{}
		if frameLimit > 0 {
			cfg.Limits = claude.Limits{FrameBytes: frameLimit}
		}
		provider := newTestClaudeProviderWithStreamOptions(t, cfg, nil, streamOpts, peerSession)
		t.Cleanup(func() { _ = provider.Stop(context.Background()) })
		_, err := provider.Start(ctx)
		require.NoError(t, err)
		session, err := provider.Open(ctx, agent.OpenOptions{Cwd: cwd})
		require.NoError(t, err)
		t.Cleanup(func() { _ = session.Close(context.Background()) })

		rr := session.(agent.InjectReadinessReader)
		require.Eventually(t, func() bool {
			return rr.InjectReadiness().Status == agent.InjectReadinessSupported
		}, 3*time.Second, time.Millisecond)

		measured, err := session.(agent.InjectMeasurer).MeasureInject(input)
		require.NoError(t, err)
		receipt, injectErr := session.(agent.Injector).Inject(ctx, input)
		releaseInput()
		require.NoError(t, session.Close(ctx))
		mu.Lock()
		defer mu.Unlock()
		return measured, captured, receipt, injectErr
	}

	measured, captured, receipt, err := runCase(t, 0, true)
	require.NoError(t, err)
	assert.Equal(t, agent.Acceptance{Sent: new(true)}, receipt.Acceptance)
	assert.False(t, measured.Conservative)
	assert.Equal(t, measured.PayloadBytes, measured.EnvelopeBytes)
	assert.Equal(t, len(captured), measured.EnvelopeBytes, "MeasureInject must match actual wire frame byte-for-byte")
	assert.Greater(t, measured.EnvelopeBytes, len(input.Content[0].Text.Text))

	exactLen := len(captured)
	// Exact boundary fits.
	measuredExact, capturedExact, receiptExact, errExact := runCase(t, exactLen, true)
	require.NoError(t, errExact)
	assert.Equal(t, exactLen, measuredExact.MaxFrameBytes)
	assert.True(t, measuredExact.FitsFrame())
	assert.Equal(t, agent.Acceptance{Sent: new(true)}, receiptExact.Acceptance)
	assert.Len(t, capturedExact, exactLen)

	// One byte short rejects before write.
	measuredOver, capturedOver, receiptOver, errOver := runCase(t, exactLen-1, false)
	require.Error(t, errOver)
	assert.Equal(t, agent.ErrorResourceExhausted, agent.CodeOf(errOver))
	assert.Equal(t, agent.Acceptance{Sent: new(false)}, receiptOver.Acceptance)
	assert.False(t, measuredOver.FitsFrame())
	assert.Empty(t, capturedOver)
}

type capturingWriteCloser struct {
	io.WriteCloser
	onWrite func([]byte)
}

func (w *capturingWriteCloser) Write(p []byte) (int, error) {
	n, err := w.WriteCloser.Write(p)
	if n > 0 && w.onWrite != nil {
		w.onWrite(p[:n])
	}
	return n, err
}

func (w *capturingWriteCloser) Close() error { return w.WriteCloser.Close() }
