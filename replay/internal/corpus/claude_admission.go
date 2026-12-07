package corpus

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"regexp"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
)

const ClaudeMCPReceipt = "claude-mcp.json"

const MCPProtocolVersion2026 = "2026-07-28"

func ClaudeAdmissionResume(plan tool.Object) bool {
	return plan["provider"] == "claude" && (plan["driverProfile"] == "ordinary-resume" || plan["driverProfile"] == "additional-system-prompt")
}

func ClaudeAdmissionMCP(plan tool.Object) string {
	if plan["provider"] != "claude" {
		return ""
	}
	switch plan["driverProfile"] {
	case "mcp-stdio":
		return "stdio"
	case "mcp-streamable-http":
		return "http"
	default:
		return ""
	}
}

type ClaudeMCPCall struct {
	Transport string             `json:"transport"`
	Tool      string             `json:"tool"`
	Marker    string             `json:"marker"`
	Server    tool.Object        `json:"server"`
	Evidence  *ClaudeMCPEvidence `json:"evidence,omitempty"`
}

type ClaudeMCPEvidence struct {
	ProtocolVersion      string `json:"protocolVersion"`
	Transport            string `json:"transport"`
	FirstMethod          string `json:"firstMethod"`
	FirstProtocolVersion string `json:"firstProtocolVersion"`
	CallProtocolVersion  string `json:"callProtocolVersion"`
	Marker               string `json:"marker"`
}

var (
	claudeMCPMarker   = regexp.MustCompile(`^REPLAY_MCP_[0-9a-f]{32}$`)
	claudeSessionUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

func ClaudeMCPArgs(args []string, server tool.Object) ([]string, error) {
	config, err := json.Marshal(tool.Object{"mcpServers": tool.Object{"fixture": server}})
	if err != nil {
		return nil, err
	}
	return append(args, "--mcp-config="+string(config), "--allowedTools=mcp__fixture__replay_token"), nil
}

func ValidateClaudeMCPCall(call ClaudeMCPCall, transport string) error {
	if call.Transport != transport || call.Tool != "replay_token" || !claudeMCPMarker.MatchString(call.Marker) || call.Server["type"] != transport {
		return errors.New("claude: external MCP receipt differs from its declared call")
	}
	if call.Evidence != nil && (call.Evidence.ProtocolVersion != MCPProtocolVersion2026 ||
		call.Evidence.Transport != transport || call.Evidence.Marker != call.Marker ||
		call.Evidence.FirstMethod == "" || call.Evidence.FirstMethod == "initialize" ||
		call.Evidence.FirstProtocolVersion != MCPProtocolVersion2026 ||
		call.Evidence.CallProtocolVersion != MCPProtocolVersion2026) {
		return errors.New("claude: external MCP evidence is not a modern protocol call")
	}
	if transport == "stdio" && len(call.Server) == 3 && filepath.IsAbs(tool.Str(call.Server["command"])) {
		args := tool.Strings(call.Server["args"])
		if len(args) == 3 && filepath.IsAbs(args[0]) && args[1] == "stdio" && filepath.IsAbs(args[2]) {
			return nil
		}
	}
	if transport == "http" && len(call.Server) == 2 {
		target, err := url.Parse(tool.Str(call.Server["url"]))
		if err == nil && target.Scheme == "http" && target.Hostname() == "127.0.0.1" && target.Port() != "" && target.Path == "/mcp" && target.User == nil && target.RawQuery == "" && target.Fragment == "" {
			return nil
		}
	}
	return errors.New("claude: external MCP receipt has an invalid fixture server")
}

// ClaudeAdmissionArgs derives per-connection launch arguments without changing
// the verifier plan or trusting the connection manifest's own argv as input.
func ClaudeAdmissionArgs(root string, plan tool.Object, probe bool) ([]string, error) {
	args := tool.Strings(plan["args"])
	if transport := ClaudeAdmissionMCP(plan); transport != "" {
		var call ClaudeMCPCall
		if err := tool.ReadJSON(filepath.Join(root, ClaudeMCPReceipt), &call); err != nil {
			return nil, err
		}
		if err := ValidateClaudeMCPCall(call, transport); err != nil {
			return nil, err
		}
		return ClaudeMCPArgs(args, call.Server)
	}
	if !probe || !ClaudeAdmissionResume(plan) {
		return args, nil
	}
	content, err := os.ReadFile(filepath.Join(root, "raw", "raw.jsonl"))
	if err != nil {
		return nil, err
	}
	var session string
	for row := range bytes.SplitSeq(bytes.TrimSuffix(content, []byte{'\n'}), []byte{'\n'}) {
		var envelope struct {
			Direction string
			Wire      tool.Object
		}
		if err := json.Unmarshal(row, &envelope); err != nil {
			return nil, err
		}
		wire := envelope.Wire
		if envelope.Direction != "s2c" || wire["type"] != "result" || tool.Str(wire["parent_tool_use_id"]) != "" {
			continue
		}
		id := tool.Str(wire["session_id"])
		if !claudeSessionUUID.MatchString(id) || session != "" || wire["subtype"] != "success" || wire["is_error"] != false {
			return nil, errors.New("claude: resume requires one successful result with a native session UUID")
		}
		session = id
	}
	if session == "" {
		return nil, errors.New("claude: resume setup did not produce a native session UUID")
	}
	return append(args,
		"--resume="+session,
		"--permission-mode=default",
		`--settings={"sandbox":{"enabled":true,"failIfUnavailable":true,"allowUnsandboxedCommands":false}}`,
	), nil
}
