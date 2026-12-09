package agentcodex

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/client/codex"
	codextypes "github.com/zoumo/agent-sdk-go/client/codex/types"
	"github.com/zoumo/agent-sdk-go/processenv"
)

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
	provider := New(Config{Stdio: original})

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

	assert.Equal(t, []string{"serve"}, provider.config.Args)
	env, err := provider.config.Env.Resolve([]string{})
	require.NoError(t, err)
	assert.Equal(t, []string{"MODE=original"}, env.Entries())
	assert.JSONEq(
		t,
		`{"source":"original"}`,
		string(provider.config.Initialize.ClientInfo.UnknownFields["clientFuture"]),
	)
	assert.JSONEq(
		t,
		`{"source":"original"}`,
		string(provider.config.Initialize.UnknownFields["initializeFuture"]),
	)
	frozenCapabilities, ok := provider.config.Initialize.Capabilities.Get()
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
		provider := New(Config{Stdio: codex.StdioOptions{
			Initialize: codextypes.InitializeParams{
				Capabilities: codextypes.Some(codextypes.InitializeCapabilities{
					ExperimentalAPI: experimentalAPI,
				}),
			},
		}})
		capabilities := providerCapabilities(provider.experimentalAPI)
		want := experimentalAPI.ValueOr(true)
		assert.Equal(t, want, capabilities.Tools.Elicitation)
		assert.Equal(t, want, capabilities.Tools.DynamicTools)
	}
}
