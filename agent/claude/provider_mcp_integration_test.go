package agentclaude_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentclaude "github.com/zoumo/agent-sdk-go/agent/claude"
	"github.com/zoumo/agent-sdk-go/client/claude"
	"github.com/zoumo/agent-sdk-go/mcp"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestProviderOpenPassesFinalMCPListToClaudeOptions(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cwd := t.TempDir()
	frames := mockClaudeInitWithMCP(`{
		"local": {"type":"stdio","command":"fixture-mcp","args":["--stdio","literal value"],"env":{"LOCAL_TOKEN":"${LOCAL_TOKEN}"}},
		"remote": {"type":"http","url":"https://example.invalid/mcp","headers":{"Authorization":"Bearer ${REMOTE_TOKEN}","X-Workspace":"synthetic"}}
	}`)
	frames = append(frames,
		`<{"type":"system","subtype":"init","session_id":"mcp-open","cwd":`+
			jsonString(t, cwd)+`,"claude_code_version":"2.1.341"}`,
	)
	peerSession := prepareClaudePeer(t, "passed", frames...)
	var observed []claude.SessionOptions
	provider := newTestClaudeProviderWithObserver(
		t,
		agentclaude.Config{},
		func(options claude.SessionOptions) {
			observed = append(observed, options)
		},
		peerSession,
	)
	t.Cleanup(func() { require.NoError(t, provider.Stop(context.Background())) })

	_, err := provider.Start(ctx)
	require.NoError(t, err)
	args := []string{"--stdio", "literal value"}
	envValues := []mcp.NamedValue{mcp.Literal("LOCAL_TOKEN", "${LOCAL_TOKEN}")}
	headers := []mcp.NamedValue{
		mcp.Literal("Authorization", "Bearer ${REMOTE_TOKEN}"),
		mcp.Literal("X-Workspace", "synthetic"),
	}
	servers := []mcp.Server{
		{
			Name:      "local",
			Transport: mcp.TransportStdio,
			Command:   "fixture-mcp",
			Args:      args,
			Env:       envValues,
		},
		{
			Name:      "remote",
			Transport: mcp.TransportHTTP,
			URL:       "https://example.invalid/mcp",
			Headers:   headers,
		},
	}
	session, err := provider.Open(ctx, agent.OpenOptions{
		Cwd:        cwd,
		MCPServers: servers,
	})
	require.NoErrorf(t, err, "native cause: %+v", errors.Unwrap(err))
	closeSessionOnCleanup(t, session)

	require.Len(t, observed, 1)
	assert.True(t, session.Capabilities().Supports(agent.CapabilityToolDynamicTools))
	assert.Empty(t, observed[0].SDKMCPServers)
	argv, err := claude.NativeArgs(observed[0])
	require.NoError(t, err)
	assert.Contains(t, argv, "--await-initialize")
	assert.NotContains(t, strings.Join(argv, "\n"), "--mcp-config")
	assert.NotContains(t, argv, "--strict-mcp-config")
	assert.NotContains(t, strings.Join(argv, "\n"), `"type":"sse"`)
	assert.NotContains(t, strings.Join(argv, "\n"), `"type":"sdk"`)

	before := observed[0].MCPServers
	servers[0].Command = "mutated"
	args[0] = "--mutated"
	*envValues[0].Value = "mutated"
	*headers[0].Value = "mutated"
	servers[1].Name = "mutated"
	after, err := claude.NativeArgs(observed[0])
	require.NoError(t, err)
	require.Equal(t, before, observed[0].MCPServers)
	require.Equal(t, "fixture-mcp", before[0].Command)
	require.Equal(t, "Bearer ${REMOTE_TOKEN}", *before[1].Headers[0].Value)
	require.NotContains(t, strings.Join(after, "\n"), "--mcp-config")
}

func TestProviderResumeRepassesProvidedMCPList(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cwd := t.TempDir()
	openFrames := mockClaudeInitWithMCP(`{"open-only":{"type":"stdio","command":"fixture-mcp"}}`)
	openFrames = append(openFrames,
		`<{"type":"system","subtype":"init","session_id":"mcp-open","cwd":`+
			jsonString(t, cwd)+`,"claude_code_version":"2.1.341"}`,
	)
	openPeer := prepareClaudePeer(t, "passed", openFrames...)
	var observed []claude.SessionOptions
	openProvider := newTestClaudeProviderWithObserver(
		t,
		agentclaude.Config{},
		func(options claude.SessionOptions) {
			observed = append(observed, options)
		},
		openPeer,
	)
	configDir := newResumeConfigDir(t)
	writeResumeTranscript(
		t,
		configDir,
		resumeProjectKey(t, cwd),
		claudeResumePeerSessionID,
		cwd,
	)
	resumeArgv := filepath.Join(t.TempDir(), "resume-argv.json")
	resumePeer := newClaudeResumePeer(t, claudeResumePeerScenario{
		CWD:      cwd,
		Frames:   []string{resumeInitFrame(t, claudeResumePeerSessionID, cwd)},
		ArgvPath: resumeArgv,
	})
	resumeProvider := agentclaude.New(agentclaude.Config{
		Launch: &agentclaude.LaunchOptions{Executable: resumePeer.CLIPath, Env: processenv.Complete(withClaudeConfigDir(resumePeer.Env, configDir))},
	})
	t.Cleanup(func() {
		require.NoError(t, resumeProvider.Stop(context.Background()))
	})

	_, err := openProvider.Start(ctx)
	require.NoError(t, err)
	first, err := openProvider.Open(ctx, agent.OpenOptions{
		Cwd: cwd,
		MCPServers: []mcp.Server{{
			Name:      "open-only",
			Transport: mcp.TransportStdio,
			Command:   "fixture-mcp",
		}},
	})
	require.NoError(t, err)
	require.NoError(t, first.Close(ctx))
	require.Len(t, observed, 1)
	openArgv, err := claude.NativeArgs(observed[0])
	require.NoError(t, err)
	require.Contains(t, openArgv, "--await-initialize")
	require.NotContains(t, strings.Join(openArgv, "\n"), "--mcp-config")
	require.Equal(t, "open-only", observed[0].MCPServers[0].Name)

	_, err = resumeProvider.Start(ctx)
	require.NoError(t, err)
	second, err := resumeProvider.Resume(ctx, agent.ResumeOptions{
		SessionID: claudeResumePeerSessionID,
		OpenOptions: agent.OpenOptions{
			Cwd:      cwd,
			MCPFiles: fstest.MapFS{"binding.env": {Data: []byte("AUTH='Bearer resumed'\n")}},
			MCPServers: []mcp.Server{
				{
					Name:      "resume-local",
					Transport: mcp.TransportStdio,
					Command:   "fixture-mcp",
					Args:      []string{"--stdio", "literal"},
					Env:       []mcp.NamedValue{mcp.Literal("LOCAL_TOKEN", "${LOCAL_TOKEN}")},
				},
				{
					Name:      "resume-only",
					Transport: mcp.TransportHTTP,
					URL:       "https://example.invalid/resume",
					Headers: []mcp.NamedValue{{
						Name: "Authorization",
						ValueFrom: &mcp.ValueSource{FileKeyRef: &mcp.FileKeyRef{
							Path: "binding.env", Key: "AUTH",
						}},
					}},
				},
			},
		},
	})
	require.NoError(t, err)
	closeSessionOnCleanup(t, second)
	argv := readClaudeArgv(t, resumeArgv)
	require.Contains(t, argv, "--await-initialize")
	require.NotContains(t, strings.Join(argv, "\n"), "--mcp-config")
	config := string(readOpenPeerObservation(t, resumePeer.Observation).MCPServers)
	require.NotContains(t, config, "Bearer resumed")
	var servers map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(config), &servers))
	require.Len(t, servers, 2)
	require.JSONEq(t, `{
		"type":"stdio",
		"command":"fixture-mcp",
		"args":["--stdio","literal"],
		"env":{"LOCAL_TOKEN":"${LOCAL_TOKEN}"}
	}`, string(servers["resume-local"]))
	var remote struct {
		Type    string            `json:"type"`
		URL     string            `json:"url"`
		Headers map[string]string `json:"headers"`
	}
	require.NoError(t, json.Unmarshal(servers["resume-only"], &remote))
	assert.Equal(t, "http", remote.Type)
	assert.Equal(t, "https://example.invalid/resume", remote.URL)
	require.Len(t, remote.Headers, 1)
	assert.Regexp(t, `^\$\{AGENT_SDK_MCP_VALUE_[A-Z2-7]+\}$`, remote.Headers["Authorization"])
}

func TestProviderOpenOmitsMCPConfigForEmptyFinalList(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cwd := t.TempDir()
	frames := append([]string(nil), mockClaudeInit...)
	frames = append(frames,
		`<{"type":"system","subtype":"init","session_id":"mcp-empty","cwd":`+
			jsonString(t, cwd)+`,"claude_code_version":"2.1.293"}`,
	)
	peerSession := prepareClaudePeer(t, "passed", frames...)
	var observed []claude.SessionOptions
	provider := newTestClaudeProviderWithObserver(
		t,
		agentclaude.Config{},
		func(options claude.SessionOptions) {
			observed = append(observed, options)
		},
		peerSession,
	)
	t.Cleanup(func() { require.NoError(t, provider.Stop(context.Background())) })

	_, err := provider.Start(ctx)
	require.NoError(t, err)
	session, err := provider.Open(ctx, agent.OpenOptions{
		Cwd:        cwd,
		MCPServers: []mcp.Server{},
	})
	require.NoError(t, err)
	closeSessionOnCleanup(t, session)

	require.Len(t, observed, 1)
	argv, err := claude.NativeArgs(observed[0])
	require.NoError(t, err)
	assert.NotContains(t, argv, "--await-initialize")
	for _, arg := range argv {
		assert.False(t, strings.HasPrefix(arg, "--mcp-config"))
	}
}

func TestProviderRejectsUnsupportedAndInvalidMCPBeforeLaunch(t *testing.T) {
	const sentinel = "mcp-secret-sentinel-t03"
	tests := []struct {
		name       string
		server     mcp.Server
		wantCode   agent.ErrorCode
		wantReason string
	}{
		{
			name: "stdio working directory",
			server: mcp.Server{
				Name:      "local",
				Transport: mcp.TransportStdio,
				Command:   "fixture-mcp",
				Cwd:       "/synthetic/" + sentinel,
			},
			wantCode:   agent.ErrorUnsupported,
			wantReason: agentclaude.ErrorReasonMCPServerFieldUnsupported(0, "cwd"),
		},
		{
			name: "HTTP environment headers",
			server: mcp.Server{
				Name:       "remote",
				Transport:  mcp.TransportHTTP,
				URL:        "https://example.invalid/mcp",
				EnvHeaders: map[string]string{"Authorization": sentinel},
			},
			wantCode:   agent.ErrorUnsupported,
			wantReason: agentclaude.ErrorReasonMCPServerFieldUnsupported(0, "env_headers"),
		},
		{
			name: "HTTP bearer environment variable",
			server: mcp.Server{
				Name:              "remote",
				Transport:         mcp.TransportHTTP,
				URL:               "https://example.invalid/mcp",
				BearerTokenEnvVar: sentinel,
			},
			wantCode:   agent.ErrorUnsupported,
			wantReason: agentclaude.ErrorReasonMCPServerFieldUnsupported(0, "bearer_token_env_var"),
		},
		{
			name: "unknown transport",
			server: mcp.Server{
				Name:      "legacy",
				Transport: mcp.TransportSSE,
				URL:       "https://example.invalid/sse",
			},
			wantCode:   agent.ErrorInvalidArgument,
			wantReason: "mcp_server_0_transport_unknown",
		},
	}

	for _, tt := range tests {
		for _, operation := range []string{"open", "resume"} {
			t.Run(tt.name+"/"+operation, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				calls := 0
				provider := newTestClaudeProviderWithObserver(
					t,
					agentclaude.Config{},
					func(claude.SessionOptions) {
						calls++
					},
				)
				_, err := provider.Start(ctx)
				require.NoError(t, err)
				t.Cleanup(func() {
					require.NoError(t, provider.Stop(context.Background()))
				})

				options := agent.OpenOptions{
					Cwd:        t.TempDir(),
					MCPServers: []mcp.Server{tt.server},
				}
				if operation == "open" {
					_, err = provider.Open(ctx, options)
				} else {
					_, err = provider.Resume(ctx, agent.ResumeOptions{
						SessionID:   "mcp-existing",
						OpenOptions: options,
					})
				}
				assert.Equal(t, 0, calls)
				require.Error(t, err)
				require.Equal(t, tt.wantCode, agent.CodeOf(err))
				var classified *agent.Error
				require.ErrorAs(t, err, &classified)
				require.Equal(t, tt.wantReason, classified.Reason)
				if tt.wantCode == agent.ErrorUnsupported {
					assert.Contains(t, err.Error(), "Claude")
				}
				assert.NotContains(t, err.Error(), sentinel)
				assert.NotContains(t, fmt.Sprintf("%+v", err), sentinel)
			})
		}
	}
}

func mockClaudeInitWithMCP(servers string) []string {
	frames := append([]string(nil), mockClaudeInit...)
	frames[0] = strings.Replace(
		frames[0],
		`"forwardSubagentText":true`,
		`"mcpServers":`+servers+`,"forwardSubagentText":true`,
		1,
	)
	return frames
}
