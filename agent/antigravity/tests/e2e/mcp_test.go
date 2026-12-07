package e2e_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentantigravity "github.com/zoumo/agent-sdk-go/agent/antigravity"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/mcpe2e"
	"github.com/zoumo/agent-sdk-go/mcp"
)

// TestAntigravityNativeMCPMatrix proves the installed Antigravity build
// receives SDK-declared external MCP servers for both transports on Open and
// Resume and negotiates the modern protocol through its native ACP client.
func TestAntigravityNativeMCPMatrix(t *testing.T) {
	mcpe2e.RequireOptIn(t, "ANTIGRAVITY_E2E", "SDK_REAL_AGENT_E2E")
	cli, version := mcpe2e.RequireCLI(t, "ANTIGRAVITY_E2E_CLI", "ANTIGRAVITY_MCP_E2E_VERSION")
	t.Logf("Antigravity %s native MCP coverage", version)
	for _, transport := range []mcp.Transport{mcp.TransportStdio, mcp.TransportHTTP} {
		t.Run(string(transport), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
			defer cancel()
			root, cwd := t.TempDir(), t.TempDir()
			model := mcpe2e.StartGeminiModel(t, "controlled-mcp-probe")
			env := mcpe2e.AntigravityEnv(t, model.Endpoint)
			provider := agentantigravity.New(agentantigravity.Config{
				Command: cli, AuthMethod: "gemini-api-key", DisableTelemetry: true,
				GeminiDir: filepath.Join(root, "gemini"),
			})
			_, err := provider.Start(ctx)
			require.NoError(t, err)
			t.Cleanup(func() { _ = provider.Stop(context.Background()) })
			openOptions := func(fixture *mcpe2e.Fixture) agent.OpenOptions {
				return agent.OpenOptions{
					Cwd: cwd, ProcessEnv: env,
					MCPServers: []mcp.Server{fixture.Server},
				}
			}

			openFixture := mcpe2e.StartAntigravityFixture(t, filepath.Join(root, "open"), string(transport))
			session, err := provider.Open(ctx, openOptions(openFixture))
			require.NoError(t, err)
			t.Cleanup(func() { _ = session.Close(context.Background()) })
			probeAntigravityMCP(t, ctx, session, openFixture, transport)
			sessionID := session.ID()
			require.NotEmpty(t, sessionID)
			require.NoError(t, session.Close(ctx))

			resumeFixture := mcpe2e.StartAntigravityFixture(t, filepath.Join(root, "resume"), string(transport))
			resumed, err := provider.Resume(ctx, agent.ResumeOptions{SessionID: sessionID, OpenOptions: openOptions(resumeFixture)})
			require.NoError(t, err)
			t.Cleanup(func() { _ = resumed.Close(context.Background()) })
			probeAntigravityMCP(t, ctx, resumed, resumeFixture, transport)
			require.Equal(t, sessionID, resumed.ID())
			require.NoError(t, resumed.Close(ctx))
			t.Logf("%s Open and Resume completed modern MCP calls", transport)
		})
	}
}

func probeAntigravityMCP(t *testing.T, ctx context.Context, session agent.Session, fixture *mcpe2e.Fixture, transport mcp.Transport) {
	t.Helper()
	stream, err := session.Events()
	require.NoError(t, err)
	receipt, err := session.StartOrSteer(ctx, agent.Input{
		Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "Call the fixture MCP tool once."}}},
	})
	require.NoError(t, err)
	require.NotNil(t, receipt.Acceptance.Sent)
	require.True(t, *receipt.Acceptance.Sent)
	var text strings.Builder
	toolResult := false
	for {
		event, err := stream.Next(ctx)
		require.NoError(t, err)
		switch payload := event.Payload.(type) {
		case agent.AgentMessage:
			appendAntigravityText(&text, payload.Content)
		case agent.MessageChunk:
			appendAntigravityText(&text, payload.Content)
		case agent.ToolResultPayload:
			if payload.ToolName == "mcp_fixture_replay_token" && payload.Provider == agent.ToolProviderMCP &&
				payload.Status == "completed" {
				toolResult = true
			}
		case agent.SessionErrorPayload:
			t.Fatalf("Antigravity native MCP probe failed: %s (%s)", payload.Message, payload.Reason)
		case agent.StateUpdatePayload:
			if payload.State == nil || *payload.State != agent.StateIdle {
				continue
			}
			require.Nil(t, payload.Error)
			require.Equal(t, "end_turn", payload.StopReason)
			require.True(t, toolResult, "Antigravity turn finished without the fixture MCP tool result")
			audit := fixture.ReadAntigravityAudit(t)
			audit.Evidence.RequireModern(t, string(transport), audit.Evidence.Marker)
			require.Contains(t, text.String(), audit.Evidence.Marker,
				"Antigravity did not relay the fixture marker from the tool result")
			return
		}
	}
}

func appendAntigravityText(builder *strings.Builder, content []agent.ContentBlock) {
	for _, block := range content {
		if block.Text != nil {
			builder.WriteString(block.Text.Text)
		}
	}
}
