package antigravity_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	adapter "github.com/zoumo/agent-sdk-go/agent/antigravity"
	native "github.com/zoumo/agent-sdk-go/client/antigravity"
	"github.com/zoumo/agent-sdk-go/mcp"
)

func TestAntigravityDisableSubagentsIsRejectedBeforeLaunchAndDoesNotChangeDefaults(t *testing.T) {
	core, launches, ctx := newProvider(t, false)
	_, err := core.Start(ctx)
	require.NoError(t, err)
	assert.False(t, implements[agent.ReplayCore](core))
	cwd := t.TempDir()
	for _, tc := range []struct {
		method string
		attach func(agent.OpenOptions) (agent.Session, error)
	}{
		{"session/new", func(opts agent.OpenOptions) (agent.Session, error) {
			return core.Open(ctx, opts)
		}},
		{"session/resume", func(opts agent.OpenOptions) (agent.Session, error) {
			return core.Resume(ctx, agent.ResumeOptions{OpenOptions: opts, SessionID: sessionID})
		}},
	} {
		t.Run(tc.method, func(t *testing.T) {
			options := agent.OpenOptions{Cwd: cwd, Tools: agent.ToolOptions{DisableSubagents: true}}
			session, err := tc.attach(options)
			var classified *agent.Error
			require.ErrorAs(t, err, &classified)
			assert.Equal(t, agent.ErrorUnsupported, classified.Code)
			assert.Equal(t, agent.ErrorReasonDisableSubagentsUnsupported, classified.Reason)
			assert.Nil(t, session)
			require.Empty(t, launches)

			options.Tools.DisableSubagents = false
			session, err = tc.attach(options)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, session.Close(context.Background())) })
			assert.Equal(t, sessionID, session.ID())
			launch := nextLaunch(t, ctx, launches)
			assert.True(t, launch.options.DangerouslySkipPermissions)
			assert.False(t, launch.options.Sandbox)
			launch.peer.next(t, ctx, "initialize")
			launch.peer.next(t, ctx, tc.method)
			assert.Empty(t, launch.peer.in)
		})
	}
}

func TestAntigravityAttachedSessionHasNoLocalProcess(t *testing.T) {
	core, _, ctx := newProvider(t, false)
	_, err := core.Start(ctx)
	require.NoError(t, err)
	session, err := core.Open(ctx, agent.OpenOptions{Cwd: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, session.Close(context.Background())) })

	owner, ok := session.(agent.LocalProcessOwner)
	require.True(t, ok)
	process, ok := owner.LocalProcess()
	require.False(t, ok)
	require.Nil(t, process)
	require.NoError(t, session.Close(ctx))
	probe, cancelProbe := context.WithCancel(t.Context())
	cancelProbe()
	require.NotErrorIs(t, session.Wait(probe), context.Canceled)
	require.NoError(t, core.Stop(ctx))
}

func TestPrevalidationDoesNotLaunchClient(t *testing.T) {
	core, launches, ctx := newProvider(t, false)
	_, err := core.Start(ctx)
	require.NoError(t, err)
	cwd := t.TempDir()
	cases := []struct {
		name   string
		code   agent.ErrorCode
		change func(*agent.ResumeOptions)
	}{
		{"disable elicitation", agent.ErrorUnsupported, func(o *agent.ResumeOptions) { o.Tools.Elicitation = new(false) }},
		{"restrict local", agent.ErrorUnsupported, func(o *agent.ResumeOptions) { o.Tools.RestrictLocal = true }},
		{"shell environment", agent.ErrorUnsupported, func(o *agent.ResumeOptions) { o.ShellEnv = map[string]string{"A": ""} }},
		{"stdio cwd", agent.ErrorUnsupported, func(o *agent.ResumeOptions) {
			o.MCPServers = []mcp.Server{{Name: "local", Transport: mcp.TransportStdio, Command: "test", Cwd: cwd}}
		}},
		{"environment header", agent.ErrorUnsupported, func(o *agent.ResumeOptions) {
			o.MCPServers = []mcp.Server{{Name: "remote", Transport: mcp.TransportHTTP, URL: "https://example.invalid", EnvHeaders: map[string]string{"X-Key": "KEY"}}}
		}},
		{"bearer env var", agent.ErrorUnsupported, func(o *agent.ResumeOptions) {
			o.MCPServers = []mcp.Server{{Name: "remote", Transport: mcp.TransportHTTP, URL: "https://example.invalid", BearerTokenEnvVar: "KEY"}}
		}},
		{"SSE", agent.ErrorUnsupported, func(o *agent.ResumeOptions) {
			o.MCPServers = []mcp.Server{{Name: "remote", Transport: mcp.TransportSSE, URL: "https://example.invalid"}}
		}},
		{"dynamic tools", agent.ErrorUnsupported, func(o *agent.ResumeOptions) {
			o.DynamicTools = []agent.DynamicTool{{
				Name:        "read",
				Description: "Read a value",
				InputSchema: json.RawMessage(`{"type":"object"}`),
				Handler:     func(context.Context, json.RawMessage) (string, error) { return "value", nil },
			}}
		}},
		{"invalid dynamic tool", agent.ErrorInvalidArgument, func(o *agent.ResumeOptions) {
			o.DynamicTools = []agent.DynamicTool{{
				Name:        "read",
				Description: "Read a value",
				InputSchema: json.RawMessage(`{"type":"object"}`),
			}}
		}},
		{"relative cwd", agent.ErrorInvalidArgument, func(o *agent.ResumeOptions) { o.Cwd = "." }},
		{"invalid cwd", agent.ErrorInvalidArgument, func(o *agent.ResumeOptions) { o.Cwd += "\x00" }},
		{"relative additional dir", agent.ErrorInvalidArgument, func(o *agent.ResumeOptions) { o.AdditionalDirs = []string{"."} }},
		{"invalid additional dir", agent.ErrorInvalidArgument, func(o *agent.ResumeOptions) { o.AdditionalDirs = []string{cwd + "\xff"} }},
		{"unknown preset", agent.ErrorInvalidArgument, func(o *agent.ResumeOptions) { o.PermissionPreset = "invalid" }},
		{"NUL system prompt", agent.ErrorInvalidArgument, func(o *agent.ResumeOptions) { o.AdditionalSystemPrompt = "bad\x00" }},
		{"invalid UTF-8 system prompt", agent.ErrorInvalidArgument, func(o *agent.ResumeOptions) { o.AdditionalSystemPrompt = "bad\xff" }},
		{"NUL effort", agent.ErrorInvalidArgument, func(o *agent.ResumeOptions) { o.Config.Effort = "bad\x00" }},
		{"invalid UTF-8 model", agent.ErrorInvalidArgument, func(o *agent.ResumeOptions) { o.Config.Model = "bad\xff" }},
		{"invalid process env", agent.ErrorInvalidArgument, func(o *agent.ResumeOptions) { o.ProcessEnv = map[string]string{"A": "bad\x00"} }},
		{"invalid stdio executable", agent.ErrorInvalidArgument, func(o *agent.ResumeOptions) {
			o.MCPServers = []mcp.Server{{Name: "local", Transport: mcp.TransportStdio, Command: "bad\x00"}}
		}},
		{"invalid mcp file", agent.ErrorInvalidArgument, func(o *agent.ResumeOptions) {
			o.MCPServers = []mcp.Server{{
				Name: "local", Transport: mcp.TransportStdio, Command: "helper",
				EnvFrom: []mcp.ImportSource{{FileRef: &mcp.FileRef{Path: "missing.env"}}},
			}}
			o.MCPFiles = fstest.MapFS{}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := agent.ResumeOptions{SessionID: sessionID, OpenOptions: agent.OpenOptions{Cwd: cwd}}
			tc.change(&opts)
			session, err := core.Open(ctx, opts.OpenOptions)
			require.Error(t, err)
			assert.Equal(t, tc.code, agent.CodeOf(err))
			assert.Nil(t, session)
			session, err = core.Resume(ctx, opts)
			require.Error(t, err)
			assert.Equal(t, tc.code, agent.CodeOf(err))
			assert.Nil(t, session)
			require.Empty(t, launches)
		})
	}
	for _, id := range []string{"", "bad\x00", "bad\xff"} {
		_, err := core.Resume(ctx, agent.ResumeOptions{SessionID: id, OpenOptions: agent.OpenOptions{Cwd: cwd}})
		assert.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
	}
	assert.Empty(t, launches)
}

func TestCapabilitiesAndPermissionPresets(t *testing.T) {
	for _, tc := range []struct {
		name   string
		auto   bool
		preset agent.PermissionPreset
		mode   string
	}{
		{name: "default"},
		{name: "full", preset: agent.PermissionPresetFullAccess, auto: true},
		{name: "manual", preset: agent.PermissionPresetManualReview, mode: "default"},
		{name: "auto missing", preset: agent.PermissionPresetAutoReview},
		{name: "auto offered", preset: agent.PermissionPresetAutoReview, mode: "auto", auto: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core, launches, ctx := newProvider(t, tc.auto)
			cwd := t.TempDir()
			_, err := core.Open(ctx, agent.OpenOptions{Cwd: cwd})
			assert.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(err))
			coreCaps, err := core.Start(ctx)
			require.NoError(t, err)
			assert.Empty(t, launches)
			assertCapabilities(t, coreCaps, true, true)
			coreCaps.Permissions.Presets.AutoReview = false
			again, err := core.Start(ctx)
			require.NoError(t, err)
			assertCapabilities(t, again, true, true)

			opened := make([]agent.Session, 0, 2)
			for _, resume := range []bool{false, true} {
				opts := agent.OpenOptions{Cwd: cwd, PermissionPreset: tc.preset}
				var session agent.Session
				method := "session/new"
				if resume {
					opts.Tools.Elicitation = new(true)
					method = "session/resume"
					session, err = core.Resume(ctx, agent.ResumeOptions{SessionID: sessionID, OpenOptions: opts})
				} else {
					session, err = core.Open(ctx, opts)
				}

				launch := nextLaunch(t, ctx, launches)
				full := tc.preset == "" || tc.preset == agent.PermissionPresetFullAccess
				assert.Equal(t, full, launch.options.DangerouslySkipPermissions)
				assert.Equal(t, !full, launch.options.Sandbox)
				init := launch.peer.next(t, ctx, "initialize")
				assert.JSONEq(t, `{"protocolVersion":1,"clientCapabilities":{"elicitation":{"form":{}}}}`, string(init.Params))
				launch.peer.next(t, ctx, method)

				if tc.preset == agent.PermissionPresetAutoReview && !tc.auto {
					assert.Equal(t, agent.ErrorUnsupported, agent.CodeOf(err))
					assert.Nil(t, session)
					select {
					case <-launch.peer.done:
					case <-ctx.Done():
						t.Fatal("failed auto-review attachment left its client open")
					}
					assert.Empty(t, launch.peer.in)
					continue
				}
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, session.Close(context.Background())) })
				opened = append(opened, session)
				assert.Equal(t, sessionID, session.ID())
				assertCapabilities(t, session.Capabilities(), tc.auto, false)
				session.Capabilities().Prompt.Image = false
				assert.True(t, session.Capabilities().Supports(agent.CapabilityPromptImage))
				assert.Equal(t, agent.EffectiveTools{Elicitation: true}, session.EffectiveTools())
				assert.Implements(t, (*agent.ConfigController)(nil), session)
				assert.False(t, implements[agent.ReplayCore](core))
				assert.False(t, implements[agent.Injector](session))
				assert.False(t, implements[agent.Archiver](session))
				assert.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(core.Stop(ctx)))
				if tc.mode != "" {
					mode := launch.peer.next(t, ctx, "session/set_mode")
					assert.JSONEq(t, `{"sessionId":"synthetic-session","modeId":"`+tc.mode+`"}`, string(mode.Params))
				}
				assert.Empty(t, launch.peer.in)
			}
			for _, session := range opened {
				require.NoError(t, session.Close(ctx))
			}
			require.NoError(t, core.Stop(ctx))
			_, err = core.Start(ctx)
			assert.Equal(t, agent.ErrorClosed, agent.CodeOf(err))
		})
	}
}

func implements[T any](value any) bool {
	_, ok := value.(T)
	return ok
}

func assertCapabilities(t *testing.T, c agent.Capabilities, auto, audio bool) {
	t.Helper()
	for capability, want := range map[agent.Capability]bool{
		agent.CapabilityPromptImage: true, agent.CapabilityPromptAudio: audio,
		agent.CapabilityPromptResource: true, agent.CapabilityPromptResourceLink: true,
		agent.CapabilityPermissionApprovalRequest:  true,
		agent.CapabilityPermissionPresetFullAccess: true, agent.CapabilityPermissionPresetManualReview: true,
		agent.CapabilityPermissionPresetAutoReview: auto,
		agent.CapabilityElicitationForm:            true, agent.CapabilityElicitationURL: false,
		agent.CapabilityToolElicitation: true, agent.CapabilityToolRestrictLocal: false, agent.CapabilityToolDynamicTools: false,
		agent.CapabilityInjectEnvProcess: true, agent.CapabilityInjectEnvShell: false,
		agent.CapabilityWorkspaceAdditionalDirs: true, agent.CapabilityTracePrompt: false,
	} {
		assert.Equal(t, want, c.Supports(capability), capability)
	}
}

func TestOpenOptionsReachWireAndAgentOutputIsPreserved(t *testing.T) {
	core, launches, ctx := newProvider(t, false)
	_, err := core.Start(ctx)
	require.NoError(t, err)
	cwd := t.TempDir()
	other := filepath.Join(cwd, "other")
	const apiKey = "secret-header-value"
	const secretEnv = "secret-environment-value"
	opts := agent.OpenOptions{
		Cwd: cwd, AdditionalDirs: []string{other}, AdditionalSystemPrompt: "keep\nline two\n",
		ProcessEnv: map[string]string{"OVERRIDE": "value", "EMPTY": ""},
		MCPServers: []mcp.Server{
			{
				Name: "local", Transport: mcp.TransportStdio, Command: "mcp-test", Args: []string{"--stdio"},
				EnvFrom: []mcp.ImportSource{{FileRef: &mcp.FileRef{Path: "values.env"}}},
			},
			{
				Name: "remote", Transport: mcp.TransportHTTP, URL: "https://example.invalid/mcp",
				Headers: []mcp.NamedValue{mcp.Literal("Authorization", "Bearer "+apiKey)},
			},
		},
		MCPFiles: fstest.MapFS{"values.env": {Data: []byte("API_KEY='" + secretEnv + "'\nOUTPUT_FORMAT='text'\n")}},
	}
	session, err := core.Resume(ctx, agent.ResumeOptions{SessionID: sessionID, OpenOptions: opts})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, session.Close(context.Background())) })
	launch := nextLaunch(t, ctx, launches)
	assert.Contains(t, launch.options.Env.Entries(), "EMPTY=")
	assert.Contains(t, launch.options.Env.Entries(), "OVERRIDE=value")
	launch.peer.next(t, ctx, "initialize")
	resume := launch.peer.next(t, ctx, "session/resume")
	var params map[string]any
	require.NoError(t, json.Unmarshal(resume.Params, &params))
	assert.Equal(t, cwd, params["cwd"])
	assert.Equal(t, sessionID, params["sessionId"])
	assert.Equal(t, []any{other}, params["additionalDirectories"])
	assert.Equal(t, map[string]any{"antigravity": map[string]any{
		"systemPrompt": map[string]any{"append": "keep\nline two\n"},
	}}, params["_meta"])
	assert.Equal(t, []any{
		map[string]any{
			"name": "local", "command": "mcp-test", "args": []any{"--stdio"},
			"env": []any{
				map[string]any{"name": "API_KEY", "value": secretEnv},
				map[string]any{"name": "OUTPUT_FORMAT", "value": "text"},
			},
		},
		map[string]any{
			"name": "remote", "type": "http", "url": "https://example.invalid/mcp",
			"headers": []any{map[string]any{"name": "Authorization", "value": "Bearer " + apiKey}},
		},
	}, params["mcpServers"])

	stream, err := session.Events()
	require.NoError(t, err)
	nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)
	text := "echo " + apiKey + " and " + secretEnv
	raw := `{ "jsonrpc":"2.0","method":"session/update","params":{"sessionId":"` + sessionID +
		`","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"` + text + `"}}} }`
	launch.peer.raw(t, raw)
	event := nextEvent(t, ctx, stream, agent.EventAgentMessageChunk)
	assert.Equal(t, text, event.Payload.(agent.MessageChunk).Content[0].Text.Text)

	controller := session.(agent.ConfigController)
	rejected := make(chan error, 1)
	go func() {
		_, err := controller.SetConfig(ctx, agent.ConfigChange{ID: agent.ConfigModel, Value: "no"})
		rejected <- err
	}()
	request := launch.peer.next(t, ctx, "session/set_config_option")
	launch.peer.send(t, map[string]any{"jsonrpc": "2.0", "id": request.ID, "error": map[string]any{
		"code": -32602, "message": "echo " + apiKey, "data": map[string]any{"echo": secretEnv},
	}})
	cfgErr := <-rejected
	var nativeErr *native.RPCError
	require.ErrorAs(t, cfgErr, &nativeErr)
	assert.Equal(t, "echo "+apiKey, nativeErr.Message)
	assert.JSONEq(t, `{"echo":"`+secretEnv+`"}`, string(nativeErr.Data))
	assert.Contains(t, string(nativeErr.Raw), apiKey)
	configReply := nextNativeEvent(t, ctx, stream, agent.NativeEventConsumed)
	assert.Equal(t, string(nativeErr.Raw), string(configReply.Native.Raw))

	_, err = session.StartOrSteer(ctx, textInput("ask for approval"))
	require.NoError(t, err)
	launch.peer.next(t, ctx, "session/prompt")
	title := "Run tool with " + secretEnv
	launch.peer.request(t, "permission", "session/request_permission", map[string]any{
		"sessionId": sessionID,
		"toolCall":  map[string]string{"toolCallId": "tool", "title": title},
		"options":   []map[string]string{{"optionId": "allow", "name": "Allow", "kind": "allow_once"}},
	})
	event = nextEvent(t, ctx, stream, agent.EventInteractionRequested)
	permission := event.Payload.(agent.InteractionRequestedPayload)
	assert.Equal(t, title, permission.Request.Title)
	_, err = session.Answer(ctx, permission.Interaction, agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "allow"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"outcome":{"outcome":"selected","optionId":"allow"}}`, string(launch.peer.next(t, ctx, "").Result))
	nextEvent(t, ctx, stream, agent.EventInteractionClosed)

	message := "Confirm " + apiKey
	launch.peer.request(t, "form", "elicitation/create", map[string]any{
		"sessionId": sessionID, "mode": "form", "message": message,
		"requestedSchema": map[string]any{"type": "object", "properties": map[string]any{}},
	})
	event = nextEvent(t, ctx, stream, agent.EventInteractionRequested)
	form := event.Payload.(agent.InteractionRequestedPayload)
	assert.Equal(t, message, form.Request.Message)
	_, err = session.Answer(ctx, form.Interaction, agent.FormAnswer{Outcome: agent.FormDecline})
	require.NoError(t, err)
	assert.JSONEq(t, `{"action":"decline"}`, string(launch.peer.next(t, ctx, "").Result))
}

func TestMCPConfigurationReachesOpenAndResumeACPWire(t *testing.T) {
	for _, operation := range []struct {
		name   string
		method string
		attach func(context.Context, *adapter.Core, agent.OpenOptions) (agent.Session, error)
	}{
		{
			name:   "open",
			method: "session/new",
			attach: func(ctx context.Context, core *adapter.Core, options agent.OpenOptions) (agent.Session, error) {
				return core.Open(ctx, options)
			},
		},
		{
			name:   "resume",
			method: "session/resume",
			attach: func(ctx context.Context, core *adapter.Core, options agent.OpenOptions) (agent.Session, error) {
				return core.Resume(ctx, agent.ResumeOptions{SessionID: sessionID, OpenOptions: options})
			},
		},
	} {
		t.Run(operation.name, func(t *testing.T) {
			core, launches, ctx := newProvider(t, false)
			_, err := core.Start(ctx)
			require.NoError(t, err)
			cwd := t.TempDir()
			options := agent.OpenOptions{
				Cwd: cwd,
				MCPServers: []mcp.Server{
					{
						Name: "local", Transport: mcp.TransportStdio, Command: "mcp-test",
						Args:    []string{"--stdio", "literal value"},
						EnvFrom: []mcp.ImportSource{{FileRef: &mcp.FileRef{Path: "fixture.env"}}},
					},
					{
						Name: "remote", Transport: mcp.TransportHTTP, URL: "https://example.invalid/mcp",
						Headers: []mcp.NamedValue{mcp.Literal("Authorization", "Bearer ${REMOTE_TOKEN}")},
					},
				},
				MCPFiles: fstest.MapFS{"fixture.env": {Data: []byte("LOCAL_TOKEN='from-file'\n")}},
			}
			session, err := operation.attach(ctx, core, options)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, session.Close(context.Background())) })

			launch := nextLaunch(t, ctx, launches)
			launch.peer.next(t, ctx, "initialize")
			message := launch.peer.next(t, ctx, operation.method)
			var params map[string]any
			require.NoError(t, json.Unmarshal(message.Params, &params))
			assert.Equal(t, []any{
				map[string]any{
					"name": "local", "command": "mcp-test", "args": []any{"--stdio", "literal value"},
					"env": []any{map[string]any{"name": "LOCAL_TOKEN", "value": "from-file"}},
				},
				map[string]any{
					"name": "remote", "type": "http", "url": "https://example.invalid/mcp",
					"headers": []any{map[string]any{"name": "Authorization", "value": "Bearer ${REMOTE_TOKEN}"}},
				},
			}, params["mcpServers"])
		})
	}
}
