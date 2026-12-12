package codex

import (
	"strings"

	"github.com/zoumo/agent-sdk-go/internal/codexbridge"
)

func init() {
	codexbridge.LaunchArgs = func(args []string, limits any) ([]string, error) {
		_, err := limits.(Limits).normalizedRemote()
		return withModernMCPArgs(args), err
	}
}

const modernMCPFeature = "mcp_2026_07_28"

// withModernMCPArgs enables the 2026-07-28 external MCP protocol on an
// SDK-launched app-server. A caller that already selected the feature through
// native arguments or config keeps that choice. Non-app-server invocations are
// returned unchanged.
func withModernMCPArgs(args []string) []string {
	if !invokesAppServer(args) || hasModernMCPChoice(args) {
		return args
	}
	end := len(args)
	for index, arg := range args {
		if arg == "--" {
			end = index
			break
		}
	}
	enabled := make([]string, 0, len(args)+2)
	enabled = append(enabled, args[:end]...)
	enabled = append(enabled, "--enable", modernMCPFeature)
	enabled = append(enabled, args[end:]...)
	return enabled
}

func invokesAppServer(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if arg == "app-server" {
			return true
		}
	}
	return false
}

func hasModernMCPChoice(args []string) bool {
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if arg == "--" {
			return false
		}
		name, value, inline := strings.Cut(arg, "=")
		switch name {
		case "--enable", "--disable":
			if !inline {
				if index+1 == len(args) {
					continue
				}
				index++
				value = args[index]
			}
			if value == modernMCPFeature {
				return true
			}
		case "-c", "--config":
			if !inline {
				if index+1 == len(args) {
					continue
				}
				index++
				value = args[index]
			}
			if modernMCPConfigValue(value) {
				return true
			}
		default:
			if strings.HasPrefix(arg, "-c") && !strings.HasPrefix(arg, "--") {
				value := strings.TrimPrefix(arg, "-c")
				value = strings.TrimPrefix(value, "=")
				if modernMCPConfigValue(value) {
					return true
				}
			}
		}
	}
	return false
}

func modernMCPConfigValue(value string) bool {
	key, _, ok := strings.Cut(value, "=")
	if !ok {
		return false
	}
	key = strings.TrimSpace(key)
	path := "features." + modernMCPFeature
	return key == path || strings.HasPrefix(key, path+".")
}
