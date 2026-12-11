package claudesim

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/zoumo/agent-sdk-go/client/claude"
	"github.com/zoumo/agent-sdk-go/client/claude/types"
	"github.com/zoumo/agent-sdk-go/mcp"
)

const admissionMCPServer = "fixture"

var admissionMCPMarker = regexp.MustCompile(`^REPLAY_MCP_[0-9a-f]{32}$`)

func checkAdmissionArgs(phase admissionPhase) error {
	// NativeArgs checks the public Go options without spawning a process.
	goArgs, err := claude.NativeArgs(phase.options)
	if err != nil {
		return err
	}
	captured, err := admissionNativeArgs(phase.captureDir)
	if err != nil {
		return err
	}
	for _, check := range []struct{ flag, value string }{
		{"--resume", phase.options.ResumeID},
		{"--append-system-prompt", phase.options.AppendSystemPrompt},
	} {
		got, err := admissionArgument(goArgs, check.flag)
		if err != nil || got != check.value {
			return fmt.Errorf("the Go Claude options did not encode %s exactly", check.flag)
		}
	}
	resume, err := admissionArgument(captured, "--resume")
	if err != nil || resume != phase.options.ResumeID {
		return errors.New("recorded launch used a different resume ID")
	}
	// Official SDK 0.3.293 sets the append instruction on initialize. The
	// public Go launcher encodes it as an argv option. Compare both to the
	// same independent case value, without rewriting the frozen wire request.
	appendArg, err := admissionArgument(captured, "--append-system-prompt")
	if err != nil || appendArg != "" {
		return errors.New("official Claude recording must not duplicate its initialize append")
	}
	initial := phase.options.Initialize
	if initial.AppendSystemPrompt != phase.options.AppendSystemPrompt ||
		(phase.options.AppendSystemPrompt != "" &&
			(initial.SystemPromptSnapshot == nil || *initial.SystemPromptSnapshot)) {
		return errors.New("official Claude initialize differs from the selected phase instruction")
	}
	if phase.mcp != nil {
		if admissionHasArgument(goArgs, "--mcp-config") {
			return errors.New("the Go external MCP options still use the historical argv transport")
		}
		if !admissionHasArgument(goArgs, "--await-initialize") {
			return errors.New("the Go external MCP options do not wait for initialization")
		}
		if len(phase.options.MCPServers) != 1 || phase.options.MCPServers[0].Name != admissionMCPServer ||
			string(phase.options.MCPServers[0].Transport) != phase.mcp.transport {
			return errors.New("the Go external MCP options differ from the recorded native configuration")
		}
	} else if admissionHasArgument(goArgs, "--mcp-config") {
		return errors.New("the Go Claude options unexpectedly include an MCP argv declaration")
	}
	return nil
}

func admissionHasArgument(args []string, name string) bool {
	for _, arg := range args {
		if arg == name || strings.HasPrefix(arg, name+"=") {
			return true
		}
	}
	return false
}

func admissionNativeArgs(dir string) ([]string, error) {
	var manifest struct {
		Native struct{ Args []string }
	}
	if err := readAdmissionJSON(filepath.Join(dir, "manifest.json"), &manifest); err != nil {
		return nil, err
	}
	if len(manifest.Native.Args) == 0 {
		return nil, errors.New("claude: recording omits native launch arguments")
	}
	return manifest.Native.Args, nil
}

func admissionArgument(args []string, name string) (string, error) {
	value := ""
	for index, arg := range args {
		if arg == "--" {
			break
		}
		var candidate string
		switch {
		case arg == name:
			if index+1 == len(args) || strings.HasPrefix(args[index+1], "--") {
				return "", fmt.Errorf("recorded option %s has no value", name)
			}
			candidate = args[index+1]
		case strings.HasPrefix(arg, name+"="):
			candidate = strings.TrimPrefix(arg, name+"=")
		default:
			continue
		}
		if value != "" || candidate == "" {
			return "", fmt.Errorf("duplicate or empty recorded option %s", name)
		}
		value = candidate
	}
	return value, nil
}

type admissionTool struct {
	transport string
	name      string
	marker    string
	callID    string
	sessionID string
	returned  bool
}

func admissionMCPPhase(phase admissionPhase, plan admissionPlan) (admissionPhase, error) {
	if len(phase.prompts) != 1 {
		return phase, errors.New("claude: MCP requires a single tool prompt")
	}
	transport := mcp.TransportStdio
	if plan.DriverProfile == "mcp-streamable-http" {
		transport = mcp.TransportHTTP
	}
	params := plan.Scenario.Parameters
	if params.MCPTransport != string(transport) || params.MCPTool != "replay_token" {
		return phase, errors.New("claude: MCP case transport or tool differs from the selected profile")
	}
	var receipt struct {
		Transport, Tool, Marker string
		Server                  json.RawMessage
		Evidence                *struct {
			ProtocolVersion      string `json:"protocolVersion"`
			Transport            string `json:"transport"`
			FirstMethod          string `json:"firstMethod"`
			FirstProtocolVersion string `json:"firstProtocolVersion"`
			CallProtocolVersion  string `json:"callProtocolVersion"`
			Marker               string `json:"marker"`
		} `json:"evidence"`
	}
	if err := readAdmissionJSON(filepath.Join(filepath.Dir(phase.captureDir), "claude-mcp.json"), &receipt); err != nil {
		return phase, err
	}
	if receipt.Transport != string(transport) || receipt.Tool != params.MCPTool ||
		!admissionMCPMarker.MatchString(receipt.Marker) ||
		strings.Contains(phase.prompts[0], receipt.Marker) {
		return phase, errors.New("invalid independent Claude MCP service receipt")
	}
	if receipt.Evidence != nil && (receipt.Evidence.ProtocolVersion != "2026-07-28" ||
		receipt.Evidence.Transport != receipt.Transport || receipt.Evidence.Marker != receipt.Marker ||
		receipt.Evidence.FirstMethod == "" || receipt.Evidence.FirstMethod == "initialize" ||
		receipt.Evidence.FirstProtocolVersion != "2026-07-28" ||
		receipt.Evidence.CallProtocolVersion != "2026-07-28") {
		return phase, errors.New("claude MCP service receipt is not a modern protocol call")
	}
	// Historical recordings carried external MCP configuration in argv. Read it
	// only to rebuild the isolated fixture; the product path never emits it.
	args, err := admissionNativeArgs(phase.captureDir)
	if err != nil {
		return phase, err
	}
	rawConfig, err := admissionArgument(args, "--mcp-config")
	if err != nil {
		return phase, err
	}
	var config struct {
		Servers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(rawConfig), &config); err != nil {
		return phase, err
	}
	declared, ok := config.Servers[admissionMCPServer]
	if !ok || len(config.Servers) != 1 || !sameJSON(declared, receipt.Server) {
		return phase, errors.New("recorded Claude MCP launcher differs from the isolated service")
	}
	var native struct {
		Type, Command, URL string
		Args               []string
	}
	if err := json.Unmarshal(declared, &native); err != nil || native.Type != receipt.Transport {
		return phase, errors.New("recorded Claude MCP launcher selected a different transport")
	}
	if transport == mcp.TransportHTTP {
		parsed, err := url.Parse(native.URL)
		if err != nil || parsed.Scheme != "http" || parsed.Hostname() != "127.0.0.1" ||
			parsed.Port() == "" || parsed.Path != "/mcp" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
			return phase, errors.New("claude: Streamable HTTP fixture must use an isolated loopback URL")
		}
	}
	phase.options.MCPServers = []mcp.Server{{
		Name: admissionMCPServer, Transport: transport, Command: native.Command, Args: native.Args, URL: native.URL,
	}}
	phase.mcp = &admissionTool{
		transport: string(transport),
		name:      "mcp__" + admissionMCPServer + "__" + receipt.Tool,
		marker:    receipt.Marker,
	}
	return phase, nil
}

func (m *admissionTool) observe(event *claude.Event) error {
	if event == nil || event.ParentToolUseID != nil {
		return nil
	}
	if event.Assistant != nil {
		for _, block := range event.Assistant.Content.Blocks {
			if block.ToolUse == nil {
				continue
			}
			call := block.ToolUse
			if call.Name != m.name || call.ID == "" || event.SessionID == "" || m.callID != "" {
				return errors.New("claude: emitted an extra or different MCP tool call")
			}
			m.callID, m.sessionID = call.ID, event.SessionID
		}
	}
	if event.User != nil {
		for _, block := range event.User.Content.Blocks {
			if block.ToolResult == nil {
				continue
			}
			result := block.ToolResult
			if m.callID == "" || result.ToolUseID != m.callID || event.SessionID != m.sessionID || m.returned || result.IsError {
				return errors.New("claude: MCP result did not settle the observed tool call")
			}
			var content types.Content
			if err := json.Unmarshal(result.Content, &content); err != nil {
				return err
			}
			if !strings.Contains(admissionText(content), m.marker) {
				return errors.New("claude: MCP result did not contain the service marker")
			}
			m.returned = true
		}
	}
	return nil
}

func (m *admissionTool) check(id string, prompt types.Content, reply string) error {
	if !m.returned || m.sessionID != id || strings.Contains(admissionText(prompt), m.marker) || !strings.Contains(reply, m.marker) {
		return errors.New("claude: MCP terminal did not demonstrate use of the external service result")
	}
	return nil
}
