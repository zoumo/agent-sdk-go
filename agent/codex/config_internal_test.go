package agentcodex

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/codex"
	codextypes "github.com/zoumo/agent-sdk-go/client/codex/types"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestLaunchListenerReconnectReturnsDialFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	child := listenerProcess{exited: make(chan struct{})}
	_, err := child.dial(ctx, "unix", filepath.Join(t.TempDir(), "missing"), false)
	require.Error(t, err)
	require.NoError(t, ctx.Err())
}

func TestConfigInvalidEndpoint(t *testing.T) {
	for _, config := range []Config{
		{Connect: Endpoint("")},
		{Launch: &LaunchOptions{}, Connect: Endpoint("unix:///tmp/conflict")},
		{Connect: Endpoint("ws://example.org")},
		{Connect: Endpoint("unix://relative")},
		{Connect: Endpoint("wss://user@host")},
		{Connect: Endpoint("ws://localhost?")},
		{Connect: Endpoint("ws://localhost#")},
		{Connect: &ConnectOptions{URL: "ws://localhost", TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12}}},
		{Connect: &ConnectOptions{URL: "wss://example.org", TLSConfig: &tls.Config{InsecureSkipVerify: true}}},
		{Launch: &LaunchOptions{Listen: "ws://localhost:1234"}},
		{Launch: &LaunchOptions{Listen: "wss://127.0.0.1:1234"}},
		{Launch: &LaunchOptions{Args: []string{"--listen=x"}}},
		{Launch: &LaunchOptions{Args: []string{"--listen", "x"}}},
		{Launch: &LaunchOptions{Args: []string{"--stdio"}}},
		{Launch: &LaunchOptions{Args: []string{"--ws-auth", "x"}}},
		{Launch: &LaunchOptions{Args: []string{"--ws-token-file=x"}}},
	} {
		core := New(config)
		core.dial = func(context.Context) (*codex.Client, error) { t.Fatal("unexpected launch or dial"); return nil, nil }
		_, err := core.Start(t.Context())
		require.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
		require.NoError(t, core.Stop(t.Context()))
	}
}

func TestWebSocketConfigSnapshot(t *testing.T) {
	options := codex.WebSocketOptions{TLSConfig: &tls.Config{ServerName: "original", RootCAs: x509.NewCertPool(), MinVersion: tls.VersionTLS12}}
	options.Initialize.Capabilities = codextypes.Some(codextypes.InitializeCapabilities{ExperimentalAPI: codextypes.Some(false)})
	core := New(Config{Connect: &ConnectOptions{URL: "wss://example.org", TLSConfig: options.TLSConfig}, Initialize: options.Initialize})
	options.TLSConfig.ServerName = "mutated"
	frozen := core.config.(codex.WebSocketOptions)
	assert.Equal(t, "original", frozen.TLSConfig.ServerName)
	assert.NotSame(t, options.TLSConfig.RootCAs, frozen.TLSConfig.RootCAs)
	assert.False(t, core.experimentalAPI)
}

func TestNewCopiesNestedStdioConfiguration(t *testing.T) {
	original := codex.StdioOptions{
		Args: []string{"serve"},
		Env:  processenv.Declaration{Env: []processenv.NamedValue{processenv.Literal("MODE", "original")}},
		Initialize: codextypes.InitializeParams{
			ClientInfo: codextypes.ClientInfo{
				Name:    "agent-codex-test",
				Version: "1",
				UnknownFields: map[string]json.RawMessage{
					"clientFuture": json.RawMessage(`{"source":"original"}`),
				},
			},
			Capabilities: codextypes.Some(codextypes.InitializeCapabilities{
				Extensions: codextypes.Some(map[string]json.RawMessage{
					"future": json.RawMessage(`{"source":"original"}`),
				}),
				OptOutNotificationMethods: codextypes.Some([]string{"thread/started"}),
			}),
			UnknownFields: map[string]json.RawMessage{
				"initializeFuture": json.RawMessage(`{"source":"original"}`),
			},
		},
	}
	provider := New(Config{Launch: &LaunchOptions{Args: original.Args, Env: original.Env}, Initialize: original.Initialize})
	frozen := provider.config.(codex.StdioOptions)

	original.Args[0] = "mutated"
	*original.Env.Env[0].Value = "mutated"
	original.Initialize.ClientInfo.UnknownFields["clientFuture"] = json.RawMessage(`{"source":"mutated"}`)
	original.Initialize.UnknownFields["initializeFuture"] = json.RawMessage(`{"source":"mutated"}`)
	capabilities, ok := original.Initialize.Capabilities.Get()
	require.True(t, ok)
	extensions, ok := capabilities.Extensions.Get()
	require.True(t, ok)
	extensions["future"] = json.RawMessage(`{"source":"mutated"}`)
	optOut, ok := capabilities.OptOutNotificationMethods.Get()
	require.True(t, ok)
	optOut[0] = "mutated"

	assert.Equal(t, []string{"serve"}, frozen.Args)
	env, err := frozen.Env.Resolve([]string{})
	require.NoError(t, err)
	assert.Equal(t, []string{"MODE=original"}, env.Entries())
	assert.JSONEq(
		t,
		`{"source":"original"}`,
		string(frozen.Initialize.ClientInfo.UnknownFields["clientFuture"]),
	)
	assert.JSONEq(
		t,
		`{"source":"original"}`,
		string(frozen.Initialize.UnknownFields["initializeFuture"]),
	)
	frozenCapabilities, ok := frozen.Initialize.Capabilities.Get()
	require.True(t, ok)
	frozenExtensions, ok := frozenCapabilities.Extensions.Get()
	require.True(t, ok)
	assert.JSONEq(t, `{"source":"original"}`, string(frozenExtensions["future"]))
	frozenOptOut, ok := frozenCapabilities.OptOutNotificationMethods.Get()
	require.True(t, ok)
	assert.Equal(t, []string{"thread/started"}, frozenOptOut)
}

func TestInitializeCapabilitiesDefaultExperimentalAPI(t *testing.T) {
	explicitFalse := false
	tests := []struct {
		name         string
		capabilities codextypes.Optional[codextypes.InitializeCapabilities]
		want         bool
	}{
		{
			name: "omitted",
			want: true,
		},
		{
			name:         "null",
			capabilities: codextypes.Null[codextypes.InitializeCapabilities](),
			want:         true,
		},
		{
			name:         "empty object",
			capabilities: codextypes.Some(codextypes.InitializeCapabilities{}),
			want:         true,
		},
		{
			name: "explicit true",
			capabilities: codextypes.Some(codextypes.InitializeCapabilities{
				ExperimentalAPI: codextypes.Some(true),
			}),
			want: true,
		},
		{
			name: "explicit false",
			capabilities: codextypes.Some(codextypes.InitializeCapabilities{
				ExperimentalAPI: codextypes.Some(explicitFalse),
			}),
			want: false,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			params := codex.WithDefaultInitializeCapabilities(codextypes.InitializeParams{
				Capabilities: test.capabilities,
			})
			capabilities, ok := params.Capabilities.Get()
			require.True(t, ok)
			got, ok := capabilities.ExperimentalAPI.Get()
			require.True(t, ok)
			assert.Equal(t, test.want, got)
		})
	}
}

func TestSupportsAgentQuestionsHonorsExperimentalAPIFalse(t *testing.T) {
	for _, experimentalAPI := range []codextypes.Optional[bool]{{}, codextypes.Some(false)} {
		provider := New(Config{
			Initialize: codextypes.InitializeParams{
				Capabilities: codextypes.Some(codextypes.InitializeCapabilities{
					ExperimentalAPI: experimentalAPI,
				}),
			},
		})
		capabilities := providerCapabilities(provider.experimentalAPI)
		want := experimentalAPI.ValueOr(true)
		assert.Equal(t, want, capabilities.Tools.Elicitation)
		assert.Equal(t, want, capabilities.Tools.DynamicTools)
	}
}
