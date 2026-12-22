package claudesim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	agentclaude "github.com/zoumo/agent-sdk-go/agent/claude"
	"github.com/zoumo/agent-sdk-go/client/claude"
	"github.com/zoumo/agent-sdk-go/client/claude/types"
	"github.com/zoumo/agent-sdk-go/processenv"
	"github.com/zoumo/agent-sdk-go/replay"
)

func checkFailureArgs(args []string, model string) error {
	for flag, want := range map[string]string{"--max-turns": "1", "--tools": "Read", "--allowedTools": "Read(./sample.txt)", "--model": model, "--resume": ""} {
		got, err := admissionArgument(args, flag)
		if err != nil || got != want {
			return fmt.Errorf("claude: execution failure launch differs at %s", flag)
		}
	}
	if !slices.Contains(args, "--await-claim") {
		return errors.New("claude: execution failure requires a claimed session")
	}
	return nil
}

// AcceptExecutionFailure runs the public Core against a single strict main peer.
// The child owns the mock execution, so the parent reads its sealed report after Close.
func AcceptExecutionFailure(ctx context.Context, root, fixtureDir, workspace string, policy claude.ChildDetailPolicy) (id string, err error) {
	fixture, err := replay.Open(fixtureDir)
	if err != nil {
		return "", err
	}
	if fixture.AgentType != "claude" || fixture.Tool.Source != replay.ToolSourceEmbedded || fixture.Current == nil || !slices.Equal(fixture.Current.Connections, []string{"main"}) {
		return "", errors.New("claude: expected one embedded main connection")
	}
	var plan struct {
		DriverProfile, Model, CLIVersion string
		Args                             []string
		Prompts                          []string
	}
	if err := readAdmissionJSON(filepath.Join(root, "plan.json"), &plan); err != nil {
		return "", err
	}
	if plan.DriverProfile != "execution-failure" || plan.Model == "" || len(plan.Prompts) != 1 || plan.Prompts[0] == "" {
		return "", errors.New("claude: expected a single execution failure input")
	}
	if err := checkFailureArgs(plan.Args, plan.Model); err != nil {
		return "", err
	}
	raw, err := os.Open(filepath.Join(root, "raw", "raw.jsonl"))
	if err != nil {
		return "", err
	}
	defer raw.Close()
	var first struct {
		Direction string
		Wire      struct{ Request json.RawMessage }
	}
	if err := json.NewDecoder(raw).Decode(&first); err != nil {
		return "", err
	}
	init, err := decodeInitialize(first.Wire.Request)
	if err != nil {
		return "", err
	}
	// Core freezes the physical cwd before launch. Starting the mock rebinds
	// the route symlink, so claim the same directory the child inherited.
	workspace, err = filepath.EvalSymlinks(workspace)
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(root, "claude-failure-")
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	peer := admissionResumePeer{
		Fixture: fixtureDir, Workspace: workspace, Config: dir, FailureModel: plan.Model,
		RecordedVersion: plan.CLIVersion, ProbeVersion: plan.CLIVersion, Completion: filepath.Join(dir, "consumed"),
	}
	defer func() {
		if err != nil {
			if detail, readErr := os.ReadFile(peer.Completion + ".error"); readErr == nil {
				err = errors.Join(err, fmt.Errorf("claude failure peer: %s", detail))
			}
		}
	}()
	encoded, err := json.Marshal(peer)
	if err != nil {
		return "", err
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	out, err := os.OpenFile(filepath.Join(root, "deliveries.jsonl"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, out.Close()) }()
	core := agentclaude.New(agentclaude.Config{
		Initialize: &init, DisableContextSampling: true, ChildDetailPolicy: policy,
		Launch: &agentclaude.LaunchOptions{
			Executable: exe, Dir: workspace,
			Env:  processenv.Complete([]string{"PWD=" + workspace, "CLAUDE_CONFIG_DIR=" + dir, "HOME=" + dir, "TMPDIR=" + dir, AdmissionResumePeerEnv + "=" + string(encoded)}),
			Args: []string{"--max-turns", "1", "--tools=Read", "--allowedTools=Read(./sample.txt)"},
		},
	})
	if _, err := core.Start(ctx); err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, core.Stop(context.WithoutCancel(ctx))) }()
	session, err := core.OpenWithPermissions(ctx, agent.OpenOptions{Cwd: workspace, Config: agent.SessionConfig{Model: plan.Model}}, agentclaude.Permissions{})
	if err != nil {
		return "", err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err = errors.Join(err, session.Close(cleanup))
	}()
	data, err := os.ReadFile(peer.Completion + ".id")
	if err != nil {
		return "", err
	}
	id = string(data)
	stream, err := session.Events()
	if err != nil {
		return id, err
	}
	receipt, err := session.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: plan.Prompts[0]}}}})
	if err != nil {
		return id, err
	}
	if receipt.Result != agent.InputApplied || receipt.Submission == "" || receipt.Acceptance.Sent == nil || !*receipt.Acceptance.Sent {
		return id, errors.New("claude: execution failure input was not sent")
	}
	encoder := json.NewEncoder(out)
	if err := encoder.Encode(map[string]any{"connection": "main", "kind": "submission", "submission": receipt.Submission, "sent": *receipt.Acceptance.Sent, "sessionId": session.ID()}); err != nil {
		return id, err
	}
	if err := checkFailureEvents(ctx, stream, session.ID(), receipt.Submission, encoder); err != nil {
		var native *agent.Error
		if errors.As(err, &native) {
			return id, fmt.Errorf("claude execution failure (%s): %w", native.Reason, err)
		}
		return id, err
	}
	if err := waitAdmissionResumeConsumption(ctx, session, peer.Completion, id); err != nil {
		return id, err
	}
	if err := session.Close(ctx); err != nil {
		return id, err
	}
	if err := session.Wait(ctx); err != nil {
		return id, err
	}
	report, err := fixture.ExecutionReport(id)
	if err != nil {
		return id, err
	}
	if report.Status != replay.ExecutionStatusPassed {
		return id, errors.New("claude: execution failure replay did not pass")
	}
	return id, nil
}

func checkFailureEvents(ctx context.Context, stream agent.EventStream, session, submission string, out *json.Encoder) error {
	var running, read, failed bool
	var toolID, resultID, boundMessage string
	for {
		event, err := stream.Next(ctx)
		if err != nil {
			return err
		}
		if event.SessionID != session || event.Replay != nil {
			return errors.New("claude: unrelated execution failure event")
		}
		if err := out.Encode(map[string]any{"connection": "main", "kind": "execution-failure", "event": event}); err != nil {
			return err
		}
		var frame types.Event
		if event.Native != nil {
			if err := json.Unmarshal(event.Native.Raw, &frame); err != nil {
				return err
			}
			if msg := frame.Assistant; msg != nil {
				if frame.SessionID != session || frame.ParentToolUseID != nil || frame.AgentID != nil ||
					(frame.UserMessageUUID != nil && *frame.UserMessageUUID != submission) {
					return errors.New("claude: unrelated assistant frame")
				}
				if frame.UserMessageUUID != nil {
					boundMessage = msg.ID
				}
			}
			if result := frame.Result; result != nil {
				if !read || resultID != "" || frame.UUID == "" || frame.SessionID != session || frame.ParentToolUseID != nil || frame.AgentID != nil ||
					(frame.Origin != nil && frame.Origin.Kind != "human") || frame.UserMessageUUID == nil || *frame.UserMessageUUID != submission ||
					!result.IsError || result.Subtype != "error_max_turns" || result.TerminalReason != "max_turns" {
					return errors.New("claude: missing matching root max_turns failure")
				}
				resultID = frame.UUID
			}
		}
		meta, _ := event.Meta["claude"].(map[string]any)
		switch v := event.Payload.(type) {
		case agent.ToolCallPayload:
			if !running || toolID != "" || v.ToolName != "Read" || v.ToolCallID == "" ||
				frame.Assistant == nil || boundMessage == "" || frame.Assistant.ID != boundMessage ||
				(meta["userMessageUuid"] != nil && meta["userMessageUuid"] != submission) || meta["parentToolUseId"] != nil {
				return errors.New("claude: expected one root Read")
			}
			toolID = v.ToolCallID
		case agent.ToolResultPayload:
			if toolID == "" || read || v.ToolCallID != toolID || v.Status != "completed" {
				return errors.New("claude: root Read did not complete")
			}
			read = true
		case agent.SessionErrorPayload:
			if !running && v.Reason == "native_relationship_gap" {
				continue
			}
			if resultID == "" || failed || v.Reason != "native_result_error" || meta["uuid"] != resultID || meta["userMessageUuid"] != submission || meta["resultSubtype"] != "error_max_turns" || meta["terminalReason"] != "max_turns" {
				return errors.New("claude: unexpected execution error")
			}
			failed = true
		case agent.StateUpdatePayload:
			if v.State == agent.StateRunning && !running {
				running = true
				continue
			}
			if failed && v.PreviousState == agent.StateRunning && v.State == agent.StateIdle {
				return nil
			}
			return errors.New("claude: unexpected state transition before execution failure")
		}
	}
}
