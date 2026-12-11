package replay

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/zoumo/agent-sdk-go/replay/internal/protocol/rawjson"
	"github.com/zoumo/agent-sdk-go/replay/internal/protocol/recording"
)

// claudeMCPCompatibility projects the 2.1.341 initialize payload onto
// recordings authored when Claude accepted MCP declarations in argv. It is
// deliberately limited to servers the recording itself demonstrates.
type claudeMCPCompatibility struct {
	servers map[string]claudeMCPServerKind
}

type claudeMCPServerKind uint8

const (
	claudeMCPUnknown claudeMCPServerKind = iota
	claudeMCPSDK
	claudeMCPExternal
)

func claudeMCPCompatibilityFor(document *recording.Document) *claudeMCPCompatibility {
	if document == nil || document.Provider != "claude" {
		return nil
	}
	servers := map[string]claudeMCPServerKind{}
	for _, frame := range document.Frames {
		wire := frame.Wire
		switch stringMember(wire, "type") {
		case "control_request":
			request := member(wire, "request")
			if frame.Direction == recording.ServerToClient && stringMember(request, "subtype") == "mcp_message" {
				if name := stringMember(request, "server_name"); name != "" {
					servers[name] = claudeMCPSDK
				}
			}
			if frame.Direction != recording.ClientToServer || stringMember(request, "subtype") != "initialize" {
				continue
			}
			list, ok := request.Member("sdkMcpServers")
			if !ok || list.Kind() != rawjson.Array {
				continue
			}
			for _, item := range list.Elements() {
				if name, err := item.String(); err == nil && name != "" {
					servers[name] = claudeMCPSDK
				}
			}
		case "assistant":
			content, ok := member(wire, "message").Member("content")
			if !ok || content.Kind() != rawjson.Array {
				continue
			}
			for _, block := range content.Elements() {
				if stringMember(block, "type") != "tool_use" {
					continue
				}
				server, ok := strings.CutPrefix(stringMember(block, "name"), "mcp__")
				if !ok {
					continue
				}
				server, _, ok = strings.Cut(server, "__")
				if !ok || server == "" {
					continue
				}
				if servers[server] == claudeMCPUnknown {
					servers[server] = claudeMCPExternal
				}
			}
		}
	}
	return &claudeMCPCompatibility{servers: servers}
}

// projectInitialization removes an additive mcpServers member from a live
// initialize when the recorded request predates that transport. The declaration
// must match a server recorded as SDK-hosted or exercised through an MCP tool
// name; unrelated declarations remain strict mismatches. The boolean result
// reports whether the projection applied and whether it declared an external
// server, which determines the historical acknowledgment projection.
func (c *claudeMCPCompatibility) projectInitialization(expected, actual rawjson.Value) (rawjson.Value, bool, bool, error) {
	if c == nil || stringMember(expected, "type") != "control_request" ||
		stringMember(member(expected, "request"), "subtype") != "initialize" {
		return actual, false, false, nil
	}
	recorded := member(expected, "request")
	if _, ok := recorded.Member("mcpServers"); ok {
		return actual, false, false, nil
	}
	configs, ok := member(actual, "request").Member("mcpServers")
	if !ok {
		return actual, false, false, nil
	}
	if configs.Kind() != rawjson.Object || len(configs.Keys()) == 0 {
		return rawjson.Value{}, false, false, errors.New("claude: initialization MCP projection is not a nonempty object")
	}
	external := false
	for _, name := range configs.Keys() {
		declaration, _ := configs.Member(name)
		switch c.servers[name] {
		case claudeMCPSDK:
			if !claudeSDKMCPDeclaration(name, declaration) {
				return rawjson.Value{}, false, false, fmt.Errorf("claude: initialization SDK MCP %q differs from the recording", name)
			}
		case claudeMCPExternal:
			if !claudeExternalMCPDeclaration(declaration) {
				return rawjson.Value{}, false, false, fmt.Errorf("claude: initialization external MCP %q differs from the recording", name)
			}
			external = true
		default:
			return rawjson.Value{}, false, false, fmt.Errorf("claude: initialization declares unrecorded MCP server %q", name)
		}
	}
	normalized, err := withoutMember(actual, "request", "mcpServers")
	if err != nil {
		return rawjson.Value{}, false, false, err
	}
	return normalized, true, external, nil
}

func claudeSDKMCPDeclaration(name string, declaration rawjson.Value) bool {
	if declaration.Kind() != rawjson.Object || len(declaration.Keys()) != 2 {
		return false
	}
	_, hasType := declaration.Member("type")
	_, hasName := declaration.Member("name")
	return hasType && hasName && stringMember(declaration, "type") == "sdk" &&
		stringMember(declaration, "name") == name
}

func claudeExternalMCPDeclaration(declaration rawjson.Value) bool {
	if declaration.Kind() != rawjson.Object {
		return false
	}
	switch stringMember(declaration, "type") {
	case "stdio":
		return stringMember(declaration, "command") != ""
	case "http", "sse":
		return stringMember(declaration, "url") != ""
	default:
		return false
	}
}

func withoutMember(value rawjson.Value, path ...string) (rawjson.Value, error) {
	if len(path) == 0 {
		return rawjson.Value{}, errors.New("claude: empty JSON member path")
	}
	decoder := json.NewDecoder(bytes.NewReader(value.Raw()))
	decoder.UseNumber()
	var root any
	if err := decoder.Decode(&root); err != nil {
		return rawjson.Value{}, err
	}
	object, ok := root.(map[string]any)
	if !ok {
		return rawjson.Value{}, errors.New("claude: JSON projection requires an object")
	}
	for _, key := range path[:len(path)-1] {
		object, ok = object[key].(map[string]any)
		if !ok {
			return rawjson.Value{}, fmt.Errorf("claude: JSON projection has no object %q", key)
		}
	}
	last := path[len(path)-1]
	if _, ok := object[last]; !ok {
		return rawjson.Value{}, fmt.Errorf("claude: JSON projection has no member %q", last)
	}
	delete(object, last)
	encoded, err := json.Marshal(root)
	if err != nil {
		return rawjson.Value{}, err
	}
	return rawjson.Parse(encoded)
}

func withMCPAppliedAck(value rawjson.Value) (rawjson.Value, error) {
	response := member(value, "response")
	if stringMember(response, "subtype") != "success" {
		return value, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(value.Raw()))
	decoder.UseNumber()
	var root map[string]any
	if err := decoder.Decode(&root); err != nil {
		return rawjson.Value{}, err
	}
	outer, ok := root["response"].(map[string]any)
	if !ok {
		return rawjson.Value{}, errors.New("claude: initialize response is not an object")
	}
	inner, ok := outer["response"].(map[string]any)
	if !ok {
		inner = map[string]any{}
		outer["response"] = inner
	}
	if _, exists := inner["mcp_servers_applied"]; exists {
		return value, nil
	}
	inner["mcp_servers_applied"] = true
	encoded, err := json.Marshal(root)
	if err != nil {
		return rawjson.Value{}, err
	}
	return rawjson.Parse(encoded)
}
