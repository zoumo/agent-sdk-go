package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	agentclaude "github.com/zoumo/agent-sdk-go/agent/claude"
	"github.com/zoumo/agent-sdk-go/client/claude"
	"github.com/zoumo/agent-sdk-go/processenv"
)

const (
	claudeCorePeerLog = "SDK_SIMULATION_CLAUDE_CORE_PEER_LOG"
	claudeCorePeerID  = "079b724a-0de5-4afd-9f43-842a0675b041"
)

// The frozen 031 wire exercise owns the provider-native closure. This check
// independently exercises the Go Core against a controlled process: Claude
// has no shared native process or other external resource at Core scope.
func verifyClaudeCoreStop(ctx context.Context, root string, observations io.Writer) (err error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	log := filepath.Join(root, "claude-core-peer.log")
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	var core agent.Core = agentclaude.New(agentclaude.Config{
		Launch:                 &agentclaude.LaunchOptions{Executable: executable, Env: processenv.Complete([]string{claudeCorePeerLog + "=" + log, "CLAUDE_CONFIG_DIR=" + root})},
		DisableContextSampling: true,
	})
	if _, err := core.Start(ctx); err != nil {
		return err
	}
	options := agent.OpenOptions{Cwd: root, PermissionPreset: agent.PermissionPresetManualReview}
	session, err := core.Open(ctx, options)
	if err != nil {
		var native *claude.Error
		if errors.As(err, &native) {
			return fmt.Errorf("controlled Claude open (%s): %w, stderr %q", native.Op, native.Err, native.Stderr)
		}
		return err
	}
	defer func() { err = errors.Join(err, session.Close(ctx)) }()
	if err := core.Stop(ctx); agent.CodeOf(err) != agent.ErrorFailedPrecondition {
		return fmt.Errorf("claude: Core Stop with an active session: %w", err)
	}
	if err := session.Close(ctx); err != nil {
		return err
	}
	if err := session.Wait(ctx); err != nil {
		return err
	}
	if err := core.Stop(ctx); err != nil {
		return err
	}
	if err := core.Stop(ctx); err != nil {
		return fmt.Errorf("repeat Claude Core Stop: %w", err)
	}
	_, startErr := core.Start(ctx)
	_, openErr := core.Open(ctx, options)
	_, resumeErr := core.Resume(ctx, agent.ResumeOptions{SessionID: session.ID(), OpenOptions: options})
	for _, operation := range []struct {
		name string
		err  error
	}{{"Start", startErr}, {"Open", openErr}, {"Resume", resumeErr}} {
		var closed *agent.Error
		if !errors.As(operation.err, &closed) || closed.Code != agent.ErrorClosed || closed.Reason != agent.ErrorReasonCoreStopped {
			return errors.Join(fmt.Errorf("claude: %s did not reject a stopped Core", operation.name), operation.err)
		}
	}
	data, err := os.ReadFile(log)
	if err != nil {
		return err
	}
	if string(data) != "version\nlaunch\neof\n" {
		return errors.New("claude: Core lifecycle did not close its only native session exactly once")
	}
	return json.NewEncoder(observations).Encode(map[string]any{
		"kind": "core-stopped", "sessionId": session.ID(),
		"shutdowns": 1, "repeatStop": true, "rejected": []string{"Start", "Open", "Resume"},
	})
}

func claudeCorePeer(in io.Reader, out io.Writer, log string, version bool) (err error) {
	audit, err := os.OpenFile(log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, audit.Close()) }()
	if version {
		if _, err := fmt.Fprintln(audit, "version"); err != nil {
			return err
		}
		_, err := fmt.Fprintln(out, "2.1.341 (Claude Code)")
		return err
	}
	if _, err := fmt.Fprintln(audit, "launch"); err != nil {
		return err
	}
	decoder, encoder := json.NewDecoder(in), json.NewEncoder(out)
	for _, step := range []string{"initialize", "claim_session", "get_settings"} {
		var request struct {
			ID      string `json:"request_id"`
			Request struct{ Subtype, CWD string }
		}
		if err := decoder.Decode(&request); err != nil {
			return err
		}
		if request.ID == "" || request.Request.Subtype != step {
			return fmt.Errorf("controlled Claude session expected %s", step)
		}
		var body any
		switch step {
		case "initialize":
			body = map[string]any{"current_permission_mode": "default"}
		case "claim_session":
			body = map[string]any{"status": "ok", "session_id": claudeCorePeerID, "cwd": request.Request.CWD}
		case "get_settings":
			body = json.RawMessage(`{"effective":{"sandbox":{"enabled":true,"failIfUnavailable":true,"allowUnsandboxedCommands":false}}}`)
		}
		if err := encoder.Encode(map[string]any{"type": "control_response", "response": map[string]any{
			"subtype": "success", "request_id": request.ID, "response": body,
		}}); err != nil {
			return err
		}
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return errors.Join(errors.New("controlled Claude session expected client EOF"), err)
	}
	_, err = fmt.Fprintln(audit, "eof")
	return err
}
