package claudesim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	agentclaude "github.com/zoumo/agent-sdk-go/agent/claude"
	"github.com/zoumo/agent-sdk-go/client/claude"
	"github.com/zoumo/agent-sdk-go/processenv"
	"github.com/zoumo/agent-sdk-go/replay"
)

// AdmissionResumePeerEnv selects the protocol-only worker in the simulation
// executable. The worker can open only a declared mock connection.
const AdmissionResumePeerEnv = "SDK_SIMULATION_CLAUDE_RESUME_PEER"

type admissionResumePeer struct {
	FailureModel                                string
	MCP                                         *admissionMCPPeer
	Fixture, ExecutionID, SessionID, Completion string
	RecordedVersion, ProbeVersion               string
	Workspace, Config, AppendInstruction        string
}

func runAdmissionResume(
	ctx context.Context, fixture, root string, opened admissionPhaseResult, phase admissionPhase, out *json.Encoder,
) (err error) {
	init, _, err := scanAdmissionInputs(phase.captureDir, phase.prompts, &phase)
	if err != nil {
		return err
	}
	phase.options.Initialize = &init
	if err := checkAdmissionArgs(phase); err != nil {
		return err
	}
	var manifest struct {
		Native struct{ Version string }
	}
	if err := readAdmissionJSON(filepath.Join(phase.captureDir, "manifest.json"), &manifest); err != nil {
		return err
	}
	if strings.TrimSpace(manifest.Native.Version) == "" || strings.ContainsAny(manifest.Native.Version, "\r\n") {
		return errors.New("recorded Claude resume omits its native launch version")
	}
	if !claude.SupportsSessionDataVersion(manifest.Native.Version) {
		return fmt.Errorf("recorded Claude resume version %q is outside supported session data versions", manifest.Native.Version)
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	peer := admissionResumePeer{
		Fixture: fixture, ExecutionID: opened.executionID, SessionID: opened.sessionID,
		RecordedVersion: manifest.Native.Version, ProbeVersion: claude.MinimumCLIVersion,
		Completion: filepath.Join(root, "claude-resume-consumed"),
		Workspace:  opened.host.Workspace, Config: opened.host.Config,
		AppendInstruction: phase.options.AppendSystemPrompt,
	}
	encoded, err := json.Marshal(peer)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var core agent.Core = agentclaude.New(agentclaude.Config{
		Launch:                 &agentclaude.LaunchOptions{Executable: executable, Env: processenv.Complete(append(opened.host.Env, AdmissionResumePeerEnv+"="+string(encoded)))},
		Initialize:             &init,
		DisableContextSampling: true,
		ChildDetailPolicy:      phase.options.ChildDetailPolicy,
	})
	if _, err := core.Start(ctx); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, core.Stop(context.WithoutCancel(ctx))) }()
	session, err := core.Resume(ctx, agent.ResumeOptions{
		SessionID: opened.sessionID,
		OpenOptions: agent.OpenOptions{
			Cwd: opened.host.Workspace, PermissionPreset: agent.PermissionPresetManualReview,
			AdditionalSystemPrompt: phase.options.AppendSystemPrompt,
		},
	})
	if err != nil {
		var native *claude.Error
		if errors.As(err, &native) {
			return fmt.Errorf("public Claude Core.Resume (%s): %w", native.Op, native.Err)
		}
		return err
	}
	defer func() { err = errors.Join(err, session.Close(context.WithoutCancel(ctx))) }()
	if session.ID() != opened.sessionID {
		return errors.New("claude: Core.Resume returned a different saved session ID")
	}
	stream, err := session.Events()
	if err != nil {
		return err
	}
	receipt, err := session.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{
		Text: &agent.ContentBlockText{Text: phase.prompts[0]},
	}}})
	if err != nil {
		return err
	}
	if receipt.Submission == "" || receipt.Acceptance.Sent == nil || !*receipt.Acceptance.Sent {
		return errors.New("claude: resumed Go SDK input was not completely written")
	}
	if err := checkAdmissionResumeEvents(ctx, stream, opened.sessionID, phase.wantResults[0], out); err != nil {
		return err
	}
	if err := waitAdmissionResumeConsumption(ctx, session, peer.Completion, peer.ExecutionID); err != nil {
		return err
	}
	if err := session.Close(ctx); err != nil {
		return err
	}
	return out.Encode(map[string]string{
		"kind": "ordinary-resume", "connection": "probe", "sessionId": opened.sessionID,
		"submissionId": receipt.Submission, "instruction": peer.AppendInstruction, "result": phase.wantResults[0],
	})
}

func waitAdmissionResumeConsumption(ctx context.Context, session agent.Session, path, executionID string) error {
	watch, cancel := context.WithCancel(ctx)
	defer cancel()
	ended := make(chan error, 1)
	go func() { ended <- session.Wait(watch) }()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		data, err := os.ReadFile(path)
		if err == nil {
			if string(data) != executionID {
				return errors.New("claude: strict resume consumed a different execution")
			}
			return nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case cause := <-ended:
			return errors.Join(errors.New("resumed Claude session closed before strict consumption"), cause)
		case <-ticker.C:
		}
	}
}

func checkAdmissionResumeEvents(ctx context.Context, stream agent.EventStream, sessionID, want string, out *json.Encoder) error {
	var reply strings.Builder
	running, idleAfterReply := false, false
	for !idleAfterReply {
		event, err := stream.Next(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if event.SessionID != sessionID || event.Replay != nil || event.Type() == agent.EventReplayCompleted {
			return errors.New("ordinary Claude Core.Resume delivered an event outside the current native session")
		}
		switch payload := event.Payload.(type) {
		case agent.SessionErrorPayload:
			return errors.New("claude: resumed SDK delivered an unsuccessful execution")
		case agent.AgentMessage:
			for _, block := range payload.Content {
				if block.Text != nil {
					reply.WriteString(block.Text.Text)
				}
			}
		case agent.StateUpdatePayload:
			if payload.State != agent.StateUnknown {
				running = running || payload.State == agent.StateRunning
				idleAfterReply = idleAfterReply || (running && reply.Len() != 0 && payload.State == agent.StateIdle)
			}
		}
		if err := out.Encode(struct {
			Connection string      `json:"connection"`
			Event      agent.Event `json:"event"`
		}{"probe", event}); err != nil {
			return err
		}
	}
	if strings.TrimSpace(reply.String()) != want {
		return errors.New("claude: resumed Go SDK did not deliver the continuation reply")
	}
	if !idleAfterReply {
		return errors.New("claude: resumed Go SDK did not return to idle after its new reply")
	}
	return nil
}

// RunAdmissionResumePeer bridges normal Claude process SDK I/O into one
// in-process Replay probe. Recorded session frames keep their sealed native
// version, while the probe advertises the oldest supported CLI so Replay
// exercises the production launch gate against historical session data. No
// actual Claude binary or service is started.
func RunAdmissionResumePeer(ctx context.Context, value string, args []string, stdin, stdout, stderr *os.File) (err error) {
	var peer admissionResumePeer
	if err := json.Unmarshal([]byte(value), &peer); err != nil {
		return err
	}
	if peer.FailureModel != "" {
		defer func() {
			if err != nil {
				_ = os.WriteFile(peer.Completion+".error", []byte(err.Error()), 0o600)
			}
		}()
	}
	if peer.MCP != nil {
		return peer.MCP.run(args, stdin, stdout)
	}
	if !claude.SupportsSessionDataVersion(peer.RecordedVersion) {
		return fmt.Errorf("claude: Replay resume recorded version %q is unsupported", peer.RecordedVersion)
	}
	if (len(args) == 1 || peer.FailureModel != "") && len(args) > 0 && args[len(args)-1] == "--version" {
		_, err := fmt.Fprintln(stdout, peer.ProbeVersion)
		return err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	if cwd != peer.Workspace || os.Getenv("CLAUDE_CONFIG_DIR") != peer.Config {
		return errors.New("claude: Core resume process did not use its saved-session workspace and config")
	}
	connection := "probe"
	if peer.FailureModel != "" {
		connection = "main"
		if err := checkFailureArgs(args, peer.FailureModel); err != nil {
			return err
		}
	} else {
		resume, err := admissionArgument(args, "--resume")
		if err != nil || resume != peer.SessionID {
			return errors.New("claude: Core did not pass the exact native resume ID")
		}
	}
	appendInstruction, err := admissionArgument(args, "--append-system-prompt")
	if err != nil || appendInstruction != peer.AppendInstruction {
		return errors.New("claude: Core did not pass the case's resume append instruction")
	}
	fixture, err := replay.Open(peer.Fixture)
	if err != nil {
		return err
	}
	run, err := fixture.StartMockAgent(ctx, replay.MockAgentOptions{
		Connection: connection, ExecutionID: peer.ExecutionID,
	}, replay.StartMockAgentStreams{Reader: stdin, Writer: stdout, Stderr: stderr})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, run.Abort()) }()
	if connection == "main" {
		peer.ExecutionID = run.Start.ExecutionID
		if err := os.WriteFile(peer.Completion+".id", []byte(peer.ExecutionID), 0o600); err != nil {
			return err
		}
	} else if run.Start.ExecutionID != peer.ExecutionID || run.Start.Workspace != peer.Workspace || run.Start.Config != peer.Config {
		return errors.New("claude: probe switched to a different Replay execution or storage")
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-run.Done():
	case <-run.FullConsumption():
		// Publish only after strict consumption. Core.Close then supplies EOF.
		path := peer.Completion + ".pending"
		if err := os.WriteFile(path, []byte(peer.ExecutionID), 0o600); err != nil {
			return err
		}
		if err := os.Rename(path, peer.Completion); err != nil {
			return err
		}
	}
	result, err := run.Wait(ctx)
	if err != nil {
		return err
	}
	if result.ConnectionStatus != replay.ConnectionStatusPassed || !result.ExecutionComplete || result.ExecutionStatus != replay.ExecutionStatusPassed {
		return errors.New("claude: probe did not finish strict consumption, EOF and cleanup")
	}
	return nil
}
