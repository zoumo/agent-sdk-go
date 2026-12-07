package agentpi

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/mcp"
)

func TestSessionMCPModernProtocol(t *testing.T) {
	servers, err := sessionMCPServers(agent.OpenOptions{
		MCPServers: []mcp.Server{
			{
				Name: "local", Transport: mcp.TransportStdio, Command: "fixture-mcp",
				Args: []string{"--stdio"}, Cwd: "/fixtures", Env: []mcp.NamedValue{mcp.Literal("VALUE", "literal-$value")},
			},
			{
				Name: "remote", Transport: mcp.TransportHTTP, URL: "https://example.invalid/mcp",
				Headers:    []mcp.NamedValue{mcp.Literal("X-Probe", "fixture")},
				EnvHeaders: map[string]string{"X-Token": "FIXTURE_TOKEN"},
			},
		},
		MCPFiles: fstest.MapFS{},
	})
	require.NoError(t, err)
	require.Len(t, servers, 2)

	assert.Equal(t, "local", servers[0].Name)
	assert.Equal(t, piMCPProtocolVersion, servers[0].Config.Protocol)
	assert.Equal(t, mcp.TransportStdio, servers[0].Config.Type)
	assert.Equal(t, "fixture-mcp", servers[0].Config.Command)
	assert.Equal(t, []string{"--stdio"}, servers[0].Config.Args)
	assert.Equal(t, "/fixtures", servers[0].Config.Cwd)
	assert.Equal(t, map[string]string{"VALUE": "literal-$$value"}, servers[0].Config.Env)

	assert.Equal(t, "remote", servers[1].Name)
	assert.Equal(t, piMCPProtocolVersion, servers[1].Config.Protocol)
	assert.Equal(t, mcp.TransportHTTP, servers[1].Config.Type)
	assert.Equal(t, "https://example.invalid/mcp", servers[1].Config.URL)
	assert.Equal(t, map[string]string{
		"X-Probe": "fixture",
		"X-Token": "${FIXTURE_TOKEN}",
	}, servers[1].Config.Headers)
}
