//go:build darwin || linux

package e2e_test

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/mcp"
)

type stdioReport struct {
	PID       int
	Directory string
	Label     string
}

func TestStdioFixture(t *testing.T) {
	report := os.Getenv("OPENCODE_TEST_REPORT")
	if report == "" {
		t.Skip("stdio subprocess only")
	}
	dir, err := os.Getwd()
	require.NoError(t, err)
	data, err := json.Marshal(stdioReport{os.Getpid(), dir, os.Getenv("MCP_LABEL")})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(report, data, 0o600))
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var req struct {
			ID     json.RawMessage
			Method string
			Params struct{ ProtocolVersion string }
		}
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &req))
		if req.ID == nil {
			continue
		}
		switch req.Method {
		case "initialize":
			fmt.Printf(`{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":%q,"capabilities":{"tools":{}},"serverInfo":{"name":"fixture","version":"1"}}}`+"\n", req.ID, req.Params.ProtocolVersion)
		case "tools/list":
			fmt.Printf(`{"jsonrpc":"2.0","id":%s,"result":{"tools":[]}}`+"\n", req.ID)
		default:
			fmt.Printf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"unknown method"}}`+"\n", req.ID)
		}
	}
}

func TestLiveStdioMCP(t *testing.T) {
	ctx, dir, client, core := liveServer(t)
	bin, err := os.Executable()
	require.NoError(t, err)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "tool dir"), 0o700))
	file := filepath.Join(filepath.Dir(dir), "values.env")
	opts := agent.OpenOptions{
		Cwd: dir, Config: agent.SessionConfig{Model: "magpie/group/free-worker"},
		MCPServers: []mcp.Server{{
			Name: "fixture", Transport: mcp.TransportStdio,
			Command: bin, Args: []string{"-test.run=^TestStdioFixture$"},
			EnvFrom: []mcp.ImportSource{{FileRef: &mcp.FileRef{Path: file}}},
		}},
	}
	var id string
	for _, label := range []string{"first", "rotated"} {
		report := filepath.Join(dir, label+".json")
		opts.MCPServers[0].Env = []mcp.NamedValue{mcp.Literal("OPENCODE_TEST_REPORT", report)}
		require.NoError(t, os.WriteFile(file, []byte("MCP_LABEL='"+label+"'\n"), 0o600))
		var s agent.Session
		if id == "" {
			s, err = core.Open(ctx, opts)
			require.NoError(t, err)
			id = s.ID()
		} else {
			opts.MCPServers[0].Cwd = "tool dir"
			s, err = core.Resume(ctx, agent.ResumeOptions{SessionID: id, OpenOptions: opts})
			require.NoError(t, err)
			require.Equal(t, id, s.ID())
		}
		t.Cleanup(func() { _ = s.Close(ctx) })
		data, err := os.ReadFile(report)
		require.NoError(t, err)
		var got stdioReport
		require.NoError(t, json.Unmarshal(data, &got))
		require.Equal(t, label, got.Label)
		require.DirExists(t, got.Directory)
		want, err := filepath.EvalSymlinks(filepath.Join(dir, opts.MCPServers[0].Cwd))
		require.NoError(t, err)
		actual, err := filepath.EvalSymlinks(got.Directory)
		require.NoError(t, err)
		require.Equal(t, want, actual)
		require.NoError(t, s.Close(ctx))
		servers, err := client.ListMCP(ctx, dir)
		require.NoError(t, err)
		require.Empty(t, servers)
		require.Positive(t, got.PID)
		require.Eventually(t, func() bool {
			return errors.Is(syscall.Kill(got.PID, 0), syscall.ESRCH)
		}, 5*time.Second, 50*time.Millisecond)
	}
}

func TestLiveStdioMCPFailure(t *testing.T) {
	ctx, dir, client, core := liveServer(t)
	_, err := core.Open(ctx, agent.OpenOptions{
		Cwd: dir, Config: agent.SessionConfig{Model: "magpie/group/free-worker"},
		MCPServers: []mcp.Server{{
			Name: "fixture", Transport: mcp.TransportStdio,
			Command: filepath.Join(dir, "missing-private-command"),
			Env:     []mcp.NamedValue{mcp.Literal("MCP_LABEL", "private-label")},
		}},
	})
	var failure *agent.OpenFailure
	require.ErrorAs(t, err, &failure)
	require.NotContains(t, err.Error(), "private")
	require.Equal(t, agent.ErrorUnavailable, agent.CodeOf(failure.Cause))
	require.True(t, failure.Released)
	servers, err := client.ListMCP(ctx, dir)
	require.NoError(t, err)
	require.Empty(t, servers)
}
