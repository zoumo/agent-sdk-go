// Validate stdio and HTTP MCP server options for opening and resuming a session.
package main

import (
	"fmt"
	"os"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/mcp"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	options := agent.OpenOptions{
		Cwd: "/synthetic/workspace",
		MCPServers: []mcp.Server{
			{
				Name:      "local-tools",
				Transport: mcp.TransportStdio,
				Command:   "mcp-local",
				Args:      []string{"--stdio"},
				Env:       []mcp.NamedValue{mcp.Literal("LOCAL_TOOLS_MODE", "read-only")},
			},
			{
				Name:              "remote-tools",
				Transport:         mcp.TransportHTTP,
				URL:               "https://mcp.example.invalid/tools",
				Headers:           []mcp.NamedValue{mcp.Literal("X-Workspace", "sdk")},
				EnvHeaders:        map[string]string{"Authorization": "REMOTE_AUTHORIZATION"},
				BearerTokenEnvVar: "REMOTE_TOKEN",
			},
		},
	}
	if err := options.Validate(); err != nil {
		return err
	}

	fmt.Printf("validated %d final MCP servers\n", len(options.MCPServers))
	for _, server := range options.MCPServers {
		fmt.Printf("%s transport=%s\n", server.Name, server.Transport)
	}

	resume := agent.ResumeOptions{
		SessionID:   "saved-session",
		OpenOptions: options,
	}
	if err := resume.Validate(); err != nil {
		return err
	}
	fmt.Printf("resume parameters validated with %d servers\n", len(resume.MCPServers))
	return nil
}
