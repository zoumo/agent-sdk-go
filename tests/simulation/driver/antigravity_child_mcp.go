package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"regexp"

	native "github.com/zoumo/agent-sdk-go/client/antigravity"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/mocktest"
)

const childMCPMarker = "MCP_CHILD_APPROVAL_MARKER"

var childMCPIdentity = regexp.MustCompile(`^([0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}):([^:]+)$`)

type childMCPApproval struct {
	SessionID        string          `json:"sessionId"`
	ParentToolCallID string          `json:"parentToolCallId"`
	ChildSessionID   string          `json:"childSessionId"`
	ChildToolCallID  string          `json:"childToolCallId"`
	ToolCallID       string          `json:"toolCallId"`
	RequestID        json.RawMessage `json:"requestId"`
	OptionID         string          `json:"optionId"`
	Result           string          `json:"result"`
}

func acceptAntigravityChildMCP(ctx context.Context, mock *mocktest.Session, plan antigravityPlan, root string, out io.Writer) error {
	if plan.ChildHistoryConnection != "probe" {
		return errors.New("antigravity: child MCP approval requires a separate history connection")
	}
	if len(plan.Prompts) != 1 || plan.Model == "" || !filepath.IsAbs(plan.Project) {
		return errors.New("antigravity: invalid child MCP plan")
	}
	var proof childMCPApproval
	main, err := mock.NewRun(ctx, mocktest.RunOptions{Connection: "main"})
	if err != nil {
		return err
	}
	if err := proof.run(ctx, main, plan, root); err != nil {
		return err
	}
	probe, err := mock.NewRun(ctx, mocktest.RunOptions{Connection: "probe", ExecutionID: main.Start.ExecutionID})
	if err != nil {
		return err
	}
	if err := proof.run(ctx, probe, plan, root); err != nil {
		return err
	}
	if err := json.NewEncoder(out).Encode(proof); err != nil {
		return err
	}
	return writeAntigravityChecks(out, "origin", "answer", "result")
}

func (p *childMCPApproval) run(ctx context.Context, run *mocktest.Run, plan antigravityPlan, root string) (err error) {
	defer func() { err = finishAntigravityHistory(ctx, run, err) }()
	probe := run.Start.ConnectionID == "probe"
	// Strict replay can burst the full main turn without the recorded delays.
	options := native.ConnectionOptions{ElicitationForm: !probe, Limits: native.Limits{MaxPendingFrames: 512}}
	client, err := native.Attach(run.Writer, run.Reader, options)
	if err != nil {
		return err
	}
	defer func() {
		if err == nil {
			select {
			case <-run.FullConsumption():
			case <-run.Done():
			case <-ctx.Done():
				err = ctx.Err()
			}
		}
		err = errors.Join(err, client.Close())
	}()
	hello, err := client.Initialize(ctx, nil)
	if err != nil {
		return err
	}
	if _, err := client.Authenticate(ctx, "gemini-api-key"); err != nil {
		return err
	}
	if probe {
		if !hello.AgentCapabilities.LoadSession {
			return errors.New("antigravity: child history peer cannot load sessions")
		}
		return p.history(ctx, client, plan.Project)
	}
	session, err := client.NewSession(ctx, native.SessionOptions{Cwd: plan.Project, MCPServers: []native.MCPServer{{
		Name: "fixture", Command: "node", Args: []string{filepath.Join(plan.Project, "approval-fixture.mjs")}, Env: []native.NameValue{},
	}}})
	if err != nil {
		return err
	}
	p.SessionID = session.SessionID
	if _, err := client.SetSessionMode(ctx, p.SessionID, "default"); err != nil {
		return err
	}
	if _, err := client.SetSessionConfigOption(ctx, p.SessionID, "model", plan.Model); err != nil {
		return err
	}
	return p.turn(ctx, client, plan.Prompts[0], root)
}

func (p *childMCPApproval) turn(ctx context.Context, client *native.Client, prompt, root string) error {
	done := make(chan error, 1)
	go func() {
		_, err := client.Prompt(ctx, p.SessionID, []native.ContentBlock{{Type: "text", Text: prompt}}, native.PromptOptions{ObservationID: "child-mcp"})
		done <- err
	}()
	for {
		event, err := client.Receive(ctx)
		if err != nil {
			return err
		}
		if request := event.Permission; request != nil {
			if err := p.approve(ctx, request, root); err != nil {
				return err
			}
		}
		if u := event.Update; u != nil {
			if u.SessionID != p.SessionID {
				return errors.New("antigravity: unexpected root session identity")
			}
			if u.Name == "invoke_subagent" && u.Status == "completed" {
				if p.ParentToolCallID != "" || u.ToolCallID == "" {
					return errors.New("antigravity: expected one child invocation")
				}
				p.ParentToolCallID = u.ToolCallID
			}
			if p.ToolCallID != "" && u.ToolCallID == p.ToolCallID && u.Status == "completed" {
				if json.Unmarshal(u.RawOutput, &p.Result) != nil || p.Result != childMCPMarker {
					return errors.New("antigravity: incorrect approved child result")
				}
			}
		}
		if end := event.Prompt; end != nil {
			if err := <-done; err != nil {
				return err
			}
			if end.ID != "child-mcp" || end.Err != nil || end.Response.StopReason != "end_turn" || p.Result != childMCPMarker {
				return errors.New("antigravity: missing child approval result or root turn completion")
			}
			return nil
		}
	}
}

func childMarkerCall(u native.SessionUpdate) bool {
	input := u.RawInput
	if len(input) == 0 {
		input = u.Args
	}
	var args map[string]any
	if json.Unmarshal(input, &args) != nil || args == nil {
		return false
	}
	if u.Name == antigravityMCPTool {
		delete(args, "toolSummary")
		return len(args) == 0
	}
	arguments, ok := args["Arguments"].(map[string]any)
	return u.Name == "call_mcp_tool" && args["ServerName"] == "fixture" && args["ToolName"] == "read_marker" && ok && len(arguments) == 0
}

func (p *childMCPApproval) approve(ctx context.Context, request *native.PermissionRequest, root string) error {
	tool := request.ToolCall
	identity := childMCPIdentity.FindStringSubmatch(tool.ToolCallID)
	if p.ParentToolCallID == "" || p.ToolCallID != "" || request.SessionID != p.SessionID || identity == nil || identity[1] == p.SessionID || !childMarkerCall(tool) {
		return errors.New("antigravity: expected the delegated child marker permission")
	}
	p.ToolCallID, p.ChildSessionID, p.ChildToolCallID = tool.ToolCallID, identity[1], identity[2]
	for _, option := range request.Options {
		if option.Kind == "allow_once" {
			p.OptionID = option.ID
			break
		}
	}
	if err := request.Select(p.OptionID); err != nil {
		return err
	}
	if err := request.WaitSent(ctx); err != nil {
		return err
	}
	var rpc struct{ ID json.RawMessage }
	if err := json.Unmarshal(request.Raw, &rpc); err != nil {
		return err
	}
	id, err := recordedAntigravityApproval(root, p.ToolCallID, p.OptionID)
	if err != nil {
		return err
	}
	if string(id) != string(rpc.ID) {
		return errors.New("antigravity: child permission request ID mismatch")
	}
	p.RequestID = rpc.ID
	return nil
}

func (p *childMCPApproval) history(ctx context.Context, client *native.Client, cwd string) error {
	if _, err := client.LoadSession(ctx, p.ChildSessionID, native.SessionOptions{Cwd: cwd}); err != nil {
		return err
	}
	found := false
	for {
		event, err := client.Receive(ctx)
		if err != nil {
			return err
		}
		u := event.Update
		if u == nil || u.SessionID != p.ChildSessionID {
			return errors.New("antigravity: unexpected event in child history")
		}
		if u.ToolCallID == p.ChildToolCallID {
			var result string
			if !childMarkerCall(*u) || u.Status != "completed" || json.Unmarshal(u.RawOutput, &result) != nil || result != p.Result {
				return errors.New("antigravity: saved child tool identity or result mismatch")
			}
			found = true
		}
		if u.Name == "send_message" && u.Status == "completed" {
			var input struct{ Message, Recipient string }
			if !found || json.Unmarshal(u.RawInput, &input) != nil || input.Recipient != p.SessionID || input.Message != p.Result {
				return errors.New("antigravity: child did not send the approved result to the root")
			}
			return nil
		}
	}
}
