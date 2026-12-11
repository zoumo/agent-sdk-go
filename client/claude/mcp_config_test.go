// SPDX-License-Identifier: Apache-2.0

package claude

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/mcp"
	"github.com/zoumo/agent-sdk-go/processenv"
)

type capturedMCPLaunch struct {
	Argv   []string
	MCPEnv []string
	Init   struct {
		Type    string
		Request struct {
			Subtype       string
			MCPServers    json.RawMessage
			SDKMCPServers []string
		}
	}
}

func captureMCPLaunch(t *testing.T, acknowledge bool, configure func(*Options)) capturedMCPLaunch {
	t.Helper()
	options := fixtureOptions(t, "echo")
	capture := filepath.Join(options.WorkDir, "mcp-capture.json")
	env := []string{"CLAUDE_GO_CAPTURE=" + capture}
	if acknowledge {
		env = append(env, "CLAUDE_GO_FIXTURE_MCP_ACK=true")
	}
	options.Env = options.Env.WithOverrides(env...)
	configure(&options)
	session, err := Open(t.Context(), SessionOptions(options))
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Abort() })
	data, err := os.ReadFile(capture)
	require.NoError(t, err)
	var captured capturedMCPLaunch
	require.NoError(t, json.Unmarshal(data, &captured))
	return captured
}

func TestExternalMCPStdioInitializeTransport(t *testing.T) {
	captured := captureMCPLaunch(t, true, func(options *Options) {
		options.MCPServers = []mcp.Server{{
			Name:      "local",
			Transport: mcp.TransportStdio,
			Command:   "fixture-mcp",
			Args:      []string{"--stdio", "literal value"},
			Env:       []mcp.NamedValue{mcp.Literal("FIXTURE_TOKEN", "${FIXTURE_TOKEN}")},
		}}
	})

	wantArgv := append(append([]string(nil), baseInteractionArgs...), "--await-initialize")
	require.Equal(t, wantArgv, captured.Argv)
	require.JSONEq(t, `{"local":{"args":["--stdio","literal value"],"command":"fixture-mcp","env":{"FIXTURE_TOKEN":"${FIXTURE_TOKEN}"},"type":"stdio"}}`, string(captured.Init.Request.MCPServers))
}

func TestExternalMCPRemoteInitializeTransportAndStrictOption(t *testing.T) {
	for _, tc := range []struct {
		name      string
		transport mcp.Transport
	}{
		{name: "http", transport: mcp.TransportHTTP},
		{name: "sse", transport: mcp.TransportSSE},
	} {
		t.Run(tc.name, func(t *testing.T) {
			captured := captureMCPLaunch(t, true, func(options *Options) {
				options.StrictMCPConfig = true
				options.MCPServers = []mcp.Server{{
					Name:      "remote",
					Transport: tc.transport,
					URL:       "https://example.invalid/mcp",
					Headers:   []mcp.NamedValue{mcp.Literal("Authorization", "Bearer ${REMOTE_TOKEN}")},
				}}
			})

			wantArgv := append(append([]string(nil), baseInteractionArgs...), "--await-initialize", "--strict-mcp-config")
			require.Equal(t, wantArgv, captured.Argv)
			require.JSONEq(t, `{"remote":{"headers":{"Authorization":"Bearer ${REMOTE_TOKEN}"},"type":"`+string(tc.transport)+`","url":"https://example.invalid/mcp"}}`, string(captured.Init.Request.MCPServers))
		})
	}
}

func TestExternalMCPFilesBecomeInitializeMaps(t *testing.T) {
	options := fixtureOptions(t, "echo")
	options.MCPFiles = fstest.MapFS{
		"env":     {Data: []byte("TOKEN='synthetic-env'\nEMPTY=''\n")},
		"headers": {Data: []byte("AUTH='Bearer synthetic-header'\n")},
	}
	options.MCPServers = []mcp.Server{
		{
			Name: "local", Transport: mcp.TransportStdio, Command: "fixture-mcp",
			EnvFrom: []mcp.ImportSource{{FileRef: &mcp.FileRef{Path: "env"}}},
		},
		{
			Name: "remote", Transport: mcp.TransportHTTP, URL: "https://example.invalid/mcp",
			Headers: []mcp.NamedValue{{
				Name: "Authorization",
				ValueFrom: &mcp.ValueSource{FileKeyRef: &mcp.FileKeyRef{
					Path: "headers", Key: "AUTH",
				}},
			}},
		},
	}
	captured := captureMCPLaunch(t, true, func(actual *Options) {
		actual.MCPFiles, actual.MCPServers = options.MCPFiles, options.MCPServers
	})
	require.Contains(t, captured.Argv, "--await-initialize")
	require.NotContains(t, strings.Join(captured.Argv, "\n"), "--mcp-config")
	require.NotContains(t, strings.Join(captured.Argv, "\n"), "synthetic")
	var servers map[string]struct {
		Env     map[string]string
		Headers map[string]string
	}
	require.NoError(t, json.Unmarshal(captured.Init.Request.MCPServers, &servers))
	require.Empty(t, servers["local"].Env["EMPTY"])
	require.Contains(t, servers["local"].Env, "EMPTY")
	require.ElementsMatch(t, []string{
		strings.Trim(servers["local"].Env["TOKEN"], "${}") + "=synthetic-env",
		strings.Trim(servers["remote"].Headers["Authorization"], "${}") + "=Bearer synthetic-header",
	}, captured.MCPEnv)

	_, err := NativeArgs(SessionOptions(options))
	require.ErrorIs(t, err, ErrInvalidInput)
	prepared, err := PrepareMCP(SessionOptions(options))
	require.NoError(t, err)
	args, err := NativeArgs(prepared)
	require.NoError(t, err)
	require.Contains(t, args, "--await-initialize")
	require.NotContains(t, strings.Join(args, "\n"), "--mcp-config")
	require.NotContains(t, strings.Join(args, "\n"), *prepared.MCPServers[1].Headers[0].Value)
}

func TestExternalMCPRejectsFileExpansionBeforeLaunch(t *testing.T) {
	const source = "secret-${AMBIENT}"
	options := fixtureOptions(t, "echo")
	options.CLIPath = filepath.Join(options.WorkDir, "must-not-exist")
	options.MCPFiles = fstest.MapFS{
		"headers": {Data: []byte("AUTHORIZATION='" + source + "'\n")},
	}
	options.MCPServers = []mcp.Server{{
		Name: "remote", Transport: mcp.TransportHTTP, URL: "https://example.invalid/mcp",
		HeadersFrom: []mcp.ImportSource{{FileRef: &mcp.FileRef{Path: "headers"}}},
	}}
	session, err := Open(t.Context(), SessionOptions(options))
	require.Nil(t, session)
	require.ErrorIs(t, err, ErrInvalidInput)
	require.ErrorContains(t, err, "file-backed headers contains Claude interpolation syntax")
	require.NotContains(t, err.Error(), source)

	options.MCPServers[0].Headers = []mcp.NamedValue{mcp.Literal("Authorization", "${AMBIENT}")}
	prepared, err := PrepareMCP(SessionOptions(options))
	require.NoError(t, err)
	require.Equal(t, options.Env, prepared.Env)
	require.Equal(t, "${AMBIENT}", *prepared.MCPServers[0].Headers[0].Value)
}

func TestExternalMCPMergesWithSDKMCPServers(t *testing.T) {
	captured := captureMCPLaunch(t, true, func(options *Options) {
		options.SDKMCPServers = []string{"fixture"}
		options.MCPServers = []mcp.Server{{
			Name:      "remote",
			Transport: mcp.TransportHTTP,
			URL:       "https://example.invalid/mcp",
		}}
	})

	require.Contains(t, captured.Argv, "--await-initialize")
	require.NotContains(t, strings.Join(captured.Argv, "\n"), "--mcp-config")
	require.JSONEq(t, `{"fixture":{"type":"sdk","name":"fixture"},"remote":{"type":"http","url":"https://example.invalid/mcp"}}`, string(captured.Init.Request.MCPServers))
}

func TestSDKMCPInitializeTransportDoesNotRequireExternalAcknowledgement(t *testing.T) {
	captured := captureMCPLaunch(t, false, func(options *Options) {
		options.SDKMCPServers = []string{"fixture"}
	})

	wantArgv := append(append([]string(nil), baseInteractionArgs...), "--await-initialize")
	require.Equal(t, wantArgv, captured.Argv)
	require.JSONEq(t, `{"fixture":{"type":"sdk","name":"fixture"}}`, string(captured.Init.Request.MCPServers))
}

func TestOpenStreamsSendsMCPInitialization(t *testing.T) {
	sdkToPeer, sdkToPeerWriter := io.Pipe()
	peerToSDK, peerToSDKWriter := io.Pipe()
	t.Cleanup(func() {
		_ = sdkToPeerWriter.Close()
		_ = peerToSDKWriter.Close()
		_ = sdkToPeer.Close()
		_ = peerToSDK.Close()
	})
	requests := make(chan struct {
		RequestID string
		Request   json.RawMessage
	}, 1)
	go func() {
		line, err := bufio.NewReader(sdkToPeer).ReadBytes('\n')
		if err != nil {
			return
		}
		var frame struct {
			RequestID string          `json:"request_id"`
			Request   json.RawMessage `json:"request"`
		}
		if json.Unmarshal(line, &frame) != nil {
			return
		}
		requests <- struct {
			RequestID string
			Request   json.RawMessage
		}{frame.RequestID, frame.Request}
		_, _ = fmt.Fprintf(peerToSDKWriter,
			`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"mcp_servers_applied":true}}}`+"\n",
			frame.RequestID,
		)
		_, _ = io.Copy(io.Discard, sdkToPeer)
	}()

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	session, err := OpenStreams(ctx, SessionOptions{
		WorkDir:         t.TempDir(),
		Env:             processenv.Complete(nil),
		SDKMCPServers:   []string{"host"},
		MCPServers:      []mcp.Server{{Name: "remote", Transport: mcp.TransportHTTP, URL: "https://example.invalid/mcp"}},
		StrictMCPConfig: true,
	}, StreamTransport{Reader: peerToSDK, Writer: sdkToPeerWriter})
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Abort() })

	select {
	case frame := <-requests:
		var request struct {
			Subtype    string          `json:"subtype"`
			MCPServers json.RawMessage `json:"mcpServers"`
		}
		require.NoError(t, json.Unmarshal(frame.Request, &request))
		require.Equal(t, "initialize", request.Subtype)
		require.JSONEq(t, `{"host":{"type":"sdk","name":"host"},"remote":{"type":"http","url":"https://example.invalid/mcp"}}`, string(request.MCPServers))
	case <-ctx.Done():
		t.Fatal("OpenStreams did not send MCP initialization")
	}
}

func TestExternalMCPInitializeTransport(t *testing.T) {
	const token = "synthetic-header-transport-check"
	for _, operation := range []string{"open", "resume"} {
		t.Run(operation, func(t *testing.T) {
			options := fixtureOptions(t, "echo")
			capture := filepath.Join(options.WorkDir, "mcp-capture.json")
			options.Env = options.Env.WithOverrides(
				"CLAUDE_GO_FIXTURE_VERSION=2.1.341 (Claude Code)",
				"CLAUDE_GO_FIXTURE_MCP_ACK=true",
				"CLAUDE_GO_CAPTURE="+capture,
			)
			options.StrictMCPConfig = true
			options.SDKMCPServers = []string{"host"}
			options.MCPServers = []mcp.Server{
				{Name: "local", Transport: mcp.TransportStdio, Command: "fixture", Args: []string{"--stdio"}},
				{
					Name: "remote", Transport: mcp.TransportHTTP, URL: "https://example.invalid/mcp",
					Headers: []mcp.NamedValue{mcp.Literal("Authorization", "Bearer "+token)},
				},
			}
			if operation == "resume" {
				options.ResumeID = "previous-session"
			}
			session, err := Open(t.Context(), SessionOptions(options))
			require.NoError(t, err)
			t.Cleanup(func() { _ = session.Abort() })
			data, err := os.ReadFile(capture)
			require.NoError(t, err)
			var captured struct {
				Argv                  []string
				StartupFailureResults string
				Init                  struct {
					Type    string
					Request struct {
						Subtype       string
						MCPServers    json.RawMessage
						SDKMCPServers []string
					}
				}
			}
			require.NoError(t, json.Unmarshal(data, &captured))
			for _, arg := range captured.Argv {
				if strings.Contains(arg, token) {
					t.Fatal("the MCP credential appeared in argv")
				}
			}
			require.Contains(t, captured.Argv, "--await-initialize")
			require.Contains(t, captured.Argv, "--strict-mcp-config")
			require.NotContains(t, strings.Join(captured.Argv, "\n"), "--mcp-config")
			if operation == "resume" {
				require.Contains(t, captured.Argv, "--resume=previous-session")
				require.Equal(t, "1", captured.StartupFailureResults)
			} else {
				require.Empty(t, captured.StartupFailureResults)
			}
			require.Equal(t, "control_request", captured.Init.Type)
			require.Equal(t, "initialize", captured.Init.Request.Subtype)
			require.Empty(t, captured.Init.Request.SDKMCPServers)
			require.JSONEq(t, `{"host":{"type":"sdk","name":"host"},"local":{"type":"stdio","command":"fixture","args":["--stdio"]},"remote":{"type":"http","url":"https://example.invalid/mcp","headers":{"Authorization":"Bearer [redacted]"}}}`, strings.ReplaceAll(string(captured.Init.Request.MCPServers), token, "[redacted]"))
			require.NoError(t, session.Close())
			for {
				received, err := session.Receive(t.Context())
				if err != nil {
					require.ErrorIs(t, err, io.EOF)
					break
				}
				if strings.Contains(string(received.Raw), token) {
					t.Fatal("the MCP credential appeared in a received event")
				}
			}
		})
	}
}

func TestExternalMCPInitializeRequiresAcknowledgment(t *testing.T) {
	for _, example := range []struct{ name, ack string }{
		{"missing", ""}, {"false", "false"}, {"null", "null"}, {"not a boolean", `"true"`},
	} {
		t.Run(example.name, func(t *testing.T) {
			options := fixtureOptions(t, "echo")
			capture := filepath.Join(options.WorkDir, "mcp-capture.json")
			options.Env = options.Env.WithOverrides(
				"CLAUDE_GO_FIXTURE_VERSION=2.1.341 (Claude Code)",
				"CLAUDE_GO_FIXTURE_MCP_ACK="+example.ack,
				"CLAUDE_GO_CAPTURE="+capture,
			)
			options.MCPServers = []mcp.Server{{Name: "fixture", Transport: mcp.TransportStdio, Command: "fixture"}}
			session, err := Open(t.Context(), SessionOptions(options))
			if session != nil {
				t.Cleanup(func() { _ = session.Abort() })
			}
			require.Nil(t, session)
			require.ErrorIs(t, err, ErrProtocol)
			require.ErrorContains(t, err, "mcp_servers_applied")
			data, err := os.ReadFile(capture)
			require.NoError(t, err)
			var captured struct{ Argv []string }
			require.NoError(t, json.Unmarshal(data, &captured))
			require.Contains(t, captured.Argv, "--await-initialize")
			require.NotContains(t, strings.Join(captured.Argv, "\n"), "--mcp-config")
		})
	}
}

func TestExternalMCPInitializeRejectsWithoutExposingConfig(t *testing.T) {
	const token = "synthetic-rejected-mcp-credential"
	options := fixtureOptions(t, "init_error_echo")
	options.Env = options.Env.WithOverrides("CLAUDE_GO_FIXTURE_VERSION=2.1.341 (Claude Code)")
	options.MCPServers = []mcp.Server{
		{
			Name: "fixture", Transport: mcp.TransportHTTP, URL: "https://example.invalid/mcp",
			Headers: []mcp.NamedValue{mcp.Literal("Authorization", "Bearer "+token)},
		},
	}
	session, err := Open(t.Context(), SessionOptions(options))
	if session != nil {
		t.Cleanup(func() { _ = session.Abort() })
	}
	require.Nil(t, session)
	var rejected *ControlError
	require.ErrorAs(t, err, &rejected)
	if strings.Contains(err.Error(), token) {
		t.Fatal("the MCP credential appeared in the startup error")
	}
	require.Empty(t, rejected.Raw)
	require.Equal(t, "initialize", rejected.Subtype)
}

func TestExternalMCPRejectsInvalidConfigurationBeforeLaunch(t *testing.T) {
	for _, tc := range []struct {
		name    string
		sdk     []string
		servers []mcp.Server
	}{
		{
			name:    "empty transport",
			servers: []mcp.Server{{Name: "server", Command: "fixture-mcp"}},
		},
		{
			name:    "unknown transport",
			servers: []mcp.Server{{Name: "server", Transport: mcp.Transport("oauth"), Command: "fixture-mcp"}},
		},
		{
			name:    "stdio missing command",
			servers: []mcp.Server{{Name: "server", Transport: mcp.TransportStdio}},
		},
		{
			name: "stdio with url",
			servers: []mcp.Server{{
				Name: "server", Transport: mcp.TransportStdio, Command: "fixture-mcp", URL: "https://example.invalid/mcp",
			}},
		},
		{
			name: "stdio with headers",
			servers: []mcp.Server{{
				Name: "server", Transport: mcp.TransportStdio, Command: "fixture-mcp", Headers: []mcp.NamedValue{mcp.Literal("Authorization", "secret")},
			}},
		},
		{
			name:    "http missing url",
			servers: []mcp.Server{{Name: "server", Transport: mcp.TransportHTTP}},
		},
		{
			name: "stdio with cwd",
			servers: []mcp.Server{{
				Name: "server", Transport: mcp.TransportStdio, Command: "fixture-mcp", Cwd: "/synthetic",
			}},
		},
		{
			name: "http with env headers",
			servers: []mcp.Server{{
				Name: "server", Transport: mcp.TransportHTTP, URL: "https://example.invalid/mcp",
				EnvHeaders: map[string]string{"X-API-Key": "API_KEY"},
			}},
		},
		{
			name: "http with bearer token environment variable",
			servers: []mcp.Server{{
				Name: "server", Transport: mcp.TransportHTTP, URL: "https://example.invalid/mcp",
				BearerTokenEnvVar: "TOKEN",
			}},
		},
		{
			name: "http with command",
			servers: []mcp.Server{{
				Name: "server", Transport: mcp.TransportHTTP, Command: "fixture-mcp", URL: "https://example.invalid/mcp",
			}},
		},
		{
			name: "http with args",
			servers: []mcp.Server{{
				Name: "server", Transport: mcp.TransportHTTP, Args: []string{"--stdio"}, URL: "https://example.invalid/mcp",
			}},
		},
		{
			name: "http with env",
			servers: []mcp.Server{{
				Name: "server", Transport: mcp.TransportHTTP, Env: []mcp.NamedValue{mcp.Literal("TOKEN", "secret")}, URL: "https://example.invalid/mcp",
			}},
		},
		{
			name: "sse with stdio fields",
			servers: []mcp.Server{{
				Name: "server", Transport: mcp.TransportSSE, Command: "fixture-mcp", Args: []string{"--stdio"}, Env: []mcp.NamedValue{mcp.Literal("TOKEN", "secret")}, URL: "https://example.invalid/mcp",
			}},
		},
		{
			name:    "empty name",
			servers: []mcp.Server{{Transport: mcp.TransportStdio, Command: "fixture-mcp"}},
		},
		{
			name:    "invalid UTF-8 name",
			servers: []mcp.Server{{Name: string([]byte{0xff}), Transport: mcp.TransportStdio, Command: "fixture-mcp"}},
		},
		{
			name: "duplicate external name",
			servers: []mcp.Server{
				{Name: "server", Transport: mcp.TransportStdio, Command: "first"},
				{Name: "server", Transport: mcp.TransportStdio, Command: "second"},
			},
		},
		{
			name:    "conflicts with SDK name",
			sdk:     []string{"server"},
			servers: []mcp.Server{{Name: "server", Transport: mcp.TransportStdio, Command: "fixture-mcp"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requireMCPLaunchRejected(t, tc.sdk, tc.servers)
		})
	}
}

func TestExternalMCPValidationDoesNotExposeSecretValues(t *testing.T) {
	const secret = "TOP-SECRET-MCP-VALUE"
	for _, tc := range []struct {
		name    string
		servers []mcp.Server
	}{
		{
			name: "stdio environment",
			servers: []mcp.Server{{
				Name: "server", Transport: mcp.TransportStdio, Command: "fixture-mcp",
				Env: []mcp.NamedValue{mcp.Literal("TOKEN", secret)}, URL: "https://example.invalid/mcp",
			}},
		},
		{
			name: "http headers",
			servers: []mcp.Server{{
				Name: "server", Transport: mcp.TransportHTTP, Command: "fixture-mcp",
				Headers: []mcp.NamedValue{mcp.Literal("Authorization", "Bearer "+secret)}, URL: "https://example.invalid/mcp",
			}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := requireMCPLaunchRejected(t, nil, tc.servers)
			require.NotContains(t, err.Error(), secret)
		})
	}
}

func TestExternalMCPOptionsCopyCallerData(t *testing.T) {
	args := []string{"--stdio"}
	env := []mcp.NamedValue{mcp.Literal("LOCAL_TOKEN", "${LOCAL_TOKEN}")}
	headers := []mcp.NamedValue{mcp.Literal("Authorization", "Bearer ${REMOTE_TOKEN}")}
	servers := []mcp.Server{
		{
			Name:      "local",
			Transport: mcp.TransportStdio,
			Command:   "fixture-mcp",
			Args:      args,
			Env:       env,
		},
		{
			Name:      "remote",
			Transport: mcp.TransportHTTP,
			URL:       "https://example.invalid/mcp",
			Headers:   headers,
		},
	}
	c := openFixture(t, "echo", func(options *Options) {
		options.Env = options.Env.WithOverrides("CLAUDE_GO_FIXTURE_MCP_ACK=true")
		options.MCPServers = servers
	})

	servers[0].Name = "changed"
	args[0] = "--changed"
	*env[0].Value = "changed"
	*headers[0].Value = "changed"
	servers[1].Name = "changed"

	require.Equal(t, "local", c.opts.MCPServers[0].Name)
	require.Equal(t, []string{"--stdio"}, c.opts.MCPServers[0].Args)
	require.Equal(t, "${LOCAL_TOKEN}", *c.opts.MCPServers[0].Env[0].Value)
	require.Equal(t, "remote", c.opts.MCPServers[1].Name)
	require.Equal(t, "Bearer ${REMOTE_TOKEN}", *c.opts.MCPServers[1].Headers[0].Value)
}

func requireMCPLaunchRejected(t *testing.T, sdk []string, servers []mcp.Server) error {
	t.Helper()
	opts := fixtureOptions(t, "echo")
	capture := filepath.Join(opts.WorkDir, "must-not-start.json")
	opts.CLIPath = filepath.Join(opts.WorkDir, "must-not-exist")
	opts.Env = opts.Env.WithOverrides("CLAUDE_GO_CAPTURE=" + capture)
	opts.SDKMCPServers = sdk
	opts.MCPServers = servers
	c, err := openTestInteraction(context.Background(), opts)
	require.Nil(t, c)
	require.ErrorIs(t, err, ErrInvalidInput)
	_, statErr := os.Stat(capture)
	require.ErrorIs(t, statErr, os.ErrNotExist)
	return err
}
