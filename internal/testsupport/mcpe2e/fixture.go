package mcpe2e

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/mcp"
)

type Evidence struct {
	ProtocolVersion      string `json:"protocolVersion"`
	Transport            string `json:"transport"`
	FirstMethod          string `json:"firstMethod"`
	FirstProtocolVersion string `json:"firstProtocolVersion"`
	CallProtocolVersion  string `json:"callProtocolVersion"`
	Marker               string `json:"marker"`
}

func (e Evidence) RequireModern(t *testing.T, transport, marker string) {
	t.Helper()
	require.Equal(t, "2026-07-28", e.ProtocolVersion)
	require.Equal(t, transport, e.Transport)
	require.NotEmpty(t, e.FirstMethod)
	require.NotEqual(t, "initialize", e.FirstMethod)
	require.Equal(t, "2026-07-28", e.FirstProtocolVersion)
	require.Equal(t, "2026-07-28", e.CallProtocolVersion)
	require.Equal(t, marker, e.Marker)
}

type MCPMode string

const (
	MCPDual   MCPMode = "dual"
	MCPModern MCPMode = "modern"
)

type ClaudeReceipt struct {
	Transport string    `json:"transport"`
	Tool      string    `json:"tool"`
	Marker    string    `json:"marker"`
	Evidence  *Evidence `json:"evidence"`
}

type AntigravityAudit struct {
	Evidence Evidence `json:"evidence"`
}

type Fixture struct {
	Server  mcp.Server
	Audit   string
	process *exec.Cmd
	done    chan error
	stderr  strings.Builder
}

func StartClaudeFixture(t *testing.T, root, transport string, mode MCPMode) *Fixture {
	t.Helper()
	require.NoError(t, os.MkdirAll(root, 0o700))
	if mode == "" {
		mode = MCPDual
	}
	node := requireNode(t)
	script := filepath.Join(repoRoot(t), "replay", "internal", "record", "claude_mcp_fixture.cjs")
	audit := filepath.Join(root, "claude-mcp-calls.jsonl")
	args := []string{script, transport, audit, string(mode)}
	if transport == string(mcp.TransportStdio) {
		return &Fixture{
			Server: mcp.Server{
				Name: "fixture", Transport: mcp.TransportStdio, Command: node, Args: args,
			},
			Audit: audit,
		}
	}
	return startHTTPFixture(t, root, node, "", args, audit)
}

func StartAntigravityFixture(t *testing.T, root, transport string, mode MCPMode) *Fixture {
	t.Helper()
	require.NoError(t, os.MkdirAll(root, 0o700))
	if mode == "" {
		mode = MCPDual
	}
	node := requireNode(t)
	fixture := filepath.Join(repoRoot(t), "replay", "drivers", "antigravity", "javascript", "mcp-fixture.mjs")
	audit := filepath.Join(root, "antigravity-mcp-audit.json")
	if transport == string(mcp.TransportStdio) {
		return &Fixture{
			Server: mcp.Server{
				Name: "fixture", Transport: mcp.TransportStdio, Command: node,
				Args: []string{fixture, audit, "replay-token", string(mode)},
			},
			Audit: audit,
		}
	}
	server := filepath.Join(repoRoot(t), "internal", "testsupport", "mcpe2e", "serve_antigravity_mcp.mjs")
	return startHTTPFixture(t, root, node, server, []string{fixture, audit, string(mode)}, audit)
}

func startHTTPFixture(t *testing.T, root, node, wrapper string, args []string, audit string) *Fixture {
	t.Helper()
	commandArgs := args
	if wrapper != "" {
		commandArgs = append([]string{wrapper}, args...)
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(context.WithoutCancel(ctx), node, commandArgs...)
	cmd.Dir = root
	cmd.Env = os.Environ()
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	fixture := &Fixture{Audit: audit, process: cmd, done: make(chan error, 1)}
	cmd.Stderr = &fixture.stderr
	require.NoError(t, cmd.Start())
	ready := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(stdout).ReadString('\n')
		ready <- strings.TrimSpace(line)
		fixture.done <- cmd.Wait()
	}()
	select {
	case endpoint := <-ready:
		require.True(t, strings.HasPrefix(endpoint, "http://127.0.0.1:"), endpoint+"\n"+fixture.stderr.String())
		fixture.Server = mcp.Server{Name: "fixture", Transport: mcp.TransportHTTP, URL: endpoint}
		t.Cleanup(func() { fixture.Close(t) })
		return fixture
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		t.Fatalf("MCP fixture HTTP server did not start: %v\n%s", ctx.Err(), fixture.stderr.String())
		return nil
	}
}

func (f *Fixture) Close(t *testing.T) {
	t.Helper()
	if f == nil || f.process == nil {
		return
	}
	err := f.process.Process.Signal(syscall.SIGTERM)
	if errors.Is(err, os.ErrProcessDone) {
		err = nil
	}
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case result := <-f.done:
		require.NoError(t, errors.Join(err, result), f.stderr.String())
		f.process = nil
	case <-timer.C:
		_ = f.process.Process.Kill()
		require.NoError(t, <-f.done)
		require.FailNow(t, "MCP fixture HTTP server did not stop cleanly")
	}
}

func (f *Fixture) ReadClaudeReceipts(t *testing.T) []ClaudeReceipt {
	t.Helper()
	file, err := os.Open(f.Audit)
	require.NoError(t, err)
	defer file.Close()
	var receipts []ClaudeReceipt
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		var receipt ClaudeReceipt
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &receipt))
		receipts = append(receipts, receipt)
	}
	require.NoError(t, scanner.Err())
	return receipts
}

func (f *Fixture) ReadAntigravityAudit(t *testing.T) AntigravityAudit {
	t.Helper()
	content, err := os.ReadFile(f.Audit)
	require.NoError(t, err)
	var audit AntigravityAudit
	require.NoError(t, json.Unmarshal(content, &audit))
	return audit
}

func requireNode(t *testing.T) string {
	t.Helper()
	node, err := exec.LookPath("node")
	require.NoError(t, err, "Node.js is required for the fixed MCP fixtures")
	require.True(t, filepath.IsAbs(node))
	return node
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
}
