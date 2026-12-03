package record

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	_ "embed"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/corpus"
)

//go:embed claude_mcp_fixture.cjs
var claudeMCPProgram []byte

type claudeMCPFixture struct {
	transport string
	receipt   string
	server    tool.Object
	process   *exec.Cmd
	done      chan error
}

func startClaudeMCPFixture(ctx context.Context, root, transport string) (*claudeMCPFixture, error) {
	node, err := tool.AbsoluteExecutable("node")
	if err != nil {
		return nil, err
	}
	program := filepath.Join(root, "claude-mcp-fixture.cjs")
	if err := os.WriteFile(program, claudeMCPProgram, 0o600); err != nil {
		return nil, err
	}
	fixture := &claudeMCPFixture{transport: transport, receipt: filepath.Join(root, "claude-mcp-calls.jsonl")}
	args := []string{program, transport, fixture.receipt}
	if transport == "stdio" {
		fixture.server = tool.Object{"type": "stdio", "command": node, "args": args}
		return fixture, nil
	}
	// close sends SIGTERM and waits for the fixture, including when ctx is canceled.
	cmd := exec.CommandContext(context.WithoutCancel(ctx), node, args...)
	cmd.Dir, cmd.Env = root, []string{}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdout.Close()
		return nil, err
	}
	fixture.process, fixture.done = cmd, make(chan error, 1)
	ready := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(stdout).ReadString('\n')
		ready <- strings.TrimSpace(line)
		fixture.done <- cmd.Wait()
	}()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case endpoint := <-ready:
		if endpoint != "" {
			fixture.server = tool.Object{"type": "http", "url": endpoint}
			return fixture, nil
		}
	case <-ctx.Done():
	case <-timer.C:
	}
	return nil, errors.Join(errors.New("claude: Streamable HTTP fixture did not start"), fixture.close())
}

func (f *claudeMCPFixture) close() error {
	if f.process == nil {
		return nil
	}
	err := f.process.Process.Signal(syscall.SIGTERM)
	if errors.Is(err, os.ErrProcessDone) {
		err = nil
	}
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case result := <-f.done:
		return errors.Join(err, result)
	case <-timer.C:
		_ = f.process.Process.Kill()
		return errors.Join(errors.New("claude: Streamable HTTP fixture did not stop cleanly"), <-f.done)
	}
}

func (f *claudeMCPFixture) seal(root string) error {
	var call corpus.ClaudeMCPCall
	if err := tool.ReadJSON(f.receipt, &call); err != nil {
		return fmt.Errorf("claude: external MCP fixture did not record exactly one tool call: %w", err)
	}
	call.Server = f.server
	if err := corpus.ValidateClaudeMCPCall(call, f.transport); err != nil {
		return err
	}
	return tool.WriteJSON(filepath.Join(root, corpus.ClaudeMCPReceipt), call)
}
