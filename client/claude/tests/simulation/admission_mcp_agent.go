package claudesim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	agentclaude "github.com/zoumo/agent-sdk-go/agent/claude"
	"github.com/zoumo/agent-sdk-go/client/claude"
	"github.com/zoumo/agent-sdk-go/client/claude/types"
	"github.com/zoumo/agent-sdk-go/processenv"
)

// The historical client has already completed strict replay. Its wire contract
// predates claim_session and submission UUIDs. Exercise the real Agent adapter
// separately with controlled startup and the original post-input server frames.
type admissionMCPPeer struct {
	Capture, SessionID, Workspace, Prompt string
	RecordedCWD                           string
	Transport, Command, URL               string
	Args                                  []string
}

func projectAdmissionMCP(ctx context.Context, phase admissionPhase, opened admissionPhaseResult, out *json.Encoder) (err error) {
	var manifest struct{ Native struct{ CWD string } }
	if err := readAdmissionJSON(filepath.Join(phase.captureDir, "manifest.json"), &manifest); err != nil {
		return err
	}
	server := phase.options.MCPServers[0]
	peer := admissionMCPPeer{
		RecordedCWD: manifest.Native.CWD, Capture: filepath.Join(phase.captureDir, "raw.jsonl"), SessionID: opened.sessionID,
		Workspace: opened.host.Workspace, Prompt: phase.prompts[0],
		Transport: string(server.Transport), Command: server.Command, URL: server.URL, Args: server.Args,
	}
	encoded, err := json.Marshal(admissionResumePeer{MCP: &peer})
	if err != nil {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	core := agentclaude.New(agentclaude.Config{
		Launch:     &agentclaude.LaunchOptions{Executable: executable, Env: processenv.Complete(append(opened.host.Env, AdmissionResumePeerEnv+"="+string(encoded)))},
		Initialize: opened.initialize, DisableContextSampling: true, ChildDetailPolicy: phase.options.ChildDetailPolicy,
	})
	if _, err := core.Start(ctx); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, core.Stop(context.WithoutCancel(ctx))) }()
	session, err := core.OpenWithPermissions(ctx, agent.OpenOptions{Cwd: peer.Workspace, MCPServers: phase.options.MCPServers}, agentclaude.Permissions{})
	if err != nil {
		return fmt.Errorf("claude: open MCP projection: %w", err)
	}
	defer func() { err = errors.Join(err, session.Close(context.WithoutCancel(ctx))) }()
	if session.ID() != peer.SessionID {
		return errors.New("claude: MCP projection session differs")
	}
	stream, err := session.Events()
	if err != nil {
		return err
	}
	receipt, err := session.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: peer.Prompt}}}})
	if err != nil {
		return err
	}
	if receipt.Submission == "" || receipt.Acceptance.Sent == nil || !*receipt.Acceptance.Sent {
		return errors.New("claude: MCP input was not fully sent")
	}
	return phase.mcp.checkAgentEvents(ctx, stream, out)
}

func (m *admissionTool) checkAgentEvents(ctx context.Context, stream agent.EventStream, out *json.Encoder) error {
	var called, settled, running bool
	var reply strings.Builder
	for {
		event, err := stream.Next(ctx)
		if err != nil {
			return fmt.Errorf("claude: MCP event stream ended before idle: %w", err)
		}
		if event.SessionID != m.sessionID || event.Replay != nil {
			return errors.New("claude: unrelated MCP event")
		}
		if err := out.Encode(map[string]any{"connection": "main", "kind": "mcp-agent-projection", "event": event}); err != nil {
			return err
		}
		switch value := event.Payload.(type) {
		case agent.SessionErrorPayload:
			return fmt.Errorf("claude: MCP Agent execution failed: %s", value.Reason)
		case agent.ToolCallPayload:
			if called || value.ToolCallID != m.callID || value.ToolName != m.name || value.Provider != "mcp:fixture" {
				return errors.New("claude: Agent MCP call differs from native call")
			}
			called = true
		case agent.ToolResultPayload:
			if !called || settled || value.ToolCallID != m.callID || value.ToolName != m.name || value.Provider != "mcp:fixture" || value.Status != "completed" {
				return errors.New("claude: Agent MCP result did not settle the native call")
			}
			settled = true
		case agent.AgentMessage:
			for _, block := range value.Content {
				if block.Text != nil {
					reply.WriteString(block.Text.Text)
				}
			}
		case agent.StateUpdatePayload:
			running = running || value.State == agent.StateRunning
			if running && value.State == agent.StateIdle {
				if !settled || !strings.Contains(reply.String(), m.marker) {
					return errors.New("claude: MCP Agent execution lacks the settled call or service marker")
				}
				return nil
			}
		}
	}
}

func (p admissionMCPPeer) run(args []string, in io.Reader, out io.Writer) error {
	if len(args) == 1 && args[0] == "--version" {
		_, err := fmt.Fprintln(out, claude.MinimumCLIVersion)
		return err
	}
	decoder, encoder := json.NewDecoder(in), json.NewEncoder(out)
	for _, step := range []string{"initialize", "claim_session"} {
		var req struct {
			Type    string
			ID      string `json:"request_id"`
			Request struct {
				Subtype, CWD string
				MCPServers   map[string]struct {
					Type, Command, URL string
					Args               []string
				}
			}
		}
		if err := decoder.Decode(&req); err != nil {
			return err
		}
		if req.Type != "control_request" || req.Request.Subtype != step || req.ID == "" {
			return fmt.Errorf("claude: expected %s", step)
		}
		var body map[string]any
		if step == "initialize" {
			server := req.Request.MCPServers[admissionMCPServer]
			if len(req.Request.MCPServers) != 1 || server.Type != p.Transport || server.URL != p.URL || server.Command != p.Command || !slices.Equal(server.Args, p.Args) {
				return errors.New("claude: Agent declared a different MCP server")
			}
			body = map[string]any{"mcp_servers_applied": true}
		} else {
			if req.Request.CWD != p.Workspace {
				return errors.New("claude: MCP claim differs from workspace")
			}
			body = map[string]any{"status": "ok", "session_id": p.SessionID, "cwd": p.Workspace}
		}
		if err := encoder.Encode(map[string]any{"type": "control_response", "response": map[string]any{"request_id": req.ID, "subtype": "success", "response": body}}); err != nil {
			return err
		}
	}
	var input types.UserInput
	if err := decoder.Decode(&input); err != nil {
		return err
	}
	if input.UUID == nil || *input.UUID == "" || input.Message.Role != "user" || admissionText(input.Message.Content) != p.Prompt || input.ShouldQuery == nil || !*input.ShouldQuery {
		return errors.New("claude: Agent MCP submission differs from recording")
	}
	file, err := os.Open(p.Capture)
	if err != nil {
		return err
	}
	defer file.Close()
	frames := json.NewDecoder(file)
	started := false
	for {
		var frame struct {
			Direction string
			Wire      json.RawMessage
		}
		err := frames.Decode(&frame)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if !started {
			if frame.Direction == "c2s" {
				var header struct{ Type string }
				if err := json.Unmarshal(frame.Wire, &header); err != nil {
					return err
				}
				started = header.Type == "user"
			}
			continue
		}
		if frame.Direction != "s2c" {
			return errors.New("claude: unexpected extra MCP input")
		}
		var header struct {
			Type, Subtype, CWD string
			SessionID          string `json:"session_id"`
		}
		if err := json.Unmarshal(frame.Wire, &header); err != nil {
			return err
		}
		if header.Type == "system" && header.Subtype == "init" {
			if header.SessionID != p.SessionID || header.CWD == "" || header.CWD != p.RecordedCWD {
				return errors.New("claude: recorded MCP initialization differs from native launch")
			}
			var init map[string]json.RawMessage
			if err := json.Unmarshal(frame.Wire, &init); err != nil {
				return err
			}
			init["cwd"], err = json.Marshal(p.Workspace)
			if err != nil {
				return err
			}
			if err := encoder.Encode(init); err != nil {
				return err
			}
			continue
		}
		if err := encoder.Encode(frame.Wire); err != nil {
			return err
		}
	}
	if !started {
		return errors.New("claude: missing recorded MCP input")
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return errors.Join(errors.New("claude: unexpected Agent input after MCP turn"), err)
	}
	return nil
}
