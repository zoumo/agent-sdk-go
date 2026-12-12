package agentcodex_test

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentcodex "github.com/zoumo/agent-sdk-go/agent/codex"
	"github.com/zoumo/agent-sdk-go/client/codex"
	codextypes "github.com/zoumo/agent-sdk-go/client/codex/types"
	"github.com/zoumo/agent-sdk-go/processenv"
)

const modernMCPLaunchArgsEnv = "AGENT_CODEX_MODERN_MCP_LAUNCH_ARGS"

func TestStdioConfigLaunchesAppServerWithModernMCP(t *testing.T) {
	for _, test := range []struct {
		name    string
		resume  bool
		extra   []string
		enabled bool
	}{
		{name: "open default arguments", enabled: true},
		{
			// A fresh provider process here exercises cold recovery.
			name:    "resume cold process caller arguments",
			resume:  true,
			extra:   []string{"--listen", "stdio://", "-c", "features.multi_agent=true"},
			enabled: true,
		},
		{
			name:  "open explicit disable",
			extra: []string{"--disable", "mcp_2026_07_28"},
		},
		{
			name:   "resume explicit config",
			resume: true,
			extra:  []string{"--config=features.mcp_2026_07_28=false"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			argsFile := t.TempDir() + "/args.json"
			provider := newModernMCPLaunchProvider(t, argsFile, "launch-args", test.extra)
			t.Cleanup(func() { assert.NoError(t, provider.Stop(context.Background())) })

			_, err := provider.Start(ctx)
			require.NoError(t, err)
			var session agent.Session
			if test.resume {
				session, err = provider.Resume(ctx, agent.ResumeOptions{
					SessionID:   "root-resume",
					OpenOptions: agent.OpenOptions{Cwd: "/synthetic"},
				})
			} else {
				session, err = provider.Open(ctx, agent.OpenOptions{Cwd: "/synthetic"})
			}
			require.NoError(t, err)
			require.NoError(t, session.Close(ctx))

			got := readModernMCPLaunchArgs(t, argsFile)
			require.NotEmpty(t, got)
			got = got[1:]
			wantPrefix := append([]string{"-test.run=^TestAgentCodexProtocolPeer$", "app-server"}, test.extra...)
			require.GreaterOrEqual(t, len(got), len(wantPrefix))
			assert.Equal(t, wantPrefix, got[:len(wantPrefix)])
			if test.enabled {
				assert.Equal(t, []string{"--enable", "mcp_2026_07_28"}, got[len(wantPrefix):])
			} else {
				assert.Equal(t, wantPrefix, got)
			}
		})
	}
}

func TestProviderWarmResumeKeepsModernMCPLaunch(t *testing.T) {
	// Open loads the thread, then Resume attaches to it without restarting the
	// app-server process, so only one modern-MCP launch is observable.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	argsFile := t.TempDir() + "/args.json"
	provider := newModernMCPLaunchProvider(t, argsFile, "launch-args-warm", nil)
	t.Cleanup(func() { assert.NoError(t, provider.Stop(context.Background())) })

	_, err := provider.Start(ctx)
	require.NoError(t, err)
	opened, err := provider.Open(ctx, agent.OpenOptions{Cwd: "/synthetic"})
	require.NoError(t, err)
	require.NoError(t, opened.Close(ctx))
	resumed, err := provider.Resume(ctx, agent.ResumeOptions{
		SessionID:   "root-resume",
		OpenOptions: agent.OpenOptions{Cwd: "/synthetic"},
	})
	require.NoError(t, err)
	require.NoError(t, resumed.Close(ctx))

	got := readModernMCPLaunchArgs(t, argsFile)
	require.NotEmpty(t, got)
	assert.Equal(t,
		[]string{"-test.run=^TestAgentCodexProtocolPeer$", "app-server", "--enable", "mcp_2026_07_28"},
		got[1:],
	)
}

func newModernMCPLaunchProvider(t *testing.T, argsFile, mode string, extra []string) *agentcodex.Core {
	t.Helper()
	executable, err := os.Executable()
	require.NoError(t, err)
	environment := make([]string, 0, len(os.Environ())+2)
	for _, entry := range os.Environ() {
		if strings.HasPrefix(entry, codexProtocolPeerMode+"=") ||
			strings.HasPrefix(entry, modernMCPLaunchArgsEnv+"=") {
			continue
		}
		environment = append(environment, entry)
	}
	environment = append(environment,
		codexProtocolPeerMode+"="+mode,
		modernMCPLaunchArgsEnv+"="+argsFile,
	)
	args := append([]string{"-test.run=^TestAgentCodexProtocolPeer$", "app-server"}, extra...)
	return agentcodex.New(agentcodex.Config{Connection: codex.StdioOptions{
		Executable: executable,
		Args:       args,
		Env:        processenv.Complete(environment),
		Initialize: codextypes.InitializeParams{
			ClientInfo: codextypes.ClientInfo{Name: "agent-codex-modern-mcp", Version: "1"},
		},
	}})
}

func readModernMCPLaunchArgs(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var args []string
	require.NoError(t, json.Unmarshal(raw, &args))
	return args
}
