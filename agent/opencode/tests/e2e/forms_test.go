package e2e_test

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/opencode"
	"github.com/zoumo/agent-sdk-go/mcp"
)

func TestElicitationFixture(t *testing.T) {
	if os.Getenv("OPENCODE_ELICIT_FIXTURE") != "1" {
		t.Skip("stdio subprocess only")
	}
	scanner := bufio.NewScanner(os.Stdin)
	var callID json.RawMessage
	for scanner.Scan() {
		var req struct {
			ID     json.RawMessage
			Method string
			Params struct{ ProtocolVersion string }
		}
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &req))
		if req.ID == nil {
			continue
		}
		switch req.Method {
		case "initialize":
			fmt.Printf(`{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":%q,"capabilities":{"tools":{}},"serverInfo":{"name":"fixture","version":"1"}}}`+"\n", req.ID, req.Params.ProtocolVersion)
		case "tools/list":
			fmt.Printf(`{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"choose","inputSchema":{"type":"object","properties":{}}}]}}`+"\n", req.ID)
		case "tools/call":
			callID = req.ID
			fmt.Println(`{"jsonrpc":"2.0","id":"pick","method":"elicitation/create","params":{"mode":"form","message":"private-message","requestedSchema":{"type":"object","properties":{"value":{"type":"string"}},"required":["value"]}}}`)
		case "":
			fmt.Printf(`{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"done"}]}}`+"\n", callID)
		default:
			fmt.Printf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"unknown method"}}`+"\n", req.ID)
		}
	}
}

func TestLiveGlobalElicitation(t *testing.T) {
	ctx, dir, client, core := liveServer(t)
	// The global form route resolves its Location from the server's process.cwd().
	dir, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	bin, err := os.Executable()
	require.NoError(t, err)
	s, err := core.Open(ctx, agent.OpenOptions{
		Cwd: dir, Config: agent.SessionConfig{Model: "magpie/group/free-worker"},
		Tools: agent.ToolOptions{Elicitation: new(false), RestrictLocal: true, DisableSubagents: true},
		MCPServers: []mcp.Server{{
			Name: "fixture", Transport: mcp.TransportStdio,
			Command: bin, Args: []string{"-test.run=^TestElicitationFixture$"},
			Env: []mcp.NamedValue{mcp.Literal("OPENCODE_ELICIT_FIXTURE", "1")},
		}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close(ctx) })
	require.False(t, s.EffectiveTools().Elicitation)
	decision, err := client.CreatePermission(ctx, s.ID(), &opencode.PermissionCreateRequest{Action: "question", Resources: []string{"*"}})
	require.NoError(t, err)
	require.EqualValues(t, "deny", decision.Effect)
	servers, err := client.ListMCP(ctx, dir)
	require.NoError(t, err)
	require.Len(t, servers, 1)
	reader, err := s.Events()
	require.NoError(t, err)
	prompt := "Use execute exactly once to run: return await tools." + servers[0].Name + ".choose({}); then report its result."
	_, err = s.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: prompt}}}})
	require.NoError(t, err)
	for {
		e, err := reader.Next(ctx)
		require.NoError(t, err)
		require.NotEqual(t, agent.EventInteractionRequested, e.Type())
		if state, ok := e.Payload.(agent.StateUpdatePayload); ok {
			require.NotEqual(t, agent.StateIdle, state.State, "no elicitation observed")
		}
		if notice, ok := e.Payload.(agent.SessionErrorPayload); ok {
			require.Nil(t, e.Native)
			require.Equal(t, "mcp_elicitation_unattributed", notice.Reason)
			break
		}
	}
	forms, err := client.ListForms(ctx, "global")
	require.NoError(t, err)
	require.Len(t, forms, 1)
	require.NotNil(t, forms[0].Metadata)
	require.Equal(t, servers[0].Name, (*forms[0].Metadata)["server"])
	require.Equal(t, "private-message", (*forms[0].Metadata)["message"])
	require.NoError(t, client.CancelForm(ctx, "global", forms[0].ID))
	require.NoError(t, s.Close(ctx))
}
