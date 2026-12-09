package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/client/codex/types"
	"github.com/zoumo/agent-sdk-go/processenv"
)

const modernMCPLaunchArgsEnv = "CODEX_MODERN_MCP_LAUNCH_ARGS"

func TestModernMCPArgsDefaultAndExplicitChoices(t *testing.T) {
	for _, test := range []struct {
		name string
		args []string
		want []string
	}{
		{
			name: "default app server",
			args: []string{"app-server"},
			want: []string{"app-server", "--enable", "mcp_2026_07_28"},
		},
		{
			name: "caller arguments are preserved",
			args: []string{"app-server", "--listen", "stdio://", "-c", "model_reasoning_effort=\"high\""},
			want: []string{"app-server", "--listen", "stdio://", "-c", "model_reasoning_effort=\"high\"", "--enable", "mcp_2026_07_28"},
		},
		{
			name: "explicit enable",
			args: []string{"app-server", "--enable", modernMCPFeature},
			want: []string{"app-server", "--enable", modernMCPFeature},
		},
		{
			name: "explicit inline enable",
			args: []string{"app-server", "--enable=" + modernMCPFeature},
			want: []string{"app-server", "--enable=" + modernMCPFeature},
		},
		{
			name: "explicit disable",
			args: []string{"app-server", "--disable", modernMCPFeature},
			want: []string{"app-server", "--disable", modernMCPFeature},
		},
		{
			name: "explicit config",
			args: []string{"app-server", "-c", "features.mcp_2026_07_28=false"},
			want: []string{"app-server", "-c", "features.mcp_2026_07_28=false"},
		},
		{
			name: "explicit inline config",
			args: []string{"app-server", "--config=features.mcp_2026_07_28.enabled=false"},
			want: []string{"app-server", "--config=features.mcp_2026_07_28.enabled=false"},
		},
		{
			name: "attached config",
			args: []string{"app-server", "-cfeatures.mcp_2026_07_28=true"},
			want: []string{"app-server", "-cfeatures.mcp_2026_07_28=true"},
		},
		{
			name: "unrelated feature",
			args: []string{"app-server", "-c", "features.multi_agent=true"},
			want: []string{"app-server", "-c", "features.multi_agent=true", "--enable", "mcp_2026_07_28"},
		},
		{
			name: "not an app server",
			args: []string{"exec", "--enable", modernMCPFeature},
			want: []string{"exec", "--enable", modernMCPFeature},
		},
		{
			name: "positional separator",
			args: []string{"app-server", "value", "--", "--disable", modernMCPFeature},
			want: []string{"app-server", "value", "--enable", "mcp_2026_07_28", "--", "--disable", modernMCPFeature},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			original := slices.Clone(test.args)
			got := withModernMCPArgs(test.args)
			assert.Equal(t, test.want, got)
			assert.Equal(t, original, test.args, "the caller argument slice must not change")
		})
	}
}

func TestModernMCPStdioLaunchPassesFeatureFlag(t *testing.T) {
	executable, err := os.Executable()
	require.NoError(t, err)
	argsFile := filepath.Join(t.TempDir(), "args.json")
	environment := make([]string, 0, len(os.Environ())+1)
	for _, entry := range os.Environ() {
		if strings.HasPrefix(entry, modernMCPLaunchArgsEnv+"=") {
			continue
		}
		environment = append(environment, entry)
	}
	environment = append(environment, modernMCPLaunchArgsEnv+"="+argsFile)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client, err := NewStdio(ctx, StdioOptions{
		Executable: executable,
		Args:       []string{"-test.run=^TestModernMCPStdioLaunchPeer$", "app-server", "--listen", "stdio://"},
		Env:        processenv.Complete(environment),
		Initialize: types.InitializeParams{ClientInfo: types.ClientInfo{Name: "modern-mcp-launch", Version: "1"}},
	})
	require.NoError(t, err)
	require.NoError(t, client.Close())

	got := readModernMCPLaunchArgs(t, argsFile)
	require.NotEmpty(t, got)
	assert.Equal(t,
		[]string{"-test.run=^TestModernMCPStdioLaunchPeer$", "app-server", "--listen", "stdio://", "--enable", "mcp_2026_07_28"},
		got[1:],
	)
}

func TestStdioLaunchResolvesEnvironmentDeclaration(t *testing.T) {
	executable, err := os.Executable()
	require.NoError(t, err)
	dir := t.TempDir()
	argsFile, envFile := filepath.Join(dir, "args.json"), filepath.Join(dir, "peer.env")
	require.NoError(t, os.WriteFile(envFile, []byte("TARGET='"+argsFile+"'\n"), 0o600))
	options := StdioOptions{
		Executable: executable,
		Args:       []string{"-test.run=^TestModernMCPStdioLaunchPeer$", "app-server"},
		Env: processenv.Declaration{Env: []processenv.NamedValue{
			processenv.Literal("GORACE", "atexit_sleep_ms=0"),
			{Name: modernMCPLaunchArgsEnv, ValueFrom: &processenv.ValueSource{FileKeyRef: &processenv.FileKeyRef{Path: envFile, Key: "TARGET"}}},
		}},
		Initialize: types.InitializeParams{ClientInfo: types.ClientInfo{Name: "environment-launch", Version: "1"}},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	client, err := NewStdio(ctx, options)
	require.NoError(t, err)
	require.NoError(t, client.Close())
	require.FileExists(t, argsFile)
	require.NoError(t, os.Remove(argsFile))
	require.NoError(t, os.Remove(envFile))
	_, err = NewStdio(ctx, options)
	require.ErrorContains(t, err, "references an unreadable or invalid file")
	require.NoFileExists(t, argsFile)
}

func TestModernMCPStreamStartupDeclaration(t *testing.T) {
	require.NoError(t, validateStreamArgs([]string{
		"app-server", "--listen", "stdio://", "--enable", "mcp_2026_07_28",
	}))
	require.NoError(t, validateStreamArgs([]string{
		"app-server", "--disable=mcp_2026_07_28",
	}))
	require.Error(t, validateStreamArgs([]string{
		"app-server", "--enable", "another_feature",
	}))
}

// TestModernMCPStdioLaunchPeer records the child argv and completes the
// initialize exchange. It runs only in the process started by its parent test.
func TestModernMCPStdioLaunchPeer(t *testing.T) {
	argsFile := os.Getenv(modernMCPLaunchArgsEnv)
	if argsFile == "" {
		t.Skip("helper process")
	}
	raw, err := json.Marshal(os.Args)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(argsFile, raw, 0o600))

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		var message struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &message); err != nil {
			os.Exit(81)
		}
		if message.Method == "initialize" {
			fmt.Fprintf(os.Stdout, `{"id":%s,"result":{"userAgent":"synthetic","codexHome":"/synthetic","platformFamily":"unix","platformOs":"linux"}}`+"\n", message.ID)
		}
	}
	if err := scanner.Err(); err != nil {
		os.Exit(82)
	}
}

func readModernMCPLaunchArgs(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var args []string
	require.NoError(t, json.Unmarshal(raw, &args))
	return args
}
