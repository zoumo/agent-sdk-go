package corpus

import (
	"errors"
	"path/filepath"
	"reflect"
	"slices"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
)

const (
	PiVersion            = "1.10.0"
	PiExtensionDirectory = "pi-extension"
	PiExtensionFilename  = "session.ts"
	PiExtensionRevision  = "64c965e1cc8171e62df96a248552271e31b264a8"
	PiExtensionSHA256    = "e4ebcd13a4251d116b4d7d3a96f4c701cfea563c664f83d27547f18476383b49"
	piPackage            = "@earendil-works/pi-coding-agent"

	pi160Version           = "1.6.0"
	pi160ExtensionRevision = "06cee197dfd031760d9a643eee9bcdecb4ceaeb0"
	pi160ExtensionSHA256   = "b57d1ad1c52c6bc5d45843127873e24e39b1727706fb1036a325107fca16c97d"
)

func IsPiExtensionCase(provider, caseID string) bool {
	return provider == "pi" && PiExtensionConfig(caseID) != nil
}

// PiExtensionIdentity describes the native stdio client and the exact extension
// used with the Pi executable. The RpcClient identity omits these fields.
func PiExtensionIdentity() tool.Object {
	return tool.Object{
		"package": piPackage, "version": PiVersion, "client": "native-stdio",
		"extensionRevision": PiExtensionRevision, "extensionSHA256": PiExtensionSHA256,
	}
}

// Previously sealed recordings retain their original SDK and extension pair.
func recordedPiVersion(version any) bool {
	return version == PiVersion || version == pi160Version
}

func recordedPiExtension(sdk tool.Object) bool {
	expected := PiExtensionIdentity()
	if sdk["version"] == pi160Version {
		expected["version"] = pi160Version
		expected["extensionRevision"] = pi160ExtensionRevision
		expected["extensionSHA256"] = pi160ExtensionSHA256
	}
	return reflect.DeepEqual(sdk, expected)
}

func PiExtensionConfig(caseID string) tool.Object {
	switch caseID {
	case "SDK-CASE-008", "SDK-CASE-009", "SDK-CASE-010", "SDK-CASE-011", "SDK-CASE-012":
		return tool.Object{"toolApproval": true, "interactionTimeoutMs": float64(30000)}
	case "SDK-CASE-013", "SDK-CASE-014":
		return tool.Object{"elicitation": true, "interactionTimeoutMs": float64(30000)}
	case "SDK-CASE-046", "SDK-CASE-047":
		return tool.Object{} // The driver supplies this run's private MCP endpoint.
	case "SDK-CASE-037", "SDK-CASE-038":
		return tool.Object{"inject": true}
	default:
		return nil
	}
}

// ValidatePiExtensionPlan checks sealed launch facts without opening the recorded
// path. Execution-time bytes are checked in the private record directory.
func ValidatePiExtensionPlan(plan tool.Object) error {
	if !IsPiExtensionCase(tool.Str(plan["provider"]), tool.Str(plan["caseId"])) {
		if plan["piExtension"] != nil {
			return errors.New("recording has an unexpected Pi extension identity")
		}
		return nil
	}
	sdk := tool.Obj(plan["piExtension"])
	if !recordedPiExtension(sdk) || plan["cliVersion"] != sdk["version"] {
		return errors.New("recording does not identify the pinned Pi runtime and extension")
	}
	args := tool.Strings(plan["args"])
	if PiMCPTransport(tool.Str(plan["caseId"])) != "" {
		builtin := PiMCPBuiltinArgs()
		if len(args) < len(builtin) || !slices.Equal(args[len(args)-len(builtin):], builtin) {
			return errors.New("pi: MCP recording does not load the required builtin extensions")
		}
		args = args[:len(args)-len(builtin)]
	}
	if len(args) < 3 || args[len(args)-2] != "-e" || !slices.Contains(args[:len(args)-2], "--no-extensions") {
		return errors.New("recording does not explicitly load the pinned Pi extension")
	}
	path := args[len(args)-1]
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || filepath.Base(path) != PiExtensionFilename ||
		filepath.Base(filepath.Dir(path)) != PiExtensionDirectory {
		return errors.New("recording Pi extension path differs from its private launch path")
	}
	return nil
}

// PiMCPBuiltinArgs loads Pi's MCP support after the SDK session extension.
func PiMCPBuiltinArgs() []string {
	return []string{"-e", "builtin:mcp", "-e", "builtin:codemode", "-e", "builtin:tool-search"}
}
